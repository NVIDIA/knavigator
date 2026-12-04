# Knavigator and the Kubernetes Scheduler Tests

You want to measure scheduling, and you find two kinds of tools. Kubernetes ships its own scheduler tests. Knavigator runs workloads against a cluster. They answer different questions, and their numbers do not line up. We explain which one fits your question and how to read results from both.

## When to use which

Use the Kubernetes in-tree tests when:

- You change the default kube-scheduler or write a plugin for it.
- You want the cost of each plugin and extension point.
- You want a regression gate on raw scheduling throughput.
- You need a functional pass or fail check of default scheduler behavior.

Use Knavigator when:

- You compare batch schedulers or queue managers, such as Kueue, Volcano, YuniKorn or JobSet.
- You care about outcomes for jobs: makespan, GPU utilization, wait, gang assembly, evictions and fragmentation.
- You want the whole control plane in the loop, including controllers, admission and queues.
- You want to replay a trace of jobs on a fleet of virtual GPU nodes.

## The upstream tests

[scheduler_perf](https://github.com/kubernetes/kubernetes/tree/master/test/integration/scheduler_perf) starts an API server in the test process and runs the default kube-scheduler against it. Nodes are API objects only. There is no kubelet, so pods are scheduled and never run.

It reports `SchedulingThroughput`, the pods scheduled in each 1s window, as the average and the 50th, 90th, 95th and 99th percentiles. It also collects scheduling attempt latency and the latency of each plugin and extension point. Each workload can set a throughput threshold. A periodic CI job (`ci-benchmark-scheduler-perf`) fails when throughput drops below it, and [perf-dash](https://perf-dash.k8s.io/) charts the results. Workloads labeled `integration-test` also run in the Kubernetes integration job. The largest workloads use 20000 nodes.

[test/integration/scheduler](https://github.com/kubernetes/kubernetes/tree/master/test/integration/scheduler) and [test/e2e/scheduling](https://github.com/kubernetes/kubernetes/tree/master/test/e2e/scheduling) are functional tests. They check that the default scheduler does the right thing, such as filtering, scoring, preemption and gang scheduling. They pass or fail. They do not measure performance.

## How they differ

| | scheduler_perf | Upstream integration and e2e | Knavigator |
| --- | --- | --- | --- |
| Question | How fast is the default scheduler? | Is the default scheduler correct? | How well does a batch scheduler serve jobs? |
| Scheduler under test | Default kube-scheduler, in process | Default kube-scheduler | Any scheduler on the cluster; templates for Kueue, Volcano, YuniKorn, JobSet and plain Jobs |
| Control plane | API server in the test process; no controllers or kubelet | Test API server, or a real cluster for e2e | A real cluster, such as kind, with all controllers |
| Nodes | Node objects only | Node objects, or real nodes for e2e | KWOK virtual nodes, or real nodes |
| Workload unit | Pods from templates | Pods and objects per test case | Jobs and custom resources from [templates](../resources/templates), or a replayed trace |
| Main results | Throughput; attempt, plugin and extension point latency | Pass or fail | Makespan, GPU utilization, pod and job wait, scheduling throughput, gang assembly, evictions, fragmentation ([metrics](metrics.md)) |
| Gate | Per workload throughput threshold in CI | Test failure | None; it reports metrics, and `-aggregate` combines repeated runs |
| Typical scale | Up to 20000 nodes | Small | Hundreds to thousands of virtual nodes |

## Comparing numbers

Do not compare pods per second from the two tools. They measure different things. Knavigator's `scheduling_throughput` uses the same one-second windows and percentiles as `SchedulingThroughput`, so the definition matches, but the numbers still do not.

scheduler_perf measures the scheduler alone. No controllers or kubelets compete with it for the API server.

Knavigator measures the whole path from submission to a placed pod. On KWOK, that path often limits the rate before the scheduler does:

- When pods come from batch/v1 Jobs, the Job controller in kube-controller-manager creates them and cleans them up. Each pod costs it several API calls.
- kube-controller-manager talks to the API server at 20 QPS with a burst of 30 by default ([defaults](https://github.com/kubernetes/kubernetes/tree/master/pkg/controller/apis/config/v1alpha1/defaults.go)). In our runs this held KWOK clusters to about 7 pods/s.
- Pod timestamps have 1s resolution, so short waits and rates carry about a second of error.

To raise the limit, pass `--kube-api-qps` and `--kube-api-burst` to kube-controller-manager. On kind, set them as `controllerManager` extra args in a kubeadm config patch, and pass that kind config to `scripts/create-test-cluster.sh --config`. The repo's scripts keep the defaults. A scheduler with its own controller, such as Volcano, has its own client limits to check too.

Wait times also differ in scope:

- Knavigator's `pod_wait_sec` runs from pod creation until the pod is scheduled. It includes time the pod sits in the scheduler's queue or behind a scheduling gate.
- Knavigator's `job_wait_sec` runs from submission until the job's last pod is scheduled. It includes queue and admission time before any pod exists, as with Kueue.
- The default scheduler's `scheduler_pod_scheduling_sli_duration_seconds` ([metrics.go](https://github.com/kubernetes/kubernetes/tree/master/pkg/scheduler/metrics/metrics.go)) starts when the pod enters the scheduling queue. It replaced `scheduler_pod_scheduling_duration_seconds`.

Pod wait is the closest match, but it is not the same number. A scheduler other than kube-scheduler may not export that metric at all.

## Known gaps

Knavigator does not cover these parts of the upstream tests:

- No plugin or extension point latency. Knavigator watches the API, not the scheduler's internals.
- No barrier on internal scheduling stages. scheduler_perf's `barrier` op can wait until pods have been attempted or scheduled. Knavigator sees only what reaches the API server.
- No workloads that mix pod affinity, anti-affinity or topology spread. Its templates focus on GPU jobs and gangs.

The upstream tests do not cover the other direction. They do not run external batch schedulers, queues or job controllers. They do not report makespan, utilization, gang assembly, evictions or fragmentation.
