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

// Command node-resource-exporter serves per-node resource requests, limits and occupancy as
// Prometheus metrics.
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/oklog/run"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	log "k8s.io/klog/v2"

	"github.com/NVIDIA/knavigator/pkg/metrics"
)

type args struct {
	port       int
	namespace  string
	nodeLabels string
	resources  string
}

func main() {
	var args args
	flag.IntVar(&args.port, "p", 8080, "Prometheus target port")
	flag.StringVar(&args.namespace, "n", "", "Tracking namespace (all if not set)")
	flag.StringVar(&args.resources, "r", "", "Comma-separated list of tracked resource names")
	flag.StringVar(&args.nodeLabels, "l", "", "Comma-separated list of node label names to be passed onto metrics")

	log.InitFlags(nil)
	flag.Parse()

	if err := mainInternal(&args); err != nil {
		log.Error(err.Error())
		os.Exit(1)
	}
}

func mainInternal(args *args) error {
	config, err := rest.InClusterConfig()
	if err != nil {
		return err
	}

	kubeClient, err := kubernetes.NewForConfig(config)
	if err != nil {
		return err
	}

	nodeLabels := splitNonEmpty(args.nodeLabels)
	metrics.New(nodeLabels)

	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.Handler())
	promServer := &http.Server{
		Addr:              fmt.Sprintf(":%d", args.port),
		ReadHeaderTimeout: time.Minute,
		Handler:           mux,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var g run.Group
	// Signal handler
	g.Add(run.SignalHandler(ctx, os.Interrupt, syscall.SIGTERM))
	// Prometheus target
	g.Add(
		func() error {
			log.InfoS("Starting Node Resource Exporter", "port", args.port)
			return promServer.ListenAndServe()
		},
		func(err error) {
			log.InfoS("Stopping Node Resource Exporter", "err", err)
			if err := promServer.Shutdown(ctx); err != nil {
				log.ErrorS(err, "Node Resource Exporter shutdown failed")
			}
			log.InfoS("Stopped Node Resource Exporter")
		})
	// Resource sampling loop
	g.Add(
		func() error {
			log.InfoS("Starting sampling loop")
			return startResourceSamplingLoop(ctx, kubeClient, args.namespace, splitNonEmpty(args.resources), nodeLabels)
		},
		func(err error) {
			log.InfoS("Stopping sampling loop", "err", err)
			cancel()
			log.InfoS("Stopped sampling loop")
		})

	return g.Run()
}

// splitNonEmpty splits s on commas and drops empty entries, so a flag left at
// its default yields no entries instead of one empty string: an empty label
// name makes metric registration panic, and an empty resource name reports a
// permanent zero series.
func splitNonEmpty(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}

func startResourceSamplingLoop(ctx context.Context, kubeClient *kubernetes.Clientset, namespace string, resources, nodeLabels []string) error {
	defer log.InfoS("Exited sampling loop")
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			metrics.ReportResourceUsage(ctx, kubeClient, namespace, resources, nodeLabels)

		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
