# Task Management

Tasks are defined in a YAML format, in workflow files or in HTTP requests to the Knavigator server. The Task Manager parses these tasks and executes them using the Kubernetes API. Supported tasks include:

- Create/configure/modify virtual nodes
- Create/modify/delete custom resource objects
- Replay a seeded synthetic workload trace, or a recorded one from a CSV file
- Check the spec and status of custom resource objects
- Check the spec and status of nodes
- Check the spec and status of pods
- Sleep for a specified duration
- End a capability probe for `probes.json`

## SubmitTrace

`SubmitTrace` generates a seeded workload from one or more job classes and submits each job from a registered template at its arrival time. Arrivals are Poisson and runtimes are log-normal. The `-speedup` flag divides both, so a trace of several hours can replay in minutes, and the results report the same factor (see [Time Compression](metrics.md#time-compression)). A `speedup` param in the task must match `-speedup`. The same `seed` and classes always give the same trace.

Each job gets these template parameters on top of `params`: `jobId`, `class`, `account`, `fairShareWeight` (see [Accounts and arrival shapes](#accounts-and-arrival-shapes)), `gangSize`, `gpus`, `priority`, `runtime` (scaled, as a duration string), `timeLimitSeconds` and `timeLimitMinutes` (the scaled runtime times `timeLimitFactor`, rounded up), and `traceDigest`, which `-results` reports as `trace_digest`.

```yaml
- id: trace
  type: SubmitTrace
  params:
    refTaskId: job
    seed: 0
    timeLimitFactor: 2
    params:
      namespace: default
    classes:
    - name: inference
      jobs: 600
      arrivalInterval: 24      # mean seconds between arrivals
      runtime: {mu: 5.0, sigma: 0.9, max: 1200}  # log-seconds; max in seconds
      gpus: [1]
      priorities: [100, 100, 500]
      accounts:
      - {name: inference, weight: 1}
    - name: training
      jobs: 200
      arrivalInterval: 160
      runtime: {mu: 8.4, sigma: 1.1, max: 14400}
      gpus: [2, 4, 8]
      gangFraction: 0.225
      gangSizes: [2, 2, 4, 8, 16, 48]
      gangGpus: 8              # gang pods claim whole nodes
      priorities: [50]
      accounts:
      - {name: research, weight: 0.6}
      - {name: trading, weight: 0.4}
```

Register the template with `podNameFormat` and `podCount: "{{.gangSize}}"` so `-results` can measure each job's wait.

A class can also arrive in bursts. `start` delays the class's arrivals by that many seconds, and `regular: true` submits its jobs exactly `arrivalInterval` apart, the first at `start`, instead of drawing the gaps at random. With `arrivalInterval: 0`, every job in the class arrives at `start` at once. These two classes add a pile of 40 training jobs at hour 6 and whole-fleet gangs at hours 8 and 16, on top of the classes above:

```yaml
    - name: training-pile
      jobs: 40
      start: 21600
      arrivalInterval: 0
      runtime: {mu: 8.4, sigma: 1.1, max: 14400}
      gpus: [8]
      priorities: [50]
    - name: full-fleet
      jobs: 2
      start: 28800
      arrivalInterval: 28800
      regular: true
      runtime: {mu: 8.4, sigma: 1.1, max: 14400}
      gpus: [8]
      gangFraction: 1
      gangSizes: [64]
      priorities: [50]
```

Each class draws from its own random stream, so adding a class leaves the jobs of the others unchanged.

To replay a recorded trace, set `file` to a CSV file instead of `classes`. The header must be `job_id,account,submit_time,duration,gpus,gang_size,priority`. Times are in seconds, shifted so the first job arrives at 0, which lets an export in epoch seconds replay as is. `gpus` is per pod and `gang_size` is pods per job. Each job keeps its `job_id` as `jobId` and gets the same template parameters as a generated one, with an empty `class`, so `wait_by_class` is absent. `-speedup` and `timeLimitFactor` apply as above. Every job must request GPUs, since `-results` only records GPU pods, so filter CPU-only rows out first. The file is read when the task is built, so a bad row stops the workflow before any job is submitted. A `nameFormat` such as `trace{{.jobId}}` names each object after its trace row.

```yaml
- id: trace
  type: SubmitTrace
  params:
    refTaskId: register
    file: resources/traces/trace.csv
    params:
      namespace: default
```

[resources/workflows/k8s/test-trace.yml](../resources/workflows/k8s/test-trace.yml) replays a six-job trace on two virtual nodes. It has no check task, so run it with `-results`, which waits for the jobs to finish.

### Accounts and arrival shapes

A class can split its jobs over many generated accounts instead of a fixed `accounts` list. `accountSet` names `count` accounts `prefix` plus a zero-padded number (`tenant-001` to `tenant-200`) and shares the class's `jobs` over them. Every account gets `minJobs` first, and the rest follow `distribution`: `uniform` (the default), `lognormal` (`mu`, `sigma` over the account number, so a few busy accounts and a long tail) or `gaussian` (`mean`, `stddev` as account numbers; default the middle account and a sixth of `count`).

`arrival` places the class's jobs at random times in a window instead of using `arrivalInterval`. `shape: uniform` is a constant rate. `shape: gaussian` ramps up, peaks and ramps down, around `mean` seconds into the window with spread `stddev` (default the middle and a sixth of `duration`). All times are in seconds from the class's `start`.

```yaml
    - name: tenants
      jobs: 20000
      accountSet:
        prefix: tenant-
        count: 200
        minJobs: 5
        distribution: {type: lognormal, mu: 3.0, sigma: 1.0}
      arrival: {shape: gaussian, duration: 600}
      runtime: {mu: 4.0, sigma: 0.8, max: 600}
      gpus: [1]
```

`accounts` and `accountSet` shape demand: how much work each account submits. `fairShareWeights`, a task param next to `classes` or `file`, sets what each account is owed relative to the others, and `-results` reports it next to each account's use in `share_by_account` (see [Run Results](metrics.md#run-results)). `fairShareWeights: {research: 2, trading: 1}` owes `research` twice the share of `trading`. An account not listed weighs 1, so without `fairShareWeights` every account is owed the same. Each weight must be a number from 0.000001 to 1000000, and each name must be an account that a class or the file lists, so a misspelled one stops the workflow before the task submits a job. Each job gets its account's weight as the `fairShareWeight` template parameter. A plain `SubmitObj` can set `account` and `fairShareWeight` in its `params` too. The weights are not part of the trace, so they do not change `trace_digest`.

### Open-ended runs

Set `jobs: -1` on a class with a positive `arrivalInterval` to keep submitting until you stop the run. With `-results`, Ctrl+C then stops submission, waits for the submitted jobs to finish, and writes the results as usual; a second Ctrl+C exits at once. Without `-results`, Ctrl+C stops submission and the cleanup deletes the submitted jobs. Stopping ends the workflow, so make an open-ended `SubmitTrace` its last task: tasks after it do not run. An `accountSet` on such a class draws each job's account by its distribution (`minJobs` does not apply). Add `-results.report-interval 2m` to write `partial-<n>.json` into the results directory every two minutes. Each file summarizes the whole run up to that point, so a run you stop early still leaves numbers behind. A new run removes the `partial-*.json` files an earlier one left in the directory.

### Waiting for the scheduler to see virtual nodes

Virtual nodes exist as soon as `Configure` returns, but a scheduler may not have cached them yet. Submit one small job and wait for its pod to run before the real load, so the first jobs are not judged against a scheduler that cannot place them. Register the job's template as for any other workflow:

```yaml
- id: canary
  type: SubmitObj
  params:
    refTaskId: register
    count: 1
    params:
      replicas: 1
      ttl: 30s
- id: canary-running
  type: CheckPod
  params:
    refTaskId: canary
    status: Running
    timeout: 5m
```

## EndProbe

`EndProbe` closes the evidence window of a capability probe of the Scheduling Capabilities Suite. With `-results`, Knavigator writes each ended probe to `probes.json`. See [Probes](metrics.md#probes).

```yaml
- id: gang-end
  type: EndProbe
  params:
    capability: gang
    params:
      jobs: [gang-a, gang-b]
      size: 2
      grace_sec: 5
    timeout: 5m
```

- `capability` is the name of the probe. It must be a valid label value. Put the same name in the `scs.arangogutierrez.github.io/probe` label of the Jobs and pods of the probe, because the verdict reads only the events that have this label.
- `params` are the parameters of the probe. The task needs them. Knavigator writes them to `probes.json` and does not check them. Put quotes around a value that looks like a date, such as `"2026-01-01"`. Without quotes, YAML reads it as a time, and `probes.json` gets `"2026-01-01T00:00:00Z"`.
- `timeout` is optional. With it, the task first waits until each `batch/v1` Job with the probe label of `capability` is Complete or Failed, in all namespaces, for at most `timeout`. When the timeout passes, the task does not fail. It closes the window, and a job that did not finish is evidence for the verdict. If no Job has the label, for example because the scheduler puts the label only on pods or on its own job kind, the task waits the full `timeout`. A Job that its `ttlSecondsAfterFinished` deletes before the task sees it does not count. `-speedup` does not change `timeout`.

Then the task waits 2 seconds, so that the results watch sees the last change of the probe. Then it records the time as the end of the evidence window. `-speedup` does not change the wait. Two `EndProbe` tasks with the same `capability` in one run give an error, because both probes would read the same events. The second task gives the error before it waits. One run is all the workflows of the command, which share their registered types and objects, so a `RegisterObj` or `SubmitObj` task ID must be unique across the files of a command. In server mode, each request is one run. Requests that run at the same time share the probes, so the second `EndProbe` of a capability can give this error. Send probe requests one at a time.

Put `EndProbe` after the last wait of the probe and before each task that deletes the objects of the probe. Do not use a `CheckPod` task to wait for the probe. A `CheckPod` task that times out stops the workflow, and the probe then has no entry in `probes.json`. Use the `timeout` of `EndProbe` when the jobs of the probe finish, for example when they wait in a queue for an unknown time. Use `Sleep` before `EndProbe` for a fixed observation time.

A probe Job line takes its job from the name of the Job. For probe jobs in a `SubmitTrace`, give each probe job its own class and name the probe objects after the class with `nameFormat`. Then the Job name and the `job` label of its pods are the same. One `nameFormat` names the objects of all classes of the template. If other classes have more than one job, use a Go template condition on `.class` that gives each probe object its class and each other object a number, such as `job{{._ENUM_}}`.

The mixed benchmark's templates set the `probe` and `job` labels for the classes that its `probes` parameter lists, as in [`run-mix-probes.yaml`](../resources/benchmarks/mixed/workflows/run-mix-probes.yaml); the other templates in this repository do not set the Suite labels. For a probe, use a template that sets the `probe` and `job` labels, and `tenant` when the probe compares tenants, on the Job and on its pod template. See [Event Log](metrics.md#event-log).

## CheckPod

`CheckPod` verifies the pods of a previous `SubmitObj` task, named by `refTaskId`. `status` is the expected pod phase and `nodeLabels` the labels every running pod's node must carry. Without `timeout` the task checks the pods once; with it, the task waits until every pod matches, and fails at the timeout.

`count` expects exactly that many pods in `status` and ignores the rest; it needs `status` and checks once, so it takes no `timeout`. See [Conformance](conformance.md).

`nodeLabelDomains` limits the pods to at most `max` distinct values of the node label `key`, so `max: 1` means all pods run in one domain, such as one rack. It works alone or with `status` and `nodeLabels`; with `nodeLabels` it also needs `status`, such as `Running`, since `nodeLabels` checks only running pods and a pod counts for `nodeLabelDomains` as soon as it is bound. `key` must be set and `max` must be at least 1. When the pods' nodes take more values, the task fails with the count and the values, quoted, in sorted order:

```text
CheckPod/check: pods on 3 distinct values of cloud.provider.com/topology-rack, at most 1 allowed: ["rack1" "rack2" "rack5"]
```

- A pod counts once it has a node, whatever its phase, unless `status` also asks for one. Without `timeout`, a pod with no node fails the task (`pod 'job-1' has no node, so nodeLabelDomains cannot place it`); with `timeout`, the task waits for the pod to get a node, and the spread is judged over all the pods once every one is accounted for. The watch judges each pod as it was when first counted: a pod deleted after it was counted stays counted, and its replacement counts as one more pod, so the watch can finish before every live pod is placed. Check a set of pods that no eviction touches during the watch.
- A node without the label fails the task (`node 'n5' of pod 'job-1' has no label 'cloud.provider.com/topology-rack'`). It is neither counted as one more value nor skipped. A label with an empty value is a value, shown as `""`.

```yaml
- id: check
  type: CheckPod
  params:
    refTaskId: job
    status: Running
    nodeLabelDomains:
      key: cloud.provider.com/topology-rack
      max: 1
    timeout: 2m
```
