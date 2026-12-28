# Deployment

Knavigator manages tasks within a Kubernetes cluster by interacting with the control plane and utilizing the scheduling framework. The cluster may consist of either physical or simulated nodes. To handle these simulated nodes, Knavigator employs KWOK.

## Deploying Prometheus

Knavigator operates alongside the Prometheus node-resource-exporter. Additionally, the scheduling frameworks produce custom metrics. To utilize these features effectively, the cluster should have a Prometheus server installed.

```bash
helm repo add --force-update prometheus-community \
  https://prometheus-community.github.io/helm-charts

helm install -n monitoring --create-namespace kube-prometheus-stack \
  prometheus-community/kube-prometheus-stack \
  --set alertmanager.enabled=false \
  --set grafana.enabled=false \
  --set nodeExporter.enabled=false \
  --set defaultRules.rules.alertmanager=false \
  --set defaultRules.rules.nodeExporterAlerting=false \
  --set defaultRules.rules.nodeExporterRecording=false \
  --set prometheus.prometheusSpec.serviceMonitorSelectorNilUsesHelmValues=false \
  --set prometheus.prometheusSpec.podMonitorSelectorNilUsesHelmValues=false
```

## Setting up scheduling framework

Knavigator is compatible with any scheduling framework that operates within Kubernetes. To deploy your chosen scheduling framework, please visit its respective website and follow the instructions there.

Some of the tested frameworks are:
- [Jobset](https://github.com/kubernetes-sigs/jobset?tab=readme-ov-file#installation)
- [Volcano](https://volcano.sh/en/docs/installation/)
- [Kueue](https://kueue.sigs.k8s.io/docs/installation/)
- [Apache YuniKorn](https://yunikorn.apache.org/docs/)
- [Run:ai](https://www.run.ai/)

## KWOK integration

Knavigator integrates with KWOK to simulate large clusters with hundreds or thousands of virtual nodes. This allows for the execution of experiments in a resource-efficient manner, without the need to run actual user workloads. The integration is facilitated through the API Server, which communicates with KWOK to manage the virtual nodes.

To deploy the KWOK controller and the stages on a Kubernetes cluster, follow the instructions at [KWOK Installation Guide](https://kwok.sigs.k8s.io/docs/user/kwok-in-cluster).

For convenience, we have included them in [scripts/install_kwok.sh](../scripts/install_kwok.sh).
```bash
./scripts/install_kwok.sh
```

To remove KWOK and its virtual nodes after a run, use [scripts/uninstall_kwok.sh](../scripts/uninstall_kwok.sh).
```bash
./scripts/uninstall_kwok.sh
```

## Setting up virtual nodes

Virtual nodes are configured by setting the following node attributes: `type`, `count`, `topology`, `annotations`, `labels`, `resources`, `conditions`, `taints`, `resourceSlices`, `gpus`, `cpus`, `racks`, and `address`. The `type` attribute is mandatory, and so is `count` unless `topology` gives the nodes (see [Nodes from a topograph model](#nodes-from-a-topograph-model)). The rest are optional.

There are three pre-defined node types:
- [dgxa100.40g](https://docs.nvidia.com/dgx/dgxa100-user-guide/introduction-to-dgxa100.html#hardware-overview)
- [dgxa100.80g](https://docs.nvidia.com/dgx/dgxa100-user-guide/introduction-to-dgxa100.html#hardware-overview)
- [dgxh100.80g](https://docs.nvidia.com/dgx/dgxh100-user-guide/introduction-to-dgxh100.html#hardware-overview)

For these types, the resource attributes are already configured, but you can still modify `count`, `annotations`, `labels`, and `conditions`. For example:
```yaml
- type: dgxa100.80g
  count: 2
  annotations: {}
  labels:
    nvidia.com/gpu.count: "8"
    nvidia.com/gpu.product: NVIDIA-A100-SXM4-80GB
  conditions:
  - message: kernel has no deadlock
    reason: KernelHasNoDeadlock
    status: "False"
    type: KernelDeadlock
```

For other node types, it is recommended to provide resource capacity. For example:
```yaml
- type: cpu.x86
  count: 2
  resources:
    hugepages-1Gi: 0
    hugepages-2Mi: 0
    pods: 110
    cpu: 48
    memory: 196692052Ki
    ephemeral-storage: 2537570228Ki
```

A cluster can be described by node class. `gpus` sets `nvidia.com/gpu`, the `nvidia.com/gpu.count` and `nvidia.com/gpu.product` labels, and publishes the GPUs through a `gpu.nvidia.com` DRA `ResourceSlice` (Kubernetes 1.34 or later). Set `dra: false` under `gpus` to skip the `ResourceSlice`. Do so for a scheduler that adds DRA GPUs to `nvidia.com/gpu`, such as KAI Scheduler: it would see each node with twice its GPUs and bind more GPU pods than the node holds. `cpus` (`sockets`, `coresPerSocket`, and optional `smt`) sets `cpu` and publishes the CPUs through a `dra.cpu` `ResourceSlice` with one device per socket, as [dra-driver-cpu](https://github.com/kubernetes-sigs/dra-driver-cpu) does. Socket `s` holds cores `s*coresPerSocket` upward, and with `smt` each core's sibling is that CPU number plus `sockets*coresPerSocket`. `racks` spreads the nodes evenly over that many racks; label and annotation values can use `{{ .rack }}`, numbered from 1. For example, 64 H100 nodes in 8 racks and 16 A100 nodes in 2 racks:
```yaml
- type: h100
  count: 64
  racks: 8
  gpus:
    count: 8
    product: NVIDIA-H100-80GB-HBM3
  resources:
    cpu: 96
    memory: 1024Gi
  labels:
    example.com/rack: "rack-{{ .rack }}"
- type: a100
  count: 16
  racks: 2
  gpus:
    count: 8
    product: NVIDIA-A100-SXM4-80GB
  resources:
    cpu: 256
    memory: 2Ti
```

Custom node types start from the default resources (110 pods and no hugepages); `resources` overrides them. A node without `cpu` or `memory` cannot fit pods that request them.

Nodes can also carry `taints`, and `resourceSlices` publishes DRA devices for other drivers. The driver name must be a DNS subdomain:
```yaml
  taints:
  - key: dedicated
    value: gpu
    effect: NoExecute
  resourceSlices:
  - driver: nic.example.com
    devices: 4
```

`address` sets the node's `InternalIP`. Every node of the type gets the same address, so point it at a host that components such as an external Slurm controller can reach:
```yaml
  address: 10.0.0.1
```

Knavigator adds nodes 128 per type at a time, so a large fleet does not overload the API server. Node names come from each entry's position and type in `nodes`, so reordering or retyping entries renames and replaces their nodes. A release installed by an older knavigator has random node names, and its first upgrade replaces those nodes once, also in steps.

There are two ways to set up virtual nodes in the cluster, both of which require [Helm v3](https://helm.sh/docs/intro/install/) to be installed on your machine.

- Using the `helm` command:

  Run the `helm install` command and provide the `values.yaml` file that specifies the types and quantities of nodes you wish to create. For example, see the [values-example.yaml](../charts/virtual-nodes/values-example.yaml) file.
  
  To deploy the nodes defined in `values-example.yaml`, use the following command:
  ```bash
  helm upgrade --install virtual-nodes charts/virtual-nodes -f charts/virtual-nodes/values-example.yaml
  ```

- Using the task specification:

  Set up virtual nodes within the `Configure` task in the workflow config file.
  
  For this example, refer to [test-custom-resource.yml](../resources/workflows/test-custom-resource.yml#L26-L34).

  The task installs the released `virtual-nodes` chart. Set `KNAVIGATOR_VIRTUAL_NODES_CHART` to a chart path, such as `charts/virtual-nodes`, to use a local copy instead.

### Nodes from a topograph model

A [topograph](https://github.com/dsx-ai-factory/topograph) model file describes a cluster's switch tree and its accelerator domains (see topograph's [modeling guide](https://github.com/dsx-ai-factory/topograph/blob/main/docs/modeling.md)). Pass one with `-topology`, and set `topology: ${topology_file}` on a node type in place of `count`. Knavigator makes one node per host of the model, named after the host. Topograph's own code reads the model and computes the labels, so each node gets the labels topograph sets on a real cluster of the same shape:

- `fabric.topograph.run/tier-0` names the switch nearest the node, `tier-1` the one above it, and so on.
- `accelerator.topograph.run/domain` and `accelerator.topograph.run/sub-domain` name the node's accelerator domain, such as an NVLink domain, and its sub-domain.
- The model's own labels, and the annotations topograph's `kwok-nodes` sets.

Any scheduler that reads these labels can run on the model, and a workflow can map them to the labels another scheduler reads. Label and annotation values of the node type can use `{{ .domain }}`, `{{ .subdomain }}`, `{{ .tier0 }}`, `{{ .tier1 }}` and so on, with the same values as topograph's labels, and the node type's own labels win over the model's. These nodes need `virtual-nodes` chart 0.5.0 or later; until it is released, set `KNAVIGATOR_VIRTUAL_NODES_CHART` to the repository's `charts/virtual-nodes`.

Workflows refer to groups by number, so one workflow fits any model. Each node gets `topology.knavigator.nvidia.com/<level>` with its group number at that level and `topology.knavigator.nvidia.com/<level>-node` with its place in the group, both from 0 in file order. The levels are `domain`, `subdomain`, `tier0`, `tier1` and so on. `-topology` also sets workflow variables: `topology_file`, `topology_nodes`, and for each level `topology_<level>_groups` and `topology_<level>_size`, the node count of group 0. For example,
```yaml
- type: gpu-tray
  topology: ${topology_file}
  gpus:
    count: 4
```
```bash
./bin/knavigator -topology my-cluster.yaml -workflow config-nodes.yaml,run.yaml
```

The model can live outside this repository. [resources/topology](../resources/topology) has two small examples, and the [topology model benchmark](../resources/benchmarks/README.md#topology-model-benchmark-test) runs a placement check on any model. Until a `virtual-nodes` chart with `hosts` is released, set `KNAVIGATOR_VIRTUAL_NODES_CHART=charts/virtual-nodes`.

> :warning: **Warning:** Ensure you deploy virtual nodes as the final step before launching `knavigator`. If you deploy any components after virtual nodes are created, the pods for these components might be assigned to virtual nodes, which could break their functionality.

## Running Knavigator

Knavigator can be deployed inside a Kubernetes cluster or used externally from outside the cluster.

### Running Knavigator outside the cluster

To use Knavigator outside the cluster, run
```bash
./bin/knavigator -workflow <workflow>
```

Additionally, you can use the `-cleanup` flag to remove any leftover objects created by the test, and the `-v` flag to increase verbosity. For usage instructions, use the `-h` flag.

For example,
```bash
./bin/knavigator -workflow resources/workflows/k8s/test-job.yml -v 4 -cleanup
```

In this mode, Knavigator requires the `KUBECONFIG` environment variable or the presence of the `-kubeconfig` or `-kubectx` command-line arguments.

### Workflow variables

Workflow files can reference `${name}` or `${name:-default}`, and `-var name=value` (repeatable) sets them. Knavigator substitutes values into the file text before parsing the YAML, so `count: ${nodes:-64}` stays a number. A reference with no value and no default fails the run, and so does a `-var` that no workflow uses. For example,
```bash
./bin/knavigator -workflow my-workflow.yaml -var nodes=2048 -var gangSize=2048
```

A reference may name another, as in `${topology_${level}_size}`: inner references expand first. Names that start with `topology_` come from `-topology` and cannot be set with `-var`, and a workflow need not use them.

Substitution covers the whole file, comments included. Write `$${name}` for a literal `${name}`, such as a shell variable in a container command. A default cannot contain `}`. Quote a reference when its value may hold YAML syntax such as `: ` or `#`.

### Running Knavigator inside the cluster

To deploy Knavigator inside the cluster, follow these steps:

- Create a service account and bind it to the `cluster-admin` role. Refer to [rbac.yml](examples/knavigator/rbac.yml) for an example.

- Deploy a pod or job that uses the service account and executes the Knavigator command, for example [test-job.yml](examples/knavigator/test-job.yml).

```bash
kubectl apply -f docs/examples/knavigator/rbac.yml

kubectl apply -f docs/examples/knavigator/test-job.yml
```
