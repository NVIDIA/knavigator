# Benchmark Tests

This directory contains benchmark tests for the following workload managers and schedulers:

- Kueue
- Volcano
- Yunikorn
- Kai
- Run:ai

The benchmark tests involve submitting workloads intended to evaluate the scheduler's performance under specific scenarios.

These workloads are designed to fully utilize the cluster under optimal scheduling conditions.

One approach to benchmarking is to run this workload on clusters with different schedulers and then compare the average GPU occupancy of the nodes.

For all workload managers except Run:ai, the benchmark test involves two sequential workflows. The first workflow registers the CRDs, and the second workflow runs the common part of the test.
Run:ai requires additional customization and thus has a separate workflow

## Gang Scheduling Benchmark Test

The gang-scheduling benchmark workflow operates on 32 virtual GPU nodes, submitting a burst of 53 jobs with replica numbers ranging from 1 to 32 in a [predetermined order](gang-scheduling/workflows/run-test.yaml).

#### Example

To run the benchmark test for Kueue:

```bash
./scripts/benchmarks/gang-scheduling/run-kueue.sh
```

To run the benchmark test for Run:ai

```bash
./scripts/benchmarks/gang-scheduling/run-runai.sh
```

### Gang Size Sweep

The sweep asks how a scheduler handles many small gangs compared with a few very large ones. It follows the `GangScheduling` cases in Kubernetes `test/integration/scheduler_perf/podgroup/gangscheduling/performance-config.yaml`. Each shape submits 96 pods on the same 32 nodes, so only the gang size changes.

| Shape | Workflow | Upstream case |
|-------|----------|---------------|
| 32 gangs of 3 pods | [`run-test-small-gangs.yaml`](gang-scheduling/workflows/run-test-small-gangs.yaml) | `5000Nodes_1000Gangs_3000Pods` |
| 3 gangs of 32 pods | [`run-test-large-gangs.yaml`](gang-scheduling/workflows/run-test-large-gangs.yaml) | `5000Nodes_3Gangs_3000Pods_1000PerGroup` |

The upstream test runs 3 gangs of 1000 pods on 5000 nodes. We scale that down to 3 gangs of 32 pods for three reasons:

- Each pod takes a whole 8 GPU node, and the queues in `config-kueue.yaml` and `config-yunikorn.yaml` are sized for 32 nodes.
- On KWOK, controller-manager QPS limits pod creation to about 7 pods per second. 3000 pods would take about 7 minutes to create, which would hide the scheduler time we want to measure. 96 pods take about 14 seconds.
- A 32 pod gang fills the cluster, so the three large gangs run one at a time. That is the same pressure a 1000 pod gang puts on a 1000 node cluster.

Small gangs leave 2 nodes idle in each wave, since 32 is not a multiple of 3.

Each scheduler uses its native gang mechanism through its existing config workflow. Volcano, YuniKorn and Coscheduling use the plain files. Kueue uses the `-lw` files, which submit MPIJobs with one launcher and the rest as workers.

```bash
./bin/knavigator -workflow 'resources/benchmarks/gang-scheduling/workflows/{config-nodes.yaml,config-volcano.yaml,run-test-small-gangs.yaml}'
./bin/knavigator -workflow 'resources/benchmarks/gang-scheduling/workflows/{config-nodes.yaml,config-kueue.yaml,run-test-large-gangs-lw.yaml}'
```

[`config-k8s.yaml`](gang-scheduling/workflows/config-k8s.yaml) runs the plain files on the default scheduler as a baseline. It uses the native `scheduling.k8s.io/v1alpha3` PodGroup from the same upstream test. That needs Kubernetes 1.37 or later, with the `GenericWorkload` feature gate on the API server and scheduler and `--runtime-config=scheduling.k8s.io/v1alpha3=true`.

## Mixed Trace Benchmark Test

The mixed trace benchmarks replay a day of inference and training on 64 virtual GPU nodes with a [`SubmitTrace`](../../docs/task_management.md#submittrace) task. The classes compete for the same GPUs, so a run shows how a scheduler trades inference latency against gang progress. With `-results`, `wait_by_class` reports each class's wait separately.

- [`mixed`](mixed/workflows/run-mixed.yaml) is a steady trickle. Inference is 600 short, high-priority, single-GPU jobs. Training is 200 long, low-priority jobs on 2 to 8 GPUs, about a quarter of them gangs of up to 48 nodes, all arriving at random.
- [`burst`](mixed/workflows/run-burst.yaml) adds bursts on top of a steady trickle. Inference and part of the training arrive evenly over the day, 40 training jobs land at once at hours 0 and 12, and gangs of 48 and all 64 nodes arrive at fixed hours. Gang sizes do not divide the fleet evenly, and a 64-node gang can only start once every node is free.

The run scripts replay a trace at 60 times speed and pass extra flags through to Knavigator. `TRACE=burst` selects the burst trace. Volcano and Kueue are supported. `-var nodes` sets the number of nodes, and on Kueue `-var gpuQuota` the GPU quota, which should be 8 times `nodes`; `mixed` needs at least 48 nodes and `burst` 64. `run-kueue.sh` deletes the `team` ClusterQueue before each run, so the new quota applies; a direct `knavigator` run keeps an existing queue's quota, so delete it first. The 64-CPU quota caps Kueue at 640 pods, so this suits fleets of up to 80 nodes.

#### Example

```bash
./scripts/benchmarks/mixed/run-volcano.sh -results ./results-volcano
TRACE=burst ./scripts/benchmarks/mixed/run-volcano.sh -results ./results-volcano-burst
```

## Scale Trace Benchmark Test

The [scale trace](scale-trace/README.md) replays the mixed trace on 4096 virtual GPU nodes with jobs arriving 16 times as fast on a 64 times larger fleet, plus five gangs that each need most or all of the fleet. It is the workload of a published scheduler comparison at 4096 nodes. Every scheduler replays the same trace file. Its README lists the cluster prerequisites, a 64-node smoke preset, a high-pressure preset and the knobs. Kueue is supported here, and slurm-bridge runs it from its own harness.

#### Example

```bash
PRESET=smoke ./scripts/benchmarks/scale-trace/run-kueue.sh -results ./results-kueue-smoke
./scripts/benchmarks/scale-trace/run-kueue.sh -results ./results-kueue -results.timeout 240m
```

## Scaling Benchmark Test

The scaling benchmark workflow operates on 700 virtual GPU nodes with tho workflows. The first [workflow](scaling/workflows/run-test-multi.yaml) submits is a job with 700 replicas, the second [workflow](scaling/workflows/run-test-single.yaml) submits a batch of 700 single-node jobs.

### Example

To run the benchmark test for Volcano:

```bash
./bin/knavigator -workflow 'resources/benchmarks/scaling/workflows/{config-nodes.yaml,config-volcano.yaml,run-test-multi.yaml}'
```

To run the benchmark test for Run:ai

```bash
./bin/knavigator -workflow 'resources/benchmarks/scaling/workflows/{config-nodes.yaml,config-runai.yaml,runai-test-single.yaml}'
```

## Network Topology Benchmark Test

The network topology benchmark workflow runs on 12 virtual GPU nodes, arranged to simulate a tree-like network topology.
Out of these, 5 nodes are marked as busy, leaving 7 nodes available. The workflow submits a job with 3 replicas.

From a network connectivity standpoint, the optimal assignment would be nodes n5, n7, and n8, as shown in the following diagram.

![network aware scheduling](../../docs/assets/network-aware-scheduling.png)

### Example

To run the benchmark test for Run:ai

```bash
./bin/knavigator -workflow 'resources/benchmarks/nwtopo/workflows/{config-nodes.yaml,runai-test.yaml}'
```
