# standard-workloads

Pass: a Job and a JobSet, submitted through their own APIs, run all their pods.

The workflow configures 2 nodes with 8 GPUs each. It submits a standard Job of 2 pods and checks
that both pods run within a minute. It then submits a JobSet of 2 replicated jobs with 1 pod each
and checks that both pods run within a minute. Each pod needs 1 GPU. The `job.yaml` and
`jobset.yaml` templates hold the standard objects. Each scheduler's workflow adds only what that
scheduler needs:

- `k8s`: nothing.
- `volcano`: `schedulerName: volcano` on the pods.
- `yunikorn`: `schedulerName: yunikorn` and the `applicationId` and `queue` labels on the pods. The
  workflow also creates the `root.sandbox` queue, as the other YuniKorn tests do.

The test needs JobSet on the cluster. Install it with `scripts/schedulers/jobset.sh` before any
test adds KWOK nodes. Otherwise the JobSet controller can start on a KWOK node, where it does not
run. `setup.sh` stops the run with an error when JobSet is not installed. It also replaces KWOK's
pod-complete stage with `charts/overrides/kwok/pod-complete.yaml`. KWOK's default stage completes a
Job's pods as soon as they run, so the pods would finish before the check. The new stage keeps them
running for the `ttl` that the templates set. The new stage stays on the cluster, and later tests
on that cluster use it too.
