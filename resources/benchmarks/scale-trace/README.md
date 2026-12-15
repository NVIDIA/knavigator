# Scale Trace Benchmark

The scale trace asks how a scheduler handles a large fleet that is both busy and asked to drain. It replays the [mixed trace](../README.md#mixed-trace-benchmark-test) on 4096 virtual 8-GPU nodes with jobs arriving 16 times as fast on a 64 times larger fleet, and adds five gangs of more than three quarters of the fleet at the highest priority. The last of them takes the whole fleet. No two of the five can run at once, so each one needs the fleet drained, while thousands of small jobs could keep the GPUs busy in the meantime.

| Class | Jobs | Arrivals | GPUs per pod | Pods per job |
| --- | --- | --- | --- | --- |
| inference | 9600 | every 0.375 s on average | 1 | 1 |
| training | 3200 | every 2.5 s on average | 2, 4 or 8 | 1, or a gang of 2 to 48 whole nodes for 22.5% |
| huge | 4 | at 1200 s, then every 1500 s | 8 | 3200, 3328, 3456 or 3584 |
| fleet | 1 | at 2400 s | 8 | 4096 |

That is 12805 jobs and 39009 pods, about 217000 GPU-hours. The work exceeds what the fleet can run while jobs arrive, so a perfect scheduler would keep every GPU busy until the queue empties.

Every scheduler replays the same [`run-trace.yaml`](workflows/run-trace.yaml) on the same [fleet](workflows/config-nodes.yaml). Only the job template and the scheduler's own setup differ. With the default settings, `results.json` reports `trace_digest: dbe907b7a896`. Compare runs only when their digests match.

| File | Purpose |
| --- | --- |
| `workflows/config-nodes.yaml` | The fleet and the trace's priority classes |
| `workflows/run-trace.yaml` | The trace; the scheduler's template comes in as `BENCHMARK_TEMPLATE` |
| `workflows/run-mixed-1024.yaml` | Eight hours of mixed gangs and single-node jobs on 1024 nodes, for `PRESET=mixed-1024` |
| `workflows/config-kueue.yaml`, `templates/kueue/` | Kueue queue and job template |
| `workflows/config-volcano.yaml`, `templates/volcano/` | Volcano scheduler settings and job template |
| `workflows/config-yunikorn.yaml`, `templates/yunikorn/` | YuniKorn queue and job template |
| `kwok-stage.yaml` | Completes each pod after its runtime, counted from the container start |
| `kind.yaml` | A kind cluster with the controller-manager rate limit raised and GPU packing in kube-scheduler |
| `kube-scheduler.yaml` | The kube-scheduler configuration that `kind.yaml` mounts |
| `presets/` | The smoke, high-pressure, one-hour pressure and 1024-node mixed settings |

slurm-bridge replays the same workflow from its own harness, `hack/benchmark/scale-trace` in the slurm-bridge repository.

## Fairness

The configuration gives every scheduler the same chance:

- No scheduler preempts. The priority classes are the trace priority plus 100, so they keep the trace's order. The priority classes set `preemptionPolicy: Never`, so kube-scheduler does not preempt either. The Kueue queue sets preemption to `Never`. Volcano runs without its preempt and reclaim actions. Slurm runs without a `PreemptType`.
- Quota never limits a job. The Kueue quota is the fleet's GPUs.
- Every scheduler packs GPUs. Without that, single GPU pods spread over many nodes and leave too few whole nodes for a large gang. Volcano's binpack weighs `nvidia.com/gpu`. Kueue admits by quota and leaves placement to kube-scheduler, which [`kind.yaml`](kind.yaml) sets to score `nvidia.com/gpu` with `MostAllocated`. On another cluster, give kube-scheduler the same [`kube-scheduler.yaml`](kube-scheduler.yaml).
- The nodes publish their GPUs only as the `nvidia.com/gpu` resource by default. With a DRA ResourceSlice as well, a scheduler that reads both counts 16 GPUs per node and can place two 8-GPU pods on one node. Set `BENCHMARK_GPU_DRA=true` only for a scheduler that reads one or the other.
- The KWOK stage counts each runtime from the container start. A scheduler that updates a running pod does not lengthen its runtime.
- `-results` fails a run that places more GPUs on a node than it has.

The trace priorities give the five big gangs priority 1000. A scheduler that honors priority strictly drains for them, which costs utilization. That is part of what the trace measures.

## Prerequisites

The published runs used a 24-core host with 64 GB of memory and a kind cluster of one control plane and nine workers. A 4096-node run needs:

- Host limits for kind: `fs.inotify.max_user_instances=65535` and `kernel.keys.maxkeys=2000`. With lower limits, kind workers do not register.
- kube-controller-manager at `--kube-api-qps=200 --kube-api-burst=400`. At the default 20 QPS, the Job controller creates about 7 pods per second, and the run measures pod creation instead of scheduling. [`kind.yaml`](kind.yaml) sets both. Create the cluster from the repository root, since `kind.yaml` mounts the kube-scheduler configuration by a relative path.
- KWOK with more workers than its default 4. The published runs raised `podPlayStageParallelism` and `nodeLeaseParallelism` in the KWOK controller's configuration to 16, and ran the controller on the control plane.
- A node chart that never names a node with an all-digit suffix. Slurm read such names as host numbers and left 22 of 4096 nodes out of its partition, so the 4096-node gang never started. The chart has done this since [#231](https://github.com/NVIDIA/knavigator/pull/231). The run scripts use this checkout's `charts/virtual-nodes`.
- Memory. Cap each kind node (`docker update --memory`) so one runaway component cannot take the host. The published runs used 20 GB for the control plane and 12 GB for each worker. Keep Prometheus, if you run it, off the node of any large scheduler component.
- `make build`, for `bin/knavigator`.

## Run

Each run script sets up the KWOK stage, builds the fleet, configures the scheduler and replays the trace. Extra flags go to knavigator. `-results DIR` waits for every job and writes `results.json`. The script swaps KWOK's `pod-complete` stage for its own during the run and puts it back on exit. `-kubeconfig` and `-kubectx` apply to the stage changes too.

### Smoke test, 64 nodes

A plumbing check that fits a laptop. It scales the fleet, the big gangs and the arrival rates down by 64, replays 180 jobs at 60 times speed, and should take about 10 minutes. Its numbers say nothing about scale.

```bash
kind create cluster --config resources/benchmarks/scale-trace/kind.yaml
source scripts/env.sh && deploy_kwok
./scripts/schedulers/kueue.sh
PRESET=smoke ./scripts/benchmarks/scale-trace/run-kueue.sh -results ./results-kueue-smoke
```

Volcano needs its job controller rate limit raised to match kube-controller-manager, or it creates pods at 50 per second:

```bash
./scripts/schedulers/volcano.sh
helm upgrade volcano volcano-sh/volcano -n volcano-system --version v1.16.0 --reuse-values --wait \
  --set custom.controller_kube_api_qps=200 --set custom.controller_kube_api_burst=400
PRESET=smoke ./scripts/benchmarks/scale-trace/run-volcano.sh -results ./results-volcano-smoke
```

### 4096 nodes

For a dedicated host or CI. Building the fleet takes about 70 minutes, since nodes are added 128 at a time. The trace then runs for 75 to 115 minutes of wall time at the default 7 times speed. Deleting the 39009 pods afterwards takes another 15 to 30 minutes. A second run on the same fleet skips the build; adding no nodes takes a few minutes. The job names repeat, so delete the last run's Jobs first: `kubectl -n scale-trace delete jobs --all`.

Kueue's controller runs out of memory at its default 512Mi limit partway through the trace, so raise it first:

```bash
kubectl -n kueue-system set resources deployment kueue-controller-manager -c manager \
  --requests=memory=4Gi --limits=memory=4Gi
./scripts/benchmarks/scale-trace/run-kueue.sh -results ./results-kueue -results.timeout 240m
```

Use `run-volcano.sh` the same way for Volcano, and `run-yunikorn.sh` for YuniKorn after `./scripts/schedulers/yunikorn.sh`. YuniKorn runs each gang as placeholder pods first, in the same namespace and with the same GPU requests. Volcano and Kueue have started all 12805 jobs at 4096 nodes. The Kueue quota covers 4096 nodes; set `BENCHMARK_KUEUE_GPUS` to eight times the node count for another fleet size. `run-kueue.sh` recreates the queue on each run, so the quota always matches.

## Results

`results.json` reports simulated seconds. Divide by the speedup for wall time.

| Field | Meaning |
| --- | --- |
| `trace_digest` | Must match between runs you compare; `dbe907b7a896` for the defaults |
| `jobs_started`, `pods_unscheduled`, `pods_failed` | A valid run starts all 12805 jobs, including the 4096-node gang |
| `gpu_utilization` | GPU time used over the fleet's GPU time, from the first submit to the last finish |
| `makespan_sec` | First submit to last finish; the capacity bound for the default trace is about 23800 s |
| `job_wait_sec` | Mean, p95 and max of each job's wait for its last pod to start |
| `wait_by_class` | The same per class; `huge` and `fleet` show when the big gangs started |
| `idle_waiting_gpu_hours` | GPU time left idle while jobs waited |

## Knobs

These settings are workflow variables. Set one with `-var NAME=VALUE` on the run script, or as an environment variable, which slurm-bridge's harness reads too. The defaults are the published 4096-node run.

| Knob | Default | Variable |
| --- | --- | --- |
| Fleet size | 4096 nodes of 8 GPUs | `BENCHMARK_NODES`, `BENCHMARK_GPUS_PER_NODE` |
| Arrival rate | 0.375 s and 2.5 s mean gaps | `BENCHMARK_INFERENCE_ARRIVAL_INTERVAL`, `BENCHMARK_TRAINING_ARRIVAL_INTERVAL` |
| Job count | 9600 inference, 3200 training, 4 huge | `BENCHMARK_INFERENCE_JOBS`, `BENCHMARK_TRAINING_JOBS`, `BENCHMARK_HUGE_JOBS` |
| Gang mix | 22.5% of training as gangs of `[2, 2, 4, 8, 16, 48]` | `BENCHMARK_TRAINING_FRACTION`, `BENCHMARK_TRAINING_SIZES` |
| Big gangs | `[3200, 3328, 3456, 3584]` from 1200 s every 1500 s; `[4096]` at 2400 s | `BENCHMARK_HUGE_SIZES`, `BENCHMARK_HUGE_START`, `BENCHMARK_HUGE_INTERVAL`, `BENCHMARK_FLEET_SIZES`, `BENCHMARK_FLEET_START` |
| Runtimes | log-normal, mu 5.0 and 8.4, sigma 0.9 and 1.1, capped at 1200 s and 14400 s | `BENCHMARK_INFERENCE_RUNTIME_MU`, `_SIGMA`, `_MAX`, and the same for `TRAINING` |
| Time limit | twice the runtime | `BENCHMARK_TIMELIMIT_FACTOR` |
| Random draw | seed 0 | `BENCHMARK_SEED` |
| Replay speed | 7 | `SPEEDUP`, or `-speedup` |
| Namespace | `scale-trace` | `BENCHMARK_NAMESPACE` |
| Pod size | 1 CPU, 8Gi | `BENCHMARK_POD_CPUS`, `BENCHMARK_POD_MEMORY` |
| Resource names | `cpu`, `nvidia.com/gpu` | `BENCHMARK_CPU_RESOURCE`, `BENCHMARK_GPU_RESOURCE` |
| Fleet build timeout | 90m | `BENCHMARK_NODES_TIMEOUT` |
| Kueue quota | 32768 GPUs | `BENCHMARK_KUEUE_GPUS` |

The Kueue template ignores `BENCHMARK_EXCLUSIVE`, `BENCHMARK_POD_DEVICES` and the time limit. A template for a scheduler that supports them can use them.

Scale the big gang sizes with the fleet. Each must stay above three quarters of it, and the fleet gang equal to it, or the trace no longer forces a drain.

### High pressure

`PRESET=pressure` doubles both arrival rates on the same fleet, with the same jobs:

```bash
PRESET=pressure ./scripts/benchmarks/scale-trace/run-kueue.sh -results ./results-kueue-pressure -results.timeout 240m
```

The same work arrives in half the time, so about twice as many jobs wait at the peak. That stresses how the scheduler sorts and scans a deep queue, the API load of a backlog, and whether small jobs still backfill around the drains. The trace digest changes, so compare pressure runs only with each other.

### One hour under pressure

`PRESET=pressure-512` runs the pressure arrivals on 512 nodes in real time. It asks how much work each scheduler finishes in the first hour of a deep queue. At 7 times speed, a scheduler's fixed delays per job count 7 times over against the runtimes; in real time they count at their true size. The fleet builds in a few minutes on a laptop-sized host.

```bash
PRESET=pressure-512 ./scripts/benchmarks/scale-trace/run-kueue.sh -results ./results-kueue-p512 \
  -results.report-interval 60m -results.timeout 70m
```

`partial-001.json` holds the run at the one-hour mark: utilization, jobs started and finished, and the waits so far. Compare it across schedulers, not `results.json`, which stops at the timeout while jobs still wait. The training gangs add sizes of 128 and 256 nodes, a quarter and half of the fleet, so the trace has jobs of every size up to the drains. Compare these runs only with each other.

### Eight hours on 1024 nodes

`PRESET=mixed-1024` replays [`run-mixed-1024.yaml`](workflows/run-mixed-1024.yaml) on 1024 nodes of 8 GPUs at twice real speed, so a run takes about 4 hours of wall time. Many short gangs, mid and large gangs and single-node jobs keep the fleet full, and four gangs of most of the fleet each need it drained. The first hour arrives at about 1.5 times the fleet and leaves a backlog. Later hours arrive at about 1 time. Time limits are 1.2 times the runtime. The trace digest is `6fa018df40b6`.

| Class | Jobs | Arrivals | Pods | Runtime |
| --- | --- | --- | --- | --- |
| `multinode-small` | 19200, and 1600 more in hour 1 | every 1.5 s | gangs of 2 or 4 whole nodes | 5 to 30 s |
| `multinode-mid` | 300, and 25 more in hour 1 | every 96 s | gangs of 8, 16 or 32 whole nodes | 5 to 20 minutes |
| `multinode-large` | 131, and 11 more in hour 1 | every 220 s | gangs of 64 or 128 whole nodes | 5 to 10 minutes |
| `inference` | 46500, and 3900 more in hour 1 | every 0.62 s | 1 pod of 8 GPUs, or 4 GPUs for 1 in 4 | median 5 minutes, at most 30 |
| `huge` | 4 | at 30 minutes, then every 2 hours | gangs of 704 or 768 nodes | about 15 minutes |

The trace ends with a 1024-node gang that arrives after the eight hours and never runs, so end the run with `-results.timeout`. About 140k pods come and go, more than etcd's default 2 GiB quota holds, so `kind.yaml` raises it to 8 GiB. Size the schedulers as for 4096 nodes, and give YuniKorn more room too, since its scheduler ran out of memory at the chart default:

```bash
kubectl -n yunikorn set resources deployment yunikorn-scheduler -c yunikorn-scheduler-k8s \
  --requests=cpu=4,memory=8Gi --limits=cpu=16,memory=8Gi
PRESET=mixed-1024 ./scripts/benchmarks/scale-trace/run-yunikorn.sh -results ./results-yunikorn-1024 \
  -results.timeout 250m
```

Compare these runs only with each other.
