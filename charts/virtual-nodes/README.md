# virtual-nodes

Creates [KWOK](https://kwok.sigs.k8s.io) virtual nodes, so knavigator can test Kubernetes schedulers on a cluster of any size without real machines. Each entry in `nodes` renders `count` Node objects, marked Ready, that the KWOK controller keeps alive. With `gpus`, `cpus` or `resourceSlices`, the chart also publishes DRA `ResourceSlice` objects for each node, which needs Kubernetes 1.34 or later.

## Prerequisites

- The KWOK controller and stages in the cluster: `./scripts/install_kwok.sh`, as [docs/deployment.md](../../docs/deployment.md) describes.
- Helm 3.

## Install

From a clone of the repository, with the nodes in [values-example.yaml](values-example.yaml):

```bash
helm upgrade --install virtual-nodes charts/virtual-nodes -f charts/virtual-nodes/values-example.yaml
```

Knavigator's `Configure` task installs this chart itself, from the Helm repository at `https://nvidia.github.io/knavigator/helm-charts`. Releases there can trail this directory; set `KNAVIGATOR_VIRTUAL_NODES_CHART=charts/virtual-nodes` to use the local chart instead.

## Values

[values.schema.json](values.schema.json) types every value below, so Helm rejects a mistyped value before rendering.

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| `nodes` | list | `[]` | Node types to create, one entry per type. |

Each entry in `nodes`:

| Field | Type | Description |
|-------|------|-------------|
| `type` | string | Required. `dgxa100.40g`, `dgxa100.80g` and `dgxh100.80g` have predefined resources (below); any other name is a custom type. |
| `count` | integer | Required. Number of nodes. |
| `upTo` | integer | Render only the first `upTo` nodes. Knavigator sets it to add a large fleet in steps. |
| `labels` | map | Extra node labels. Values are templates that can use `{{ .rack }}` and `{{ .index }}`. |
| `annotations` | map | Extra node annotations, templated like `labels`. |
| `conditions` | list | Conditions added after the four kubelet conditions, each with `message`, `reason`, `status` and `type`. |
| `resources` | map | Capacity and allocatable of a custom type, merged over `pods: 110`, `hugepages-1Gi: 0` and `hugepages-2Mi: 0`. Ignored for the predefined types. |
| `taints` | list | Node taints, as in a Node spec. |
| `address` | string | InternalIP of every node of this type. |
| `racks` | integer | Spread the nodes evenly over this many racks, numbered from 1 as `{{ .rack }}`. Default 1. |
| `hosts` | list | One node per host in place of `count` nodes, each with a `name` and optional `labels`, `annotations` and template `values` such as `{{ .domain }}`. The type's own labels and annotations win. Knavigator fills it from a topology model. |
| `gpus.count` | integer | Sets `nvidia.com/gpu` and the `nvidia.com/gpu.count` label. |
| `gpus.product` | string | Sets the `nvidia.com/gpu.product` label and the `productName` device attribute. |
| `gpus.dra` | boolean | `false` skips the `gpu.nvidia.com` ResourceSlice, for schedulers that would count each GPU twice. Default true. |
| `cpus.sockets` | integer | Sockets per node. With `cpus`, the chart sets `cpu` and publishes a `dra.cpu` ResourceSlice with one device per socket. |
| `cpus.coresPerSocket` | integer | Cores per socket. |
| `cpus.smt` | boolean | Two CPUs per core. Default false. |
| `resourceSlices[].driver` | string | DRA driver name, a DNS subdomain such as `nic.example.com`. |
| `resourceSlices[].devices` | integer | Devices in the slice. |
| `resourceSlices[].attributes` | map | Attributes of every device, as in a ResourceSlice device. |

Predefined types, each with `pods: 110` and no hugepages:

| Type | `cpu` | `memory` | `nvidia.com/gpu` | `nvidia.com/mlnxnics` | `ephemeral-storage` |
|------|-------|----------|------------------|-----------------------|---------------------|
| `dgxa100.40g` | 256 | 1Ti | 8 | 16 | 15Ti |
| `dgxa100.80g` | 256 | 2Ti | 8 | 16 | 30Ti |
| `dgxh100.80g` | 224 | 2Ti | 8 | 16 | 30Ti |

Nodes are named `virtual-<type>-<hash>`, where the hash comes from the entry's position in `nodes`, its type and the node's index. Reordering or retyping entries renames and replaces their nodes. More examples are in [docs/deployment.md](../../docs/deployment.md#setting-up-virtual-nodes).

## Tests

The [helm-unittest](https://github.com/helm-unittest/helm-unittest) suites in `tests/` run in CI; the plugin version is pinned in `.github/workflows/helm.yml`.

```bash
helm unittest charts/virtual-nodes
```
