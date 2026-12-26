/*
 * SPDX-FileCopyrightText: Copyright (c) 2024 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
 * SPDX-License-Identifier: Apache-2.0
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

// Package server runs the workflows that clients post over HTTP.
package server

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"syscall"
	"time"

	"github.com/oklog/run"
	"go.yaml.in/yaml/v3"
	log "k8s.io/klog/v2"

	"github.com/NVIDIA/knavigator/pkg/config"
	"github.com/NVIDIA/knavigator/pkg/engine"
)

const (
	readHeaderTimeout = 10 * time.Second
	maxBodyBytes      = 1 << 20
)

// Server serves the /workflow endpoint.
type Server struct {
	s *http.Server
}

// WorkflowHandler runs the YAML workflow in the body of each POST request.
type WorkflowHandler struct {
	eng engine.Engine
	// slot runs one workflow at a time: the runs share eng, and the Reset that ends one run
	// clears the registered types and objects of the others. A channel, unlike a mutex, lets
	// a waiting request give up when its client goes away.
	slot chan struct{}
}

func newWorkflowHandler(eng engine.Engine) *WorkflowHandler {
	return &WorkflowHandler{eng: eng, slot: make(chan struct{}, 1)}
}

// New returns a Server that listens on bind and port and runs posted workflows with eng.
// An empty bind listens on all interfaces.
func New(eng *engine.Eng, bind string, port int) *Server {
	mux := http.NewServeMux()
	mux.Handle("/workflow", newWorkflowHandler(eng))

	return &Server{
		s: &http.Server{
			Addr:              net.JoinHostPort(bind, strconv.Itoa(port)),
			Handler:           mux,
			ReadHeaderTimeout: readHeaderTimeout,
		},
	}
}

// Run serves until SIGINT or SIGTERM arrives or the listener fails, then shuts the server down.
func (srv *Server) Run() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var g run.Group
	// Signal handler
	g.Add(run.SignalHandler(ctx, os.Interrupt, syscall.SIGTERM))
	// Server
	g.Add(
		func() error {
			log.Infof("Starting server at %s", srv.s.Addr)
			return srv.s.ListenAndServe()
		},
		func(err error) {
			log.Errorf("Stopping server: %v", err)
			if err := srv.s.Shutdown(ctx); err != nil {
				log.Errorf("Error during server shutdown: %v", err)
			}
			log.Infof("Server stopped")
		})

	return g.Run()
}

func (h *WorkflowHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Invalid request method", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "Unable to read request body", http.StatusBadRequest)
		return
	}
	defer r.Body.Close() //nolint:errcheck // No check for the return value of Body.Close()

	var workflow config.Workflow
	if err = yaml.Unmarshal(body, &workflow); err != nil {
		http.Error(w, "Invalid YAML format", http.StatusBadRequest)
		return
	}

	if err = h.run(r.Context(), &workflow); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
}

// run holds the slot until the workflow ends, even when a task panics, so a later request can still run.
// A request canceled before it gets the slot runs nothing: engine.Run would still start its tasks,
// and some, such as RegisterObj, ignore the context.
func (h *WorkflowHandler) run(ctx context.Context, workflow *config.Workflow) error {
	select {
	case h.slot <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-h.slot }()
	// select picks either case when both are ready.
	if err := ctx.Err(); err != nil {
		return err
	}
	return engine.Run(ctx, h.eng, workflow)
}
