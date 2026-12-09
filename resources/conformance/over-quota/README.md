# over-quota

Pass: a job that asks for more GPUs than its quota allows does not run, and an event about it says that a quota or queue holds it.

The workflow configures 2 nodes with 8 GPUs each and a GPU quota of 4 named `gpu-limit`. It
submits a job of 1 pod that needs 6 GPUs. The pod fits on a node, so only the quota stops it.
`CheckEvent` then waits up to a minute for an event whose message has the word `quota` or `queue`.
The event can be about the job or about an object that the job creates, such as its pod or its
Volcano PodGroup. `CheckPod` then checks that the pod does not run. A scheduler that holds the job
with only a generic message, such as "not enough resources", does not tell the user why, and fails.

Each scheduler's workflow sets the quota in that scheduler's own way:

- `k8s`: a Kubernetes `ResourceQuota` in the namespace.
- `volcano`: a `Queue` with a `capability`, and the job in that queue.
- `yunikorn`: a queue with a `max` resource in the YuniKorn configuration, and the job in that
  queue.

The test reads events only. A scheduler that rejects the job when it is submitted fails the test,
because `SubmitObj` stops the workflow when the API rejects an object. None of the three schedulers
above does this for a job over its quota.

`setup.sh` replaces KWOK's pod-complete stage with `charts/overrides/kwok/pod-complete.yaml`, so a
pod that should not run stays Running for its `ttl`, and the check sees it.
