# node-drain

Pass: a job's 2 pods, evicted when their node is drained, run again on other nodes and not on the drained node.

The workflow configures a node to drain and 2 healthy nodes, each with 8 GPUs. It cordons the
healthy nodes, so a job of 2 pods with 4 GPUs each can run only on the node to drain. When both
pods run, it uncordons the healthy nodes and drains the node that runs the pods. Kubernetes evicts
the pods, and the job's controller creates 2 new pods. The workflow waits 10 seconds for
Kubernetes to delete the evicted pods. Then it checks that the new pods run on the healthy nodes
within 2 minutes, and that Kubernetes evicted none of the new pods. Kubernetes evicts a new pod on
the drained node at once, often before the pod runs, so the check on the healthy nodes alone can
miss it. A scheduler that puts a new pod on the drained node, or does not place the new pods, fails.

Here "drained" means that the node is cordoned and has a NoExecute taint. Kubernetes evicts pods
from a node with that taint at once. For a node that stops responding, it first waits for the
default toleration time of 300 seconds. The workflow removes cordons and taints from its nodes when
it starts, because a failed run leaves them in place.

`setup.sh` replaces KWOK's pod-complete stage with `charts/overrides/kwok/pod-complete.yaml`.
KWOK's default stage completes a Job's pods as soon as they run, so no pod would be left to drain.
The new stage completes each running pod on a KWOK node after the `ttl` that the job templates set
on it, or after 30 seconds if the pod has no `ttl`. It also completes pods that no Job owns, which
the default stage never completes. The new stage stays on the cluster, and later tests on that
cluster use it too.
