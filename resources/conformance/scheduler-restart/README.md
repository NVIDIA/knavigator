# scheduler-restart

Pass: running jobs keep their pods through a crash of the scheduler, and a job submitted during the crash runs all its pods.

The workflow configures 2 nodes with 8 GPUs each and runs job A, 2 pods with 4 GPUs each. When
both pods run, it kills the scheduler's pods. It deletes them with a grace period of 1 second, and
Kubernetes gives each pod at least 2 seconds to stop. The workflow waits until the pods are gone, so
the old scheduler can place no more pods. Then it submits job B, also 2 pods with 4 GPUs each,
while the scheduler's Deployment starts a new pod. The test checks that job B's pods run within 2
minutes, that job A's pods still run, and that job A lost no pod. A job's controller replaces a lost
pod under a new name, so a check on running pods alone can miss it.

A scheduler that does not come back, or that places job B only after more than 2 minutes, fails. So
does one that loses job A's pods when it starts again. With `-results`, Knavigator also fails the run
when the scheduler comes back and puts job B's pods on GPUs that job A holds, since the node is then
overbooked.

The time from the crash until job B runs measures how fast the scheduler recovers. Run the workflow
with `-results` and read job B's wait in `job_wait_sec`. If the killed scheduler held a leader lease
and did not release it, the new scheduler waits until the lease expires. The lease lasts 15 seconds
by default in kube-scheduler, Kueue, Volcano and KAI.

The test kills only the scheduler, the component that places pods. The default scheduler on kind is
a static pod, which the Kubernetes API cannot kill, so it has no workflow.

`setup.sh` replaces KWOK's pod-complete stage as `node-drain` does, so job A's pods keep running
until the crash. See [node-drain](../node-drain/README.md).
