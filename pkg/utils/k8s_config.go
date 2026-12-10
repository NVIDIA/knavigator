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

package utils

import (
	"fmt"
	"path/filepath"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
	log "k8s.io/klog/v2"

	cfg "github.com/NVIDIA/knavigator/pkg/config"
)

// GetK8sConfig returns the in-cluster config when running in a pod, and otherwise the config from
// the kubeconfig file and context in cfg. Both get the QPS and burst limits from cfg.
func GetK8sConfig(cfg *cfg.KubeConfig) (*rest.Config, error) {
	// checking in-cluster kubeconfig
	restConfig, err := rest.InClusterConfig()
	if err == nil {
		restConfig.Burst = cfg.Burst
		restConfig.QPS = float32(cfg.QPS)
		log.InfoS("Using in-cluster kubeconfig")
		return restConfig, err
	}

	// checking external kubeconfig
	log.InfoS("Using external kubeconfig")
	configAccess := clientcmd.NewDefaultPathOptions()
	if len(cfg.KubeConfigPath) != 0 {
		// An explicit path wins over KUBECONFIG; GlobalFile would only be a fallback to it.
		configAccess.LoadingRules.ExplicitPath = cfg.KubeConfigPath
	}

	config, err := configAccess.GetStartingConfig()
	if err != nil {
		return nil, err
	}
	// update cert file location if needed
	for _, info := range config.AuthInfos {
		if len(info.LocationOfOrigin) != 0 {
			dir := filepath.Dir(info.LocationOfOrigin)
			info.ClientCertificate = updateFileLocation(info.ClientCertificate, dir)
			info.ClientKey = updateFileLocation(info.ClientKey, dir)
		}
	}

	if len(cfg.KubeCtx) != 0 {
		log.InfoS("Setting kubecontext", "context", cfg.KubeCtx)

		err = validateKubeContext(config, cfg.KubeCtx)
		if err != nil {
			return nil, err
		}
		config.CurrentContext = cfg.KubeCtx
	}

	restConfig, err = clientcmd.NewDefaultClientConfig(*config, &clientcmd.ConfigOverrides{}).ClientConfig()
	if err != nil {
		return nil, err
	}
	restConfig.Burst = cfg.Burst
	restConfig.QPS = float32(cfg.QPS)
	return restConfig, nil
}

func validateKubeContext(config *clientcmdapi.Config, kubectx string) error {
	for name := range config.Contexts {
		if name == kubectx {
			return nil
		}
	}

	return fmt.Errorf("no kubecontext %q", kubectx)
}

func updateFileLocation(name, dir string) string {
	// if absolute name - do not change
	if len(name) == 0 || filepath.IsAbs(name) {
		return name
	}
	// append to dir
	return filepath.Join(dir, name)
}
