# node-resource-exporter

Deploys `node-resource-exporter`, which publishes three Prometheus gauges for each node and tracked resource: `node_resource_requests`, `node_resource_limits` and `node_resource_occupancy` (a percentage). Each carries the `node` and `resource` labels plus the node labels named in `cmd.nodeLabels`. The chart also creates a ClusterRole that reads the core API group, and a ServiceMonitor so Prometheus scrapes the exporter.

## Prerequisites

- The Prometheus Operator CRDs, for the ServiceMonitor (or set `monitoring.enabled=false`). [docs/deployment.md](../../docs/deployment.md) installs them with kube-prometheus-stack.
- Helm 3.

## Install

From a clone of the repository, as `scripts/env.sh` does:

```bash
helm upgrade --install -n monitoring --create-namespace node-resource-exporter charts/node-resource-exporter
```

## Values

[values.schema.json](values.schema.json) types every value below, so Helm rejects a mistyped value before rendering.

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| `replicaCount` | integer | `1` | Deployment replicas, unless `autoscaling.enabled`. |
| `image.repository` | string | `ghcr.io/nvidia/knavigator` | Image that holds the exporter binary. |
| `image.pullPolicy` | string | `IfNotPresent` | Image pull policy. |
| `image.tag` | string | `ff4aeb1` | Image tag. Empty uses the chart `appVersion`. |
| `imagePullSecrets` | list | `[]` | Pull secrets, each with a `name`. |
| `nameOverride` | string | `""` | Replaces the chart name in resource names. |
| `fullnameOverride` | string | `""` | Replaces the whole resource name. |
| `cmd.port` | integer | `9090` | Metrics port (`-p`). |
| `cmd.namespace` | string | `default` | Namespace whose pods are counted (`-n`). Empty counts every namespace. |
| `cmd.resources` | string | `cpu,memory,nvidia.com/gpu` | Comma-separated resources to export (`-r`). |
| `cmd.nodeLabels` | string | `nodeInstance,nodeType` | Comma-separated node labels added to the metrics (`-l`). |
| `cmd.verbosity` | integer | `1` | Log verbosity (`-v`). |
| `serviceAccount.create` | boolean | `true` | Create a ServiceAccount. |
| `serviceAccount.automount` | boolean | `true` | Mount its API credentials. |
| `serviceAccount.annotations` | map | `{}` | ServiceAccount annotations. |
| `serviceAccount.name` | string | `""` | ServiceAccount name. Empty uses the full name when `create` is true, else `default`. |
| `podAnnotations` | map | `{}` | Pod annotations. |
| `podLabels` | map | `{}` | Extra pod labels. |
| `podSecurityContext` | object | `{}` | Pod `securityContext`. |
| `securityContext` | object | non-root user 65534, read-only root filesystem, no privilege escalation, all capabilities dropped, `RuntimeDefault` seccomp | Container `securityContext`. Set it to `{}` or your own values to override the default. |
| `service.type` | string | `ClusterIP` | Service type. |
| `service.port` | integer | `8080` | Service port, forwarded to the metrics port. |
| `ingress.enabled` | boolean | `false` | Create an Ingress. |
| `ingress.className` | string | `""` | Ingress class. |
| `ingress.annotations` | map | `{}` | Ingress annotations. |
| `ingress.hosts` | list | one host, `chart-example.local` | Hosts, each with `host` and `paths` (`path`, `pathType`). |
| `ingress.tls` | list | `[]` | TLS entries, each with `secretName` and `hosts`. |
| `resources` | object | `{}` | Container resource requests and limits. |
| `livenessProbe` | object | HTTP `/` | Not used by the templates. |
| `readinessProbe` | object | HTTP `/` | Not used by the templates. |
| `autoscaling.enabled` | boolean | `false` | Create a HorizontalPodAutoscaler instead of setting `replicas`. |
| `autoscaling.minReplicas` | integer | `1` | HPA minimum. |
| `autoscaling.maxReplicas` | integer | `100` | HPA maximum. |
| `autoscaling.targetCPUUtilizationPercentage` | integer | `80` | CPU target. |
| `autoscaling.targetMemoryUtilizationPercentage` | integer | unset | Memory target. |
| `volumes` | list | `[]` | Extra pod volumes. |
| `volumeMounts` | list | `[]` | Extra container volume mounts. |
| `nodeSelector` | map | `{}` | Pod node selector. |
| `tolerations` | list | `[]` | Pod tolerations. |
| `affinity` | object | `{}` | Pod affinity. |
| `monitoring.enabled` | boolean | `true` | Create the ServiceMonitor. |

## Tests

The [helm-unittest](https://github.com/helm-unittest/helm-unittest) suites in `tests/` run in CI; the plugin version is pinned in `.github/workflows/helm.yml`.

```bash
helm unittest charts/node-resource-exporter
```
