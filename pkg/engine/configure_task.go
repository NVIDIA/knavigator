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

package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"
	corev1 "k8s.io/api/core/v1"
	schedulingv1 "k8s.io/api/scheduling/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	log "k8s.io/klog/v2"

	"github.com/NVIDIA/knavigator/pkg/config"
	"github.com/NVIDIA/knavigator/pkg/topology"
)

// ConfigureTask prepares the cluster for a workflow: virtual nodes, namespaces, config maps,
// priority classes, deployment restarts and pod kills.
type ConfigureTask struct {
	BaseTask
	configureTaskParams

	client *kubernetes.Clientset
}

type configureTaskParams struct {
	Nodes              []virtualNode        `yaml:"nodes"`
	Namespaces         []namespace          `yaml:"namespaces"`
	ConfigMaps         []configmap          `yaml:"configmaps"`
	PriorityClasses    []priorityClass      `yaml:"priorityClasses"`
	DeploymentRestarts []*deploymentRestart `yaml:"deploymentRestarts"`
	PodKills           []*podKill           `yaml:"podKills"`

	Timeout time.Duration `yaml:"timeout"`
}

type virtualNode struct {
	Type           string                 `yaml:"type" json:"type"`
	Count          int                    `yaml:"count" json:"count"`
	Annotations    map[string]string      `yaml:"annotations,omitempty" json:"annotations,omitempty"`
	Labels         map[string]string      `yaml:"labels,omitempty" json:"labels,omitempty"`
	Conditions     []map[string]string    `yaml:"conditions,omitempty" json:"conditions,omitempty"`
	Resources      map[string]interface{} `yaml:"resources,omitempty" json:"resources,omitempty"`
	Taints         []corev1.Taint         `yaml:"taints,omitempty" json:"taints,omitempty"`
	ResourceSlices []resourceSlice        `yaml:"resourceSlices,omitempty" json:"resourceSlices,omitempty"`
	// Racks spreads the nodes evenly over this many racks; values can use {{ .rack }}, numbered from 1.
	Racks int `yaml:"racks,omitempty" json:"racks,omitempty"`
	// GPUs sets the GPU resource and product labels, and publishes the GPUs through DRA.
	GPUs *nodeGPUs `yaml:"gpus,omitempty" json:"gpus,omitempty"`
	// CPUs sets the CPU resource and publishes the CPUs through DRA, one device per socket.
	CPUs *nodeCPUs `yaml:"cpus,omitempty" json:"cpus,omitempty"`
	// Address sets the nodes' InternalIP. The chart marks nodes Ready, so KWOK never assigns one.
	Address string `yaml:"address,omitempty" json:"address,omitempty"`
	// UpTo limits the chart to the first nodes while the fleet grows in steps.
	UpTo int `yaml:"-" json:"upTo,omitempty"`
	// Topology makes one node per host of this topograph model file, instead of count nodes.
	// Values can use {{ .domain }}, {{ .subdomain }} and {{ .tier0 }} for the nearest switch.
	Topology string          `yaml:"topology,omitempty" json:"-"`
	Hosts    []topology.Host `yaml:"-" json:"hosts,omitempty"`
}

// virtualNodeStep is how many nodes of each type one helm upgrade adds.
const virtualNodeStep = 128

// managedByLabel marks the PriorityClasses knavigator created, the only ones it replaces.
const managedByLabel = "app.kubernetes.io/managed-by"

type nodeGPUs struct {
	Count   int    `yaml:"count" json:"count"`
	Product string `yaml:"product,omitempty" json:"product,omitempty"`
	// DRA false skips the DRA ResourceSlice, for schedulers that would count each GPU twice.
	DRA *bool `yaml:"dra,omitempty" json:"dra,omitempty"`
}

// nodeCPUs follows the dra-driver-cpu socket layout: socket s holds cores s*coresPerSocket upward,
// and with SMT each core's sibling is that CPU plus sockets*coresPerSocket, as Linux numbers them.
type nodeCPUs struct {
	Sockets        int  `yaml:"sockets" json:"sockets"`
	CoresPerSocket int  `yaml:"coresPerSocket" json:"coresPerSocket"`
	SMT            bool `yaml:"smt,omitempty" json:"smt,omitempty"`
}

// resourceSlice publishes DRA devices for each virtual node.
type resourceSlice struct {
	Driver     string                 `yaml:"driver" json:"driver"`
	Devices    int                    `yaml:"devices" json:"devices"`
	Attributes map[string]interface{} `yaml:"attributes,omitempty" json:"attributes,omitempty"`
}

type namespace struct {
	Name string `yaml:"name"`
	Op   string `yaml:"op"`
}

type configmap struct {
	Name      string            `yaml:"name"`
	Namespace string            `yaml:"namespace"`
	Data      map[string]string `yaml:"data"`
	Op        string            `yaml:"op"`
}

type priorityClass struct {
	Name  string `yaml:"name"`
	Value *int32 `yaml:"value,omitempty"`
	// PreemptionPolicy is Never or PreemptLowerPriority (the default). Pods must match it.
	PreemptionPolicy *corev1.PreemptionPolicy `yaml:"preemptionPolicy,omitempty"`
	Op               string                   `yaml:"op"`
}

type deploymentRestart struct {
	Name      string            `yaml:"name,omitempty"`
	Namespace string            `yaml:"namespace"`
	Labels    map[string]string `yaml:"labels,omitempty" json:"labels,omitempty"`
}

// podKill stops the pods that have all the labels in the namespace, as a crash would.
type podKill struct {
	Namespace string            `yaml:"namespace"`
	Labels    map[string]string `yaml:"labels"`
}

func newConfigureTask(client *kubernetes.Clientset, cfg *config.Task) (*ConfigureTask, error) {
	if client == nil {
		return nil, fmt.Errorf("%s/%s: Kubernetes client is not set", cfg.Type, cfg.ID)
	}

	task := &ConfigureTask{
		BaseTask: BaseTask{
			taskType: TaskConfigure,
			taskID:   cfg.ID,
		},
		client: client,
	}

	if err := task.validate(cfg.Params); err != nil {
		return nil, err
	}

	return task, nil
}

// validate initializes and validates parameters for ConfigureTask
func (task *ConfigureTask) validate(params map[string]interface{}) error {
	data, err := yaml.Marshal(params)
	if err != nil {
		return fmt.Errorf("%s: failed to parse parameters: %w", task.ID(), err)
	}
	if err = yaml.Unmarshal(data, &task.configureTaskParams); err != nil {
		return fmt.Errorf("%s: failed to parse parameters: %w", task.ID(), err)
	}

	for _, ns := range task.Namespaces {
		switch ns.Op {
		case OpCreate, OpDelete:
			// nop
		default:
			return fmt.Errorf("%s: invalid namespace operation %s; supported: %s, %s", task.ID(), ns.Op, OpCreate, OpDelete)
		}
	}

	for _, cm := range task.ConfigMaps {
		switch cm.Op {
		case OpCreate, OpDelete:
			// nop
		default:
			return fmt.Errorf("%s: invalid configmap operation %s; supported: %s, %s", task.ID(), cm.Op, OpCreate, OpDelete)
		}
	}

	for _, pc := range task.PriorityClasses {
		switch pc.Op {
		case OpCreate:
			if pc.Value == nil {
				return fmt.Errorf("%s: must provide value when creating PriorityClass", task.ID())
			}
		case OpDelete:
			// nop
		default:
			return fmt.Errorf("%s: invalid PriorityClass operation %s; supported: %s, %s", task.ID(), pc.Op, OpCreate, OpDelete)
		}
	}

	for i := range task.Nodes {
		node := &task.Nodes[i]
		if len(node.Topology) != 0 {
			if node.Count != 0 || node.Racks != 0 {
				return fmt.Errorf("%s: node type %s takes its nodes from topology, so it cannot set count or racks", task.ID(), node.Type)
			}
			model, err := topology.Load(node.Topology)
			if err != nil {
				return fmt.Errorf("%s: %w", task.ID(), err)
			}
			node.Hosts = model.Hosts
			node.Count = len(node.Hosts)
		}
		if len(validation.IsDNS1123Subdomain(node.Type)) != 0 {
			return fmt.Errorf("%s: invalid node type %q: must be a DNS-1123 subdomain", task.ID(), node.Type)
		}
		for _, keys := range []map[string]string{node.Labels, node.Annotations} {
			for key := range keys {
				if len(validation.IsQualifiedName(key)) != 0 {
					return fmt.Errorf("%s: invalid label or annotation key %q for node type %s", task.ID(), key, node.Type)
				}
			}
		}
		if node.Racks < 0 || node.Racks > node.Count {
			return fmt.Errorf("%s: racks for node type %s must be between 0 and count", task.ID(), node.Type)
		}
		if node.GPUs != nil && node.GPUs.Count <= 0 {
			return fmt.Errorf("%s: gpus for node type %s must have a positive count", task.ID(), node.Type)
		}
		if node.CPUs != nil && (node.CPUs.Sockets <= 0 || node.CPUs.CoresPerSocket <= 0) {
			return fmt.Errorf("%s: cpus for node type %s must have positive sockets and coresPerSocket", task.ID(), node.Type)
		}
		if len(node.Address) != 0 {
			if _, err := netip.ParseAddr(node.Address); err != nil {
				return fmt.Errorf("%s: address for node type %s must be an IP address", task.ID(), node.Type)
			}
		}
		for _, slice := range node.ResourceSlices {
			if len(slice.Driver) == 0 || slice.Devices <= 0 {
				return fmt.Errorf("%s: resource slice for node type %s must have a driver and positive devices", task.ID(), node.Type)
			}
		}
	}

	for _, dr := range task.DeploymentRestarts {
		if len(dr.Namespace) == 0 {
			return fmt.Errorf("%s: must provide namespace when restarting deployment", task.ID())
		}
		if (len(dr.Name) != 0 && len(dr.Labels) != 0) || (len(dr.Name) == 0 && len(dr.Labels) == 0) {
			return fmt.Errorf("%s: must provide either name or labels when restarting deployment", task.ID())
		}
		if len(dr.Name) == 0 {
			for key := range dr.Labels {
				if len(key) == 0 {
					return fmt.Errorf("%s: must provide non-empty label name when restarting deployment", task.ID())
				}
			}
		}
	}

	for _, pk := range task.PodKills {
		if len(pk.Namespace) == 0 || len(pk.Labels) == 0 {
			return fmt.Errorf("%s: must provide namespace and labels when killing pods", task.ID())
		}
	}

	if task.Timeout == 0 {
		return fmt.Errorf("%s: missing parameter 'timeout'", task.ID())
	}

	return nil
}

// Exec implements Runnable interface
func (task *ConfigureTask) Exec(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, task.Timeout)
	defer cancel()

	errs := make(chan error)
	var wg sync.WaitGroup
	wg.Add(4)

	go func() {
		wg.Wait()
		close(errs)
	}()

	go func() {
		defer wg.Done()
		errs <- task.updateNamespaces(ctx)
	}()

	go func() {
		defer wg.Done()
		errs <- task.updatePriorityClasses(ctx)
	}()

	go func() {
		defer wg.Done()
		errs <- task.updateConfigmaps(ctx)
	}()

	go func() {
		defer wg.Done()
		errs <- task.updateVirtualNodes(ctx)
	}()

	var err error
	for e := range errs {
		if e != nil {
			log.Errorf("configuration error: %v", e)
			err = e
		}
	}

	if err != nil {
		return err
	}

	for _, dr := range task.DeploymentRestarts {
		if err = task.restartDeployment(ctx, dr); err != nil {
			return err
		}
	}

	for _, pk := range task.PodKills {
		if err = task.killPods(ctx, pk); err != nil {
			return err
		}
	}

	return nil
}

func (task *ConfigureTask) updateNamespaces(ctx context.Context) error {
	for _, ns := range task.Namespaces {
		log.Infof("%s namespace %s", ns.Op, ns.Name)
		switch ns.Op {
		case OpCreate:
			_, err := task.client.CoreV1().Namespaces().Get(ctx, ns.Name, metav1.GetOptions{})
			if err == nil {
				log.Infof("Namespace %s already exist", ns.Name)
			} else if errors.IsNotFound(err) {
				ns := &corev1.Namespace{
					ObjectMeta: metav1.ObjectMeta{
						Name: ns.Name,
					},
				}
				_, err = task.client.CoreV1().Namespaces().Create(ctx, ns, metav1.CreateOptions{})
			}
			if err != nil {
				return fmt.Errorf("%s: failed to create namespace %s: %w", task.ID(), ns.Name, err)
			}

		case OpDelete:
			err := task.client.CoreV1().Namespaces().Delete(ctx, ns.Name, metav1.DeleteOptions{})
			if err != nil {
				return fmt.Errorf("%s: failed to delete namespace %s: %w", task.ID(), ns.Name, err)
			}
			log.Infof("Namespace %s deleted", ns.Name)
		}
	}

	return nil
}

func (task *ConfigureTask) updatePriorityClasses(ctx context.Context) error {
	for _, pc := range task.PriorityClasses {
		log.Infof("%s PriorityClass %s", pc.Op, pc.Name)

		switch pc.Op {
		case OpCreate:
			newObj := &schedulingv1.PriorityClass{
				ObjectMeta: metav1.ObjectMeta{
					Name:   pc.Name,
					Labels: map[string]string{managedByLabel: "knavigator"},
				},
				Value:            *pc.Value,
				PreemptionPolicy: pc.PreemptionPolicy,
			}

			curObj, err := task.client.SchedulingV1().PriorityClasses().Get(ctx, pc.Name, metav1.GetOptions{})
			if err == nil {
				samePolicy := pc.PreemptionPolicy == nil ||
					(curObj.PreemptionPolicy != nil && *curObj.PreemptionPolicy == *pc.PreemptionPolicy)
				if curObj.Value == newObj.Value && samePolicy {
					log.Infof("PriorityClass %s with value %d already exist", curObj.Name, curObj.Value)
				} else {
					// The API server rejects an update of the value or the preemption policy, so
					// the class is replaced. Pods keep the priority they were admitted with.
					if curObj.Labels[managedByLabel] != "knavigator" {
						return fmt.Errorf("%s: PriorityClass %s exists with value %d and was not created by knavigator", task.ID(), pc.Name, curObj.Value)
					}
					if curObj.GlobalDefault {
						return fmt.Errorf("%s: refusing to replace PriorityClass %s: it is the cluster's global default", task.ID(), pc.Name)
					}
					newObj.Description = curObj.Description
					newObj.Labels = curObj.Labels
					newObj.Annotations = curObj.Annotations
					if pc.PreemptionPolicy == nil {
						newObj.PreemptionPolicy = curObj.PreemptionPolicy
					}
					log.Infof("Replacing PriorityClass %s with value %d", newObj.Name, newObj.Value)
					err = task.client.SchedulingV1().PriorityClasses().Delete(ctx, pc.Name, metav1.DeleteOptions{})
					if err == nil {
						if _, err = task.client.SchedulingV1().PriorityClasses().Create(ctx, newObj, metav1.CreateOptions{}); err != nil {
							// Without a class, pods that name it are rejected, so put the old one back, also when
							// the create failed because ctx ended.
							rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
							curObj.ResourceVersion, curObj.UID = "", ""
							if _, rerr := task.client.SchedulingV1().PriorityClasses().Create(rctx, curObj, metav1.CreateOptions{}); rerr != nil {
								log.Errorf("failed to restore PriorityClass %s: %v", pc.Name, rerr)
							}
							rcancel()
						}
					}
				}
			} else if errors.IsNotFound(err) {
				log.Infof("Creating PriorityClass %s with value %d", newObj.Name, newObj.Value)
				_, err = task.client.SchedulingV1().PriorityClasses().Create(ctx, newObj, metav1.CreateOptions{})
			}
			if err != nil {
				return fmt.Errorf("%s: failed to create PriorityClass %s: %w", task.ID(), pc.Name, err)
			}

		case OpDelete:
			err := task.client.SchedulingV1().PriorityClasses().Delete(ctx, pc.Name, metav1.DeleteOptions{})
			if err != nil {
				return fmt.Errorf("%s: failed to delete PriorityClass %s: %w", task.ID(), pc.Name, err)
			}
			log.Infof("PriorityClass %s deleted", pc.Name)
		}
	}

	return nil
}

func (task *ConfigureTask) updateConfigmaps(ctx context.Context) error {
	for _, cm := range task.ConfigMaps {
		log.Infof("%s configmap %s", cm.Op, cm.Name)
		switch cm.Op {
		case OpCreate:
			var op string
			cmap := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      cm.Name,
					Namespace: cm.Namespace,
				},
				Data: cm.Data,
			}
			_, err := task.client.CoreV1().ConfigMaps(cm.Namespace).Get(ctx, cm.Name, metav1.GetOptions{})
			if err == nil {
				op = "update"
				_, err = task.client.CoreV1().ConfigMaps(cm.Namespace).Update(ctx, cmap, metav1.UpdateOptions{})
			} else if errors.IsNotFound(err) {
				op = "create"
				_, err = task.client.CoreV1().ConfigMaps(cm.Namespace).Create(ctx, cmap, metav1.CreateOptions{})
			}
			if err != nil {
				return fmt.Errorf("%s: failed to %s configmap %s: %w", task.ID(), op, cm.Name, err)
			}
			log.Infof("Configmap %s %sd", cm.Name, op)

		case OpDelete:
			_, err := task.client.CoreV1().ConfigMaps(cm.Namespace).Get(ctx, cm.Name, metav1.GetOptions{})
			if err == nil {
				err = task.client.CoreV1().ConfigMaps(cm.Namespace).Delete(ctx, cm.Name, metav1.DeleteOptions{})
			} else if errors.IsNotFound(err) {
				log.V(4).Infof("Configmap %s does not exist; nothing to delete", cm.Name)
				err = nil
			}
			if err != nil {
				return fmt.Errorf("%s: failed to delete configmap %s: %w", task.ID(), cm.Name, err)
			}
			log.Infof("Configmap %s deleted", cm.Name)
		}
	}

	return nil
}

func (task *ConfigureTask) restartDeployment(ctx context.Context, dr *deploymentRestart) error {
	dClient := task.client.AppsV1().Deployments(dr.Namespace)

	dName := dr.Name
	if len(dName) == 0 {
		labels := make([]string, 0, len(dr.Labels))
		for key, val := range dr.Labels {
			labels = append(labels, key+"="+val)
		}
		lbl := strings.Join(labels, ",")

		list, err := dClient.List(ctx, metav1.ListOptions{LabelSelector: lbl})
		if err != nil {
			log.InfoS("Warning: skipping restart of deployment", "labels", lbl, "error", err.Error())
			return nil
		}

		if len(list.Items) == 0 {
			log.InfoS("Warning: no deployment to restart", "labels", lbl)
			return nil
		}

		if len(list.Items) != 1 {
			return fmt.Errorf("expected 1 deployment with labels %s, not %d", lbl, len(list.Items))
		}

		dName = list.Items[0].Name
	}
	log.Infof("Restarting deployment %s", dName)

	update := fmt.Sprintf(`{"spec": {"template": {"metadata": {"annotations": {"kubectl.kubernetes.io/restartedAt": "%s"}}}}}`,
		time.Now().Format("2006-01-02T15:04:05-07:00"))

	_, err := dClient.Patch(ctx, dName, k8stypes.StrategicMergePatchType, []byte(update), metav1.PatchOptions{})
	if err != nil {
		return fmt.Errorf("failed to update deployment %s: %s", dName, err.Error())
	}

	delay := 5 * time.Second
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			d, err := dClient.Get(ctx, dName, metav1.GetOptions{})
			if err != nil {
				log.Errorf("failed to get status for deployment %s : %v", dName, err)
			} else if d.Status.UnavailableReplicas != 0 {
				log.V(4).Infof("Restarting deployment %s: %d unavailable replicas", dName, d.Status.UnavailableReplicas)
			} else {
				log.Infof("Restarted deployment %s", dName)
				return nil
			}
			timer.Reset(delay)

		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// killPods deletes the pods and returns once they are gone, so work submitted next cannot reach
// them. It does not wait for their controller to replace them. Kubernetes gives a pod at least 2
// seconds to stop, so a grace period of 1 stops it as fast as 0 would. Unlike 0, it keeps the pod
// in the API until its containers have stopped, so the pod is gone only once it can do no work.
func (task *ConfigureTask) killPods(ctx context.Context, pk *podKill) error {
	pClient := task.client.CoreV1().Pods(pk.Namespace)
	selector := labels.SelectorFromSet(pk.Labels).String()

	list, err := pClient.List(ctx, metav1.ListOptions{LabelSelector: selector})
	if err != nil {
		return fmt.Errorf("failed to list pods with labels %s in namespace %s: %w", selector, pk.Namespace, err)
	}
	if len(list.Items) == 0 {
		return fmt.Errorf("no pod with labels %s in namespace %s to kill", selector, pk.Namespace)
	}

	grace := int64(1)
	for _, pod := range list.Items {
		log.Infof("Killing pod %s/%s", pk.Namespace, pod.Name)
		err = pClient.Delete(ctx, pod.Name, metav1.DeleteOptions{GracePeriodSeconds: &grace})
		if err != nil && !errors.IsNotFound(err) {
			return fmt.Errorf("failed to kill pod %s/%s: %w", pk.Namespace, pod.Name, err)
		}
	}

	for _, pod := range list.Items {
		err = wait.PollUntilContextCancel(ctx, time.Second, true, func(ctx context.Context) (bool, error) {
			p, err := pClient.Get(ctx, pod.Name, metav1.GetOptions{})
			if errors.IsNotFound(err) {
				return true, nil
			}
			if err != nil {
				log.V(4).Infof("Waiting for pod %s/%s to stop: %v", pk.Namespace, pod.Name, err)
				return false, nil
			}
			return p.UID != pod.UID, nil
		})
		if err != nil {
			return fmt.Errorf("pod %s/%s did not stop: %w", pk.Namespace, pod.Name, err)
		}
		log.Infof("Pod %s/%s stopped", pk.Namespace, pod.Name)
	}

	return nil
}

func (task *ConfigureTask) updateVirtualNodes(ctx context.Context) error {
	if len(task.Nodes) == 0 {
		return nil
	}

	// A local chart lets a run use chart changes that are not released yet.
	chart := []string{os.Getenv("KNAVIGATOR_VIRTUAL_NODES_CHART")}
	if len(chart[0]) == 0 {
		chart[0] = "knavigator/virtual-nodes"
		// Older charts ignore hosts and would make plain nodes without the topology labels.
		if slices.ContainsFunc(task.Nodes, func(n virtualNode) bool { return len(n.Hosts) != 0 }) {
			chart = append(chart, "--version", ">=0.5.0")
		}

		// update helm repo
		args := []string{"repo", "add", "--force-update", "knavigator", "https://nvidia.github.io/knavigator/helm-charts"}

		log.V(4).Infof("Updating helm repo")

		if err := runCommand(ctx, "helm", args); err != nil {
			return err
		}
	}

	// Helm creates every object of a kind at once, each with its own client, so --qps cannot pace
	// it. Adding nodes in steps keeps a large fleet from overloading the API server.
	nodes := slices.Clone(task.Nodes)
	floor := renderedVirtualNodes(ctx, nodes)
	var previous string
	for upTo := virtualNodeStep; ; upTo += virtualNodeStep {
		done := true
		for i := range nodes {
			nodes[i].UpTo = min(max(upTo, floor[i]), nodes[i].Count)
			done = done && nodes[i].UpTo == nodes[i].Count
		}

		values, err := nodes2json(nodes)
		if err != nil {
			return err
		}
		if values == previous {
			continue
		}
		previous = values

		if err = upgradeVirtualNodes(ctx, chart, []byte(values)); err != nil || done {
			return err
		}
	}
}

// upgradeVirtualNodes passes the values in a file: the hosts of a large topology would pass the
// kernel's 128 KiB limit on one argument.
func upgradeVirtualNodes(ctx context.Context, chart []string, values []byte) error {
	file, err := os.CreateTemp("", "virtual-nodes-*.json")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	if _, err = file.Write(values); err != nil {
		_ = file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}

	args := append([]string{"upgrade", "--install", "virtual-nodes"}, chart...)
	args = append(args, "--wait", "--values", file.Name())
	log.V(4).Infof("Updating nodes with %v: %s", append([]string{"helm"}, args...), values)
	return runCommand(ctx, "helm", args)
}

// renderedVirtualNodes returns how many nodes the installed release already has for each entry, so
// growing an existing fleet never removes nodes first. Entries are matched by position and type,
// as node names are. A release without upTo predates stable names, so its nodes are rebuilt in steps.
func renderedVirtualNodes(ctx context.Context, nodes []virtualNode) []int {
	floor := make([]int, len(nodes))
	out, err := exec.CommandContext(ctx, "helm", "get", "values", "virtual-nodes", "--output", "json").Output()
	if err != nil {
		// No release yet.
		return floor
	}
	var values struct {
		Nodes []virtualNode `json:"nodes"`
	}
	if err := json.Unmarshal(out, &values); err != nil {
		return floor
	}
	for i := range min(len(nodes), len(values.Nodes)) {
		if prev := values.Nodes[i]; prev.Type == nodes[i].Type {
			floor[i] = min(prev.UpTo, prev.Count)
		}
	}
	return floor
}

// nodes2json returns the chart values for nodes.
func nodes2json(nodes []virtualNode) (string, error) {
	data, err := json.Marshal(map[string][]virtualNode{"nodes": nodes})
	return string(data), err
}

func runCommand(ctx context.Context, exe string, args []string) error {
	// #nosec G204 G702 -- both callers pass the literal "helm". The workflow sets only the values
	// file the run writes, and the chart comes from the environment; argv, no shell.
	command := exec.CommandContext(ctx, exe, args...)

	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr

	if err := command.Run(); err != nil {
		log.Errorf("failed to run command: err:%v stdout:%s stderr:%s", err, stdout.String(), stderr.String())
		return err
	}

	log.V(4).Info(stdout.String())

	return nil
}
