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
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/NVIDIA/knavigator/pkg/config"
)

const testKubeCfg1 = `
apiVersion: v1
kind: Config
clusters:
- name: cloud1
  cluster:
    server: https://10.10.10.1:8443
- name: cloud2
  cluster:
    server: https://10.10.10.2:8443
contexts:
- name: cloud1
  context:
    cluster: cloud1
    namespace: default
- name: cloud2
  context:
    cluster: cloud2
    namespace: default
current-context: cloud1
`

const testKubeCfg2 = `
apiVersion: v1
kind: Config
clusters:
- name: cloud3
  cluster:
    server: https://10.10.10.3:8443
contexts:
- name: cloud3
  context:
    cluster: cloud3
    namespace: default
current-context: cloud3
`

func TestGetK8sConfig(t *testing.T) {
	testCases := []struct {
		name         string
		envCfg       string
		kubeCfg      string
		kubeCtx      string
		expectedErr  string
		expectedHost string
	}{
		{
			name:         "Case 1: default context",
			kubeCfg:      testKubeCfg1,
			expectedHost: "https://10.10.10.1:8443",
		},
		{
			name:         "Case 2: set context",
			kubeCfg:      testKubeCfg1,
			kubeCtx:      "cloud2",
			expectedHost: "https://10.10.10.2:8443",
		},
		{
			name:        "Case 3: wrong context",
			kubeCfg:     testKubeCfg1,
			kubeCtx:     "none",
			expectedErr: `no kubecontext "none"`,
		},
		{
			name:         "Case 4: explicit path wins over KUBECONFIG",
			kubeCfg:      testKubeCfg1,
			envCfg:       testKubeCfg2,
			expectedHost: "https://10.10.10.1:8443",
		},
		{
			name:         "Case 5: KUBECONFIG only",
			envCfg:       testKubeCfg1,
			expectedHost: "https://10.10.10.1:8443",
		},
		{
			name:         "Case 6: KUBECONFIG only with context",
			envCfg:       testKubeCfg1,
			kubeCtx:      "cloud2",
			expectedHost: "https://10.10.10.2:8443",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.Unsetenv("KUBECONFIG")
			if len(tc.envCfg) != 0 {
				f, err := os.CreateTemp("", "test")
				require.NoError(t, err)
				defer func() { _ = os.Remove(f.Name()) }()

				_, err = f.Write([]byte(tc.envCfg))
				require.NoError(t, err)

				err = os.Setenv("KUBECONFIG", f.Name())
				require.NoError(t, err)
			}

			var cfgPath string
			if len(tc.kubeCfg) != 0 {
				f, err := os.CreateTemp("", "test")
				require.NoError(t, err)
				defer func() { _ = os.Remove(f.Name()) }()

				_, err = f.Write([]byte(tc.kubeCfg))
				require.NoError(t, err)

				cfgPath = f.Name()
			}
			c := &config.KubeConfig{
				KubeConfigPath: cfgPath,
				KubeCtx:        tc.kubeCtx,
				QPS:            300,
				Burst:          400,
			}
			cfg, err := GetK8sConfig(c)
			if len(tc.expectedErr) != 0 {
				require.EqualError(t, err, tc.expectedErr)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.expectedHost, cfg.Host)
				require.Equal(t, float32(300), cfg.QPS, "client-go defaults to 5")
				require.Equal(t, 400, cfg.Burst)
			}
		})
	}
}

// Relative file paths in a kubeconfig are relative to its directory, as in kubectl, not to the
// working directory.
func TestGetK8sConfigResolvesRelativePaths(t *testing.T) {
	_ = os.Unsetenv("KUBECONFIG")
	dir := t.TempDir()
	for _, name := range []string{"ca.crt", "client.crt", "client.key"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
	}
	kubeCfg := `
apiVersion: v1
kind: Config
clusters:
- name: k3s
  cluster:
    server: https://10.10.10.4:8443
    certificate-authority: ca.crt
users:
- name: admin
  user:
    client-certificate: client.crt
    client-key: client.key
contexts:
- name: k3s
  context:
    cluster: k3s
    user: admin
current-context: k3s
`
	cfgPath := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(cfgPath, []byte(kubeCfg), 0o600))

	cfg, err := GetK8sConfig(&config.KubeConfig{KubeConfigPath: cfgPath})
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "ca.crt"), cfg.CAFile)
	require.Equal(t, filepath.Join(dir, "client.crt"), cfg.CertFile)
	require.Equal(t, filepath.Join(dir, "client.key"), cfg.KeyFile)
}
