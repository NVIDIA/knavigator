# Changelog

Notable changes to Knavigator, organized by release and linked to the merged pull requests that introduced them. Related PRs are grouped into a single entry.

Release membership follows Git tag ancestry. Release dates are GitHub publication dates; Helm chart versions are tracked independently from application releases.

## [Unreleased](https://github.com/NVIDIA/knavigator/compare/v0.1.0...main)

### Added

- KAI Scheduler support, plus RayJob and MPIJob workflows for KAI and Kueue. ([#120](https://github.com/NVIDIA/knavigator/pull/120), [#122](https://github.com/NVIDIA/knavigator/pull/122))
- Scripts for running scaling benchmarks. ([#123](https://github.com/NVIDIA/knavigator/pull/123))
- `-results <dir>` to record pod timelines in `timeline.csv` and scheduling metrics in `results.json`, including makespan, GPU-hours, utilization, and pod/job wait times. Job wait includes time queued before pods are created. ([#133](https://github.com/NVIDIA/knavigator/pull/133))
- `-speedup` to compress workflow sleeps and submitted job runtimes, with result durations reported in simulated time. Scheduler processing still runs in real time, so compressed runs have latency-measurement limits. ([#134](https://github.com/NVIDIA/knavigator/pull/134))
- `SubmitTrace` for reproducible workloads generated from seeded job classes, with mixed GPU requirements, gang sizes, priorities, accounts, and runtimes. Classes also support delayed starts, regular arrivals, and simultaneous bursts. ([#138](https://github.com/NVIDIA/knavigator/pull/138), [#171](https://github.com/NVIDIA/knavigator/pull/171))
- Virtual cluster configuration for racks, GPU counts and products, taints, resource overrides, and DRA ResourceSlices. Helm now honors `-kubectx` and `-kubeconfig`; `KNAVIGATOR_VIRTUAL_NODES_CHART` selects a local chart. The virtual-nodes chart version is now `0.3.0`. ([#137](https://github.com/NVIDIA/knavigator/pull/137))
- Live run metrics through `-results.pushgateway`, a run-results Grafana dashboard, job counts and waits by gang size, and GPU occupancy dashboard totals for idle and wasted GPU-hours. ([#149](https://github.com/NVIDIA/knavigator/pull/149))
- Eviction and preemption reporting, GPU time lost to evictions and gang binding, and an `events.csv` file of warning, eviction, and preemption events. `-results.stall` can stop a run when placement and completion make no progress. Evicted pods no longer count as completed work. ([#148](https://github.com/NVIDIA/knavigator/pull/148))
- Job-size fairness metrics: wait and bounded slowdown by GPU footprint, size/wait correlation, large-job starvation ratio, and unadmitted or unfinished jobs. `-results.bsld-floor` configures the slowdown runtime floor. ([#140](https://github.com/NVIDIA/knavigator/pull/140))
- Wait statistics and SLO attainment by job class, with class labels in Pushgateway metrics. Jobs that never start count as SLO misses. ([#169](https://github.com/NVIDIA/knavigator/pull/169))
- `-aggregate '<glob>'` to summarize repeated runs with mean, sample standard deviation, range, coefficient of variation, bootstrap confidence intervals, and a stability indicator. ([#170](https://github.com/NVIDIA/knavigator/pull/170))
- `pkg/eventlog` with a validated JSON Lines event format, schema version 1, and strict reading of sequences, timestamps, fields, and transitions. This adds the package. ([#157](https://github.com/NVIDIA/knavigator/pull/157))
- `run-comparison.json` Grafana dashboard that compares runs side by side in one table. ([#191](https://github.com/NVIDIA/knavigator/pull/191))
- `-results` also writes `events.jsonl` in the `pkg/eventlog` format: the transitions of each Pod and Job that is created during the run and has a Scheduling Capabilities Suite `probe`, `job` or `tenant` label. ([#257](https://github.com/NVIDIA/knavigator/pull/257))
- `EndProbe` task that closes the evidence window of a Scheduling Capabilities Suite probe, optionally after the probe's Jobs finish. `-results` writes the ended probes to `probes.json`, in the Suite's format. ([#288](https://github.com/NVIDIA/knavigator/pull/288))
- `CheckEvent` task that checks that an event about the objects of a `SubmitObj` task, or about the objects that they create, has a matching message. ([#343](https://github.com/NVIDIA/knavigator/pull/343))
- `-var name=value` sets `${name}` and `${name:-default}` references in a workflow, so one file serves every fleet size or gang mix. `klient` takes the same flag. ([#181](https://github.com/NVIDIA/knavigator/pull/181))
- `SubmitTrace` replays jobs from a CSV file with the `file` param, and a class can use account sets, arrival windows and `jobs: -1` to run until stopped. `fairShareWeights` sets what each account is owed, and `-results.report-interval` writes `partial-<n>.json` during a run. ([#172](https://github.com/NVIDIA/knavigator/pull/172), [#195](https://github.com/NVIDIA/knavigator/pull/195), [#298](https://github.com/NVIDIA/knavigator/pull/298))
- `-results` writes `manifest.json`, in the Scheduling Capabilities Suite format, with `-results.profile`, `-results.image-namespaces` and `-results.topology-labels`. `results.json` also gains `trace_digest`, a fingerprint of the replayed `SubmitTrace`. ([#239](https://github.com/NVIDIA/knavigator/pull/239), [#197](https://github.com/NVIDIA/knavigator/pull/197))
- GPU fragmentation metrics in `results.json`: `gpu_fragmentation`, `free_nodes_mean`, `gpu_fragmentation_largest_pod`, `stranded_gpu_hours`, `nodes_by_free_gpus`, and `gpu_fragmentation_rack` with `-results.rack-label`. ([#173](https://github.com/NVIDIA/knavigator/pull/173), [#179](https://github.com/NVIDIA/knavigator/pull/179), [#180](https://github.com/NVIDIA/knavigator/pull/180), [#183](https://github.com/NVIDIA/knavigator/pull/183), [#209](https://github.com/NVIDIA/knavigator/pull/209))
- `gang_assembly_sec`, the time gangs take to assemble, and `scheduling_throughput`, computed as scheduler_perf computes `SchedulingThroughput`, in `results.json` and Pushgateway metrics. ([#174](https://github.com/NVIDIA/knavigator/pull/174), [#259](https://github.com/NVIDIA/knavigator/pull/259))
- `-topology <file>` builds virtual nodes from a topograph model file, with the labels topograph sets on a real cluster of that shape, group-number labels and `topology_*` workflow variables, so one workflow runs on any shape. A variable reference can name another, as in `${topology_${level}_size}`. The `virtual-nodes` chart gains `hosts` and is now version `0.5.0`. ([#361](https://github.com/NVIDIA/knavigator/pull/361))
- `share_by_account` in `results.json`, with each account's weight, jobs, GPU-hours and share. ([#298](https://github.com/NVIDIA/knavigator/pull/298))
- `-aggregate.baseline <glob>` compares each metric against baseline runs. ([#202](https://github.com/NVIDIA/knavigator/pull/202))
- The Pushgateway gets `knavigator_run_state` (`running`, `complete` or `aborted`), the first SIGINT or SIGTERM cancels the run, and Run results shows a run state banner. ([#184](https://github.com/NVIDIA/knavigator/pull/184))
- `-results` checks the cluster: it refuses to start while unfinished GPU pods exist unless `-results.allow-leftovers` is set, fails the run after a control-plane container restart, and records the harness clock offsets in `results.json`. It also counts GPUs requested through the NVIDIA DRA DeviceClass. ([#158](https://github.com/NVIDIA/knavigator/pull/158), [#212](https://github.com/NVIDIA/knavigator/pull/212))
- `-bind` chooses the address the server listens on. ([#281](https://github.com/NVIDIA/knavigator/pull/281))
- Virtual nodes take `address` for the InternalIP, `cpus` to publish CPUs through DRA, and `dra: false` on `gpus` to skip the DRA ResourceSlice. ([#182](https://github.com/NVIDIA/knavigator/pull/182), [#213](https://github.com/NVIDIA/knavigator/pull/213), [#216](https://github.com/NVIDIA/knavigator/pull/216))
- `CheckPod` takes `count` to expect exactly that many pods in a status. ([#215](https://github.com/NVIDIA/knavigator/pull/215))
- Scheduler conformance tests with `scripts/conformance.sh`, a nightly run and a Grafana table: `job-gang` and a drained node whose job pods run elsewhere. ([#215](https://github.com/NVIDIA/knavigator/pull/215), [#255](https://github.com/NVIDIA/knavigator/pull/255))
- `create-test-cluster.sh` takes `--name`, `--workers` and `--config`. ([#166](https://github.com/NVIDIA/knavigator/pull/166))
- Benchmarks: the mixed inference and training trace, the 4096-node scale trace, a starvation benchmark modeled on scheduler_perf, a gang size sweep with a default-scheduler baseline, topology placement checks on three-level, uneven and NVL72 shapes, and `-var` sizing of the mixed fleet and Kueue quota. ([#168](https://github.com/NVIDIA/knavigator/pull/168), [#258](https://github.com/NVIDIA/knavigator/pull/258), [#261](https://github.com/NVIDIA/knavigator/pull/261), [#262](https://github.com/NVIDIA/knavigator/pull/262), [#265](https://github.com/NVIDIA/knavigator/pull/265), [#282](https://github.com/NVIDIA/knavigator/pull/282))
- [Knavigator and the Kubernetes scheduler tests](docs/kubernetes_scheduler_tests.md) compares the two tools. ([#264](https://github.com/NVIDIA/knavigator/pull/264))

### Changed

- Runs using `-results` now exit with an error after writing results if work does not drain, a pod fails, or a job never starts. Results include `pods_failed`. ([#139](https://github.com/NVIDIA/knavigator/pull/139))
- Each workload manager has a standalone installer under `scripts/schedulers/`. Cluster creation discovers these scripts for its selection menu, and nightly tests invoke them directly. ([#154](https://github.com/NVIDIA/knavigator/pull/154))
- Network topology benchmark labels now use the `network.topology.nvidia.com` prefix. ([#119](https://github.com/NVIDIA/knavigator/pull/119))
- Kueue `v0.20.2` and Volcano `v1.16.0`. The Kueue templates use `kueue.x-k8s.io/v1beta2`. ([#155](https://github.com/NVIDIA/knavigator/pull/155))
- A run that binds more GPUs to a node than it has now fails; before, it passed with wrong numbers. ([#216](https://github.com/NVIDIA/knavigator/pull/216))
- node-resource-exporter runs as non-root with a read-only root filesystem by default, its ClusterRole only lists nodes and pods, and its `pullPolicy` is `IfNotPresent`. ([#280](https://github.com/NVIDIA/knavigator/pull/280), [#268](https://github.com/NVIDIA/knavigator/pull/268), [#284](https://github.com/NVIDIA/knavigator/pull/284))
- `-speedup NaN` and `-speedup +Inf` are rejected. ([#239](https://github.com/NVIDIA/knavigator/pull/239))

### Fixed

- With `-results -cleanup`, objects remain until all workflows finish and results are written, then cleanup runs once. This prevents deleted pods from producing incorrect completion times and zero GPU-hours. ([#135](https://github.com/NVIDIA/knavigator/pull/135))
- Negative job wait times caused by timestamps with second-level precision. ([#136](https://github.com/NVIDIA/knavigator/pull/136))
- `RegisterObj` resource discovery for built-in and custom kinds at the template's exact API group and version, including scheduling Workload and PodGroup resources. ([#156](https://github.com/NVIDIA/knavigator/pull/156))
- Workload-manager menu validation rejects invalid numbers and nonnumeric input before indexing the installer list. ([#165](https://github.com/NVIDIA/knavigator/pull/165))
- Repeated MPI operator installation succeeds when aggregated ClusterRole rules are already managed by the cluster role aggregation controller. ([#167](https://github.com/NVIDIA/knavigator/pull/167))
- KWOK installation keeps kind's `kindnet` and `kube-proxy` DaemonSets off virtual nodes, preventing repeated pod creation and deletion from distorting benchmark results. ([#175](https://github.com/NVIDIA/knavigator/pull/175))
- `-kube-api-qps` and `-kube-api-burst` now apply with a kubeconfig. ([#178](https://github.com/NVIDIA/knavigator/pull/178))
- `UpdateObj` patches `status` instead of sending the spec patch to the `/status` subresource, and `SubmitObj` with `canExist` submits the objects after the first one that exists. ([#185](https://github.com/NVIDIA/knavigator/pull/185))
- A hung Pushgateway no longer keeps a finished run from writing its results, and node-resource-exporter starts with default flags. ([#186](https://github.com/NVIDIA/knavigator/pull/186))
- `CheckObj` no longer panics on a closed channel and other crash hazards in state checking. ([#187](https://github.com/NVIDIA/knavigator/pull/187))
- `SubmitObj` without `params` no longer panics when the object type has a `nameFormat`. ([#203](https://github.com/NVIDIA/knavigator/pull/203))
- A `-workflow` path that starts with a brace expands. ([#207](https://github.com/NVIDIA/knavigator/pull/207))
- `-results` reads run times on the API server's clock, so a skewed clock no longer drops pods or stalls the run. ([#208](https://github.com/NVIDIA/knavigator/pull/208))
- Virtual node names no longer end in a long number that Slurm reads as a hostlist number. ([#231](https://github.com/NVIDIA/knavigator/pull/231))
- The workflow server caps the request body at 1 MiB and times out slow headers. A `-results.push-interval` of 0 is rejected. The Pushgateway password is hidden in push failure logs. ([#270](https://github.com/NVIDIA/knavigator/pull/270), [#303](https://github.com/NVIDIA/knavigator/pull/303), [#289](https://github.com/NVIDIA/knavigator/pull/289))
- `Reset` clears registered types and submitted objects, `-cleanup` deletes the objects of a `SubmitObj` that failed halfway, and `CheckPod` handlers no longer block after the result is read. Deleting all objects reads the object map under its lock. ([#300](https://github.com/NVIDIA/knavigator/pull/300), [#305](https://github.com/NVIDIA/knavigator/pull/305), [#304](https://github.com/NVIDIA/knavigator/pull/304), [#275](https://github.com/NVIDIA/knavigator/pull/275))
- The node-resource-exporter gauges drop the series of deleted nodes. ([#307](https://github.com/NVIDIA/knavigator/pull/307))
- virtual-nodes validates the node type and quotes label keys, so values cannot add a second YAML document. ([#279](https://github.com/NVIDIA/knavigator/pull/279))
- `make image-build` replaces slashes in the default image tag, and `make lint` lints the whole tree. ([#302](https://github.com/NVIDIA/knavigator/pull/302), [#236](https://github.com/NVIDIA/knavigator/pull/236))
- Scripts wait for the KWOK controller, take KWOK stage manifests from the pinned release, install YuniKorn `1.6.3`, and the YuniKorn `job-gang` conformance workflow waits for a finished application. ([#232](https://github.com/NVIDIA/knavigator/pull/232), [#250](https://github.com/NVIDIA/knavigator/pull/250), [#233](https://github.com/NVIDIA/knavigator/pull/233), [#266](https://github.com/NVIDIA/knavigator/pull/266))

### Maintenance and dependencies

- Upgrade Go through `1.25.11`, `1.26.6`, `1.27.2`, `1.27.3`, and `1.27.4` to `1.27.5`, which fixes the `net/http` and `encoding/json` vulnerabilities GO-2026-7038, GO-2026-7049, GO-2026-7051, and GO-2026-7052. ([#129](https://github.com/NVIDIA/knavigator/pull/129), [#131](https://github.com/NVIDIA/knavigator/pull/131), [#141](https://github.com/NVIDIA/knavigator/pull/141), [#153](https://github.com/NVIDIA/knavigator/pull/153), [#204](https://github.com/NVIDIA/knavigator/pull/204), [#354](https://github.com/NVIDIA/knavigator/pull/354))
- Update `golang.org/x/net` through `0.36.0`, `0.38.0`, and `0.55.0` to `0.64.0`, which fixes GO-2026-7051 and GO-2026-7052; the Go upgrade above also updated it to `0.60.0`. ([#118](https://github.com/NVIDIA/knavigator/pull/118), [#121](https://github.com/NVIDIA/knavigator/pull/121), [#128](https://github.com/NVIDIA/knavigator/pull/128), [#354](https://github.com/NVIDIA/knavigator/pull/354))
- Refresh third-party components and Go dependencies, including Prometheus common `0.72.1`, and add issue templates. ([#117](https://github.com/NVIDIA/knavigator/pull/117), [#127](https://github.com/NVIDIA/knavigator/pull/127), [#142](https://github.com/NVIDIA/knavigator/pull/142), [#160](https://github.com/NVIDIA/knavigator/pull/160))
- Update chart-releaser to `1.7.0`, Docker build-push to `7.4.0`, Docker metadata to `6.2.0`, Codecov to `v7`, and Docker login through `4.6.0` to `4.7.0`. ([#143](https://github.com/NVIDIA/knavigator/pull/143), [#144](https://github.com/NVIDIA/knavigator/pull/144), [#145](https://github.com/NVIDIA/knavigator/pull/145), [#146](https://github.com/NVIDIA/knavigator/pull/146), [#147](https://github.com/NVIDIA/knavigator/pull/147), [#163](https://github.com/NVIDIA/knavigator/pull/163))
- Update setup-helm to `v5`, setup-go to `v7`, and checkout to `v7`. ([#161](https://github.com/NVIDIA/knavigator/pull/161), [#162](https://github.com/NVIDIA/knavigator/pull/162), [#164](https://github.com/NVIDIA/knavigator/pull/164))
- Configure GitHub runners and add a security reporting policy. ([#132](https://github.com/NVIDIA/knavigator/pull/132), [#130](https://github.com/NVIDIA/knavigator/pull/130))
- CI checks: DCO sign-off and pre-commit gates, golangci-lint with gosec, errorlint, revive and misspell, SPDX license header verification, chart lint and unit tests, the race detector, pinned actions with limited permissions, dependency review, a Dependabot cooldown, and stale issue handling. ([#201](https://github.com/NVIDIA/knavigator/pull/201), [#256](https://github.com/NVIDIA/knavigator/pull/256), [#237](https://github.com/NVIDIA/knavigator/pull/237), [#177](https://github.com/NVIDIA/knavigator/pull/177), [#306](https://github.com/NVIDIA/knavigator/pull/306), [#221](https://github.com/NVIDIA/knavigator/pull/221), [#222](https://github.com/NVIDIA/knavigator/pull/222), [#225](https://github.com/NVIDIA/knavigator/pull/225), [#224](https://github.com/NVIDIA/knavigator/pull/224), [#226](https://github.com/NVIDIA/knavigator/pull/226))
- `go.mod` uses `go.yaml.in/yaml/v3` instead of the archived `gopkg.in/yaml.v3`. ([#276](https://github.com/NVIDIA/knavigator/pull/276))

## [v0.1.0](https://github.com/NVIDIA/knavigator/releases/tag/v0.1.0) — 2025-01-02

Initial published release, containing changes through December 30, 2024 (tagged commit `3d1e1cc`).

### Added

- Custom-resource deletion and reusable object registration with `RegisterObj`. Pod counts support arithmetic expressions, and template files can contain multiple objects. ([#4](https://github.com/NVIDIA/knavigator/pull/4), [#33](https://github.com/NVIDIA/knavigator/pull/33), [#53](https://github.com/NVIDIA/knavigator/pull/53), [#99](https://github.com/NVIDIA/knavigator/pull/99))
- Virtual-node Helm chart and task-based node configuration, with extensible node types, multiple entries of the same type, and node selectors for `UpdateNodes`. ([#6](https://github.com/NVIDIA/knavigator/pull/6), [#46](https://github.com/NVIDIA/knavigator/pull/46), [#47](https://github.com/NVIDIA/knavigator/pull/47), [#97](https://github.com/NVIDIA/knavigator/pull/97), [#103](https://github.com/NVIDIA/knavigator/pull/103))
- `Configure` workflows for creating and deleting namespaces, managing ConfigMaps and PriorityClasses, and restarting deployments. ([#50](https://github.com/NVIDIA/knavigator/pull/50), [#56](https://github.com/NVIDIA/knavigator/pull/56), [#64](https://github.com/NVIDIA/knavigator/pull/64), [#83](https://github.com/NVIDIA/knavigator/pull/83), [#93](https://github.com/NVIDIA/knavigator/pull/93))
- `-cleanup` and cleanup timeout options to remove submitted resources after a test. ([#37](https://github.com/NVIDIA/knavigator/pull/37))
- Kubernetes client QPS and burst configuration flags, plus usage output when no arguments are supplied. ([#32](https://github.com/NVIDIA/knavigator/pull/32), [#14](https://github.com/NVIDIA/knavigator/pull/14))
- HTTP server mode for workflow execution and the `klient` command-line client. ([#58](https://github.com/NVIDIA/knavigator/pull/58))
- Job time-to-live support, a `CheckConfigmap` task, and an option to skip submission of existing objects. ([#73](https://github.com/NVIDIA/knavigator/pull/73), [#76](https://github.com/NVIDIA/knavigator/pull/76), [#84](https://github.com/NVIDIA/knavigator/pull/84))
- Kueue examples and preemption tests, YuniKorn templates and workflows, and Run:ai templates and workflows. ([#25](https://github.com/NVIDIA/knavigator/pull/25), [#54](https://github.com/NVIDIA/knavigator/pull/54), [#65](https://github.com/NVIDIA/knavigator/pull/65), [#87](https://github.com/NVIDIA/knavigator/pull/87))
- Gang-scheduling benchmark configurations, including the coscheduling plugin with JobSet and Kueue. ([#74](https://github.com/NVIDIA/knavigator/pull/74), [#98](https://github.com/NVIDIA/knavigator/pull/98))
- Scaling benchmarks and benchmark runner scripts. ([#95](https://github.com/NVIDIA/knavigator/pull/95), [#106](https://github.com/NVIDIA/knavigator/pull/106))
- Network topology tests for Run:ai and JobSet, including required pod affinity with `requiredDuringSchedulingIgnoredDuringExecution`. ([#104](https://github.com/NVIDIA/knavigator/pull/104), [#110](https://github.com/NVIDIA/knavigator/pull/110), [#112](https://github.com/NVIDIA/knavigator/pull/112))
- Node Resource Exporter with a Helm chart, and a Grafana dashboard for GPU occupancy. ([#114](https://github.com/NVIDIA/knavigator/pull/114), [#116](https://github.com/NVIDIA/knavigator/pull/116))
- Kubernetes job failure-injection example. ([#9](https://github.com/NVIDIA/knavigator/pull/9))

### Changed

- Rename task configuration to workflow terminology, including the command-line interface and resource directory. ([#59](https://github.com/NVIDIA/knavigator/pull/59))
- Support brace-expanded file paths. ([#94](https://github.com/NVIDIA/knavigator/pull/94))
- Simplify logging and add diagnostic logging to `CheckConfigmap`. ([#75](https://github.com/NVIDIA/knavigator/pull/75), [#79](https://github.com/NVIDIA/knavigator/pull/79))
- Keep installed controller deployments off KWOK virtual nodes using anti-affinity. ([#96](https://github.com/NVIDIA/knavigator/pull/96))
- Refresh gang-scheduling templates, benchmark configurations, JobSet configurations, and benchmark tests. ([#89](https://github.com/NVIDIA/knavigator/pull/89), [#91](https://github.com/NVIDIA/knavigator/pull/91), [#92](https://github.com/NVIDIA/knavigator/pull/92), [#100](https://github.com/NVIDIA/knavigator/pull/100), [#101](https://github.com/NVIDIA/knavigator/pull/101), [#105](https://github.com/NVIDIA/knavigator/pull/105), [#111](https://github.com/NVIDIA/knavigator/pull/111), [#113](https://github.com/NVIDIA/knavigator/pull/113))
- Refresh installation scripts. ([#85](https://github.com/NVIDIA/knavigator/pull/85), [#86](https://github.com/NVIDIA/knavigator/pull/86))

### Fixed

- Object deletion errors, cleanup of already-deleted objects, lookup of missing objects, and deletion of missing ConfigMaps. ([#41](https://github.com/NVIDIA/knavigator/pull/41), [#45](https://github.com/NVIDIA/knavigator/pull/45), [#66](https://github.com/NVIDIA/knavigator/pull/66), [#80](https://github.com/NVIDIA/knavigator/pull/80))
- Allow conditional object templates and omit `nameFormat` for single-instance objects. ([#55](https://github.com/NVIDIA/knavigator/pull/55))
- Pod completion timing honors job TTL through the KWOK jitter-delay annotation. ([#78](https://github.com/NVIDIA/knavigator/pull/78))
- Failure-injection job pod naming matches `CheckPod` expectations, and Kueue preemption tests include pod checks. ([#88](https://github.com/NVIDIA/knavigator/pull/88), [#57](https://github.com/NVIDIA/knavigator/pull/57))
- Default virtual-node installation values and deployment instructions. ([#11](https://github.com/NVIDIA/knavigator/pull/11))
- Unit tests, lint findings, YAML formatting, spelling, and a YuniKorn preemption workflow typo. ([#7](https://github.com/NVIDIA/knavigator/pull/7), [#22](https://github.com/NVIDIA/knavigator/pull/22), [#23](https://github.com/NVIDIA/knavigator/pull/23), [#27](https://github.com/NVIDIA/knavigator/pull/27), [#28](https://github.com/NVIDIA/knavigator/pull/28), [#29](https://github.com/NVIDIA/knavigator/pull/29), [#70](https://github.com/NVIDIA/knavigator/pull/70))

### Documentation and examples

- Initial public README and documentation, project logo and badges, in-cluster usage instructions, and copyable getting-started commands. ([#1](https://github.com/NVIDIA/knavigator/pull/1), [#5](https://github.com/NVIDIA/knavigator/pull/5), [#16](https://github.com/NVIDIA/knavigator/pull/16), [#17](https://github.com/NVIDIA/knavigator/pull/17), [#18](https://github.com/NVIDIA/knavigator/pull/18), [#51](https://github.com/NVIDIA/knavigator/pull/51), [#67](https://github.com/NVIDIA/knavigator/pull/67))
- Update examples for `RegisterObj`, simplify job examples, and refresh Kueue instructions and workflows. ([#38](https://github.com/NVIDIA/knavigator/pull/38), [#42](https://github.com/NVIDIA/knavigator/pull/42), [#62](https://github.com/NVIDIA/knavigator/pull/62))
- Use Helm template comments and document the default Prometheus namespace. ([#8](https://github.com/NVIDIA/knavigator/pull/8), [#10](https://github.com/NVIDIA/knavigator/pull/10))
- Add and update demo tooling and recordings; remove the obsolete demo before the release. ([#13](https://github.com/NVIDIA/knavigator/pull/13), [#44](https://github.com/NVIDIA/knavigator/pull/44), [#115](https://github.com/NVIDIA/knavigator/pull/115))
- Remove NVIDIA-internal NGC templates and tests. ([#2](https://github.com/NVIDIA/knavigator/pull/2))

### Maintenance and dependencies

- Add Go lint and unit-test CI, coverage reporting, Kubernetes job integration tests, nightly scheduler tests, and JobSet/YuniKorn CI coverage. ([#15](https://github.com/NVIDIA/knavigator/pull/15), [#35](https://github.com/NVIDIA/knavigator/pull/35), [#39](https://github.com/NVIDIA/knavigator/pull/39), [#52](https://github.com/NVIDIA/knavigator/pull/52), [#68](https://github.com/NVIDIA/knavigator/pull/68), [#69](https://github.com/NVIDIA/knavigator/pull/69))
- Add manual Docker image publishing and a Helm chart release workflow. ([#20](https://github.com/NVIDIA/knavigator/pull/20), [#102](https://github.com/NVIDIA/knavigator/pull/102))
- Configure golangci-lint and replace its deprecated `megacheck` setting. ([#24](https://github.com/NVIDIA/knavigator/pull/24), [#43](https://github.com/NVIDIA/knavigator/pull/43))
- Add verification scripts, then revert their addition before the release. ([#21](https://github.com/NVIDIA/knavigator/pull/21), [#30](https://github.com/NVIDIA/knavigator/pull/30))
- Add resource license headers and CODEOWNERS. ([#63](https://github.com/NVIDIA/knavigator/pull/63), [#108](https://github.com/NVIDIA/knavigator/pull/108))
- Update `golang.org/x/net` to `0.23.0`, JobSet documentation to `0.5.2`, KWOK, Kueue to `0.8.0`, YuniKorn to `1.5.2`, and other workload-manager and third-party dependencies. ([#3](https://github.com/NVIDIA/knavigator/pull/3), [#61](https://github.com/NVIDIA/knavigator/pull/61), [#77](https://github.com/NVIDIA/knavigator/pull/77), [#81](https://github.com/NVIDIA/knavigator/pull/81), [#90](https://github.com/NVIDIA/knavigator/pull/90), [#107](https://github.com/NVIDIA/knavigator/pull/107), [#109](https://github.com/NVIDIA/knavigator/pull/109))
