# Kubernetes

Watches a Kubernetes cluster and lets you do the everyday things to it from a dashboard. It talks to the cluster's
**API server** (the one address `kubectl` talks to), so it needs nothing installed in the cluster.

**What it shows**

- **Cluster**: nodes and pods ready, workloads, the version, which context it reads, what its role may not read, and
  the cluster's CPU, memory and pods over time.
- **Nodes**: ready or not, roles, version, CPU and memory in use, pods, pressure (memory, disk, PIDs), with *Cordon* and
  *Uncordon* in each row's menu.
- **Workloads**: deployments, statefulsets and daemonsets, their pods ready of wanted, with *Restart*, *Add a replica*,
  *Remove a replica* and *Scale to 0*.
- **Pods**: state as `kubectl get pods` says it (Running, CrashLoopBackOff, ImagePullBackOff, Completed…), ready
  containers, restarts, node, CPU and memory, filtered by namespace and state, with *Shell* and *Delete*; pick a pod in
  the corner menu to run a command in it.
- **Services**: services and ingresses. **Jobs**: cronjobs and jobs.
- **Events**: the cluster's events as log lines (warnings stand out), kept in UniDash's log store like any log.
- **Pod logs**: the pods' own logs, if you turn that on (*Follow pods' logs*).

CPU and memory need [metrics-server](https://github.com/kubernetes-sigs/metrics-server) in the cluster. k3s, minikube
(`minikube addons enable metrics-server`) and most clouds have it; kind doesn't. Without it everything else works,
just without those numbers.

## New to Kubernetes? Try it on one machine

Kubernetes runs containers across machines (**nodes**). You describe what should run (a **deployment**: "3 copies of
nginx"), and it keeps that true, making **pods** (one or a few containers that run together) and moving them when a
node goes away. A **namespace** is a folder for those objects. A **kubeconfig** is a small file saying where a
cluster's API server is and how to log in to it; `kubectl` and this module both read it.

The easiest way to get a cluster to try this with is **k3s**, a small Kubernetes in one program:

```bash
curl -sfL https://get.k3s.io | sh -                  # installs and starts k3s (as root)
sudo k3s kubectl get nodes                           # one node, Ready after a minute
sudo k3s kubectl create deployment web --image=nginx --replicas=2   # something to look at
```

k3s writes its kubeconfig to `/etc/rancher/k3s/k3s.yaml`, readable by root only. Give UniDash its own copy (UniDash
runs as the user `unidash`; an agent as `unidash-agent`):

```bash
sudo install -o unidash -g unidash -m 600 /etc/rancher/k3s/k3s.yaml /etc/unidash/kubeconfig
```

Then install the module and add it:

```bash
sudo unidash module install modules/kubernetes
```

*Server settings → Server sources → Add → Kubernetes*, set **Kubeconfig** to `/etc/unidash/kubeconfig`, save, and add
its widgets to a dashboard. (On an agent, the module runs by itself once installed: set the same under *Server
settings → Agents → Configure*.)

Other ways to get a cluster:

- **kind** (Kubernetes in Docker): `kind create cluster` writes `~/.kube/config` for you. Its API server listens on
  127.0.0.1 only, so run the module on the same machine (copy that file for the `unidash` user as above).
- **minikube**: `minikube start`, then `minikube addons enable metrics-server`. Its kubeconfig points at certificate
  files in `~/.minikube`; `kubectl config view --raw --flatten --minify > kubeconfig` makes one file with them inside.
- **A cloud cluster** (EKS, GKE, AKS): their kubeconfigs log in by running a command (`aws eks get-token`,
  `gke-gcloud-auth-plugin`, `kubelogin`). That works, as long as the command is installed for the user UniDash runs as
  and can log in by itself (its own credentials, not a browser). A service account token (below) is simpler.

## Which kubeconfig

**Kubeconfig** can be:

- a file's path. UniDash reads it as the user it runs as, so that user must be allowed to read it.
- empty: `$KUBECONFIG`, then `~/.kube/config` of the user UniDash runs as (`/var/lib/unidash/.kube/config` for the
  server installed by `install.sh`), then, when UniDash runs inside a pod, that pod's service account.
- `in-cluster`: the service account of the pod it runs in.
- the address of `kubectl proxy` (`http://127.0.0.1:8001`), which logs in for it.

A kubeconfig can hold several clusters as **contexts**. **Context** picks one; empty is the file's current one. The
*Cluster* widget lists them all. For two clusters, add two sources.

**Only these namespaces** limits what it reads to some namespaces, for a role that may only read those (nodes are
still read, and simply left out if the role may not).

## A role of its own (recommended)

The admin kubeconfig k3s and kind give you can do anything to the cluster. Better: a **service account** for UniDash
with only what it needs. Save this as `unidash-rbac.yaml`; leave out the `unidash-control` parts for a read-only
dashboard (no buttons will work then, which is what you want for that):

```yaml
apiVersion: v1
kind: Namespace
metadata:
  name: unidash
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: unidash
  namespace: unidash
---
# what it reads
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: unidash-read
rules:
  - apiGroups: [""]
    resources: [nodes, namespaces, pods, services, events]
    verbs: [get, list, watch]
  - apiGroups: [""]
    resources: [pods/log]            # only for Follow pods' logs
    verbs: [get]
  - apiGroups: [apps]
    resources: [deployments, statefulsets, daemonsets]
    verbs: [get, list, watch]
  - apiGroups: [networking.k8s.io]
    resources: [ingresses]
    verbs: [get, list, watch]
  - apiGroups: [batch]
    resources: [jobs, cronjobs]
    verbs: [get, list, watch]
  - apiGroups: [metrics.k8s.io]
    resources: [nodes, pods]
    verbs: [get, list]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: unidash-read
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: unidash-read}
subjects: [{kind: ServiceAccount, name: unidash, namespace: unidash}]
---
# what its buttons do: leave this out for read-only
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: unidash-control
rules:
  - apiGroups: [apps]
    resources: [deployments, statefulsets, daemonsets, deployments/scale, statefulsets/scale]
    verbs: [patch]                   # Restart, Scale
  - apiGroups: [""]
    resources: [pods]
    verbs: [delete]                  # Delete pod
  - apiGroups: [""]
    resources: [nodes]
    verbs: [patch]                   # Cordon, Uncordon
  - apiGroups: [""]
    resources: [pods/exec]
    verbs: [get, create]             # Run a command, Shell: a shell in any pod it may reach
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: unidash-control
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: unidash-control}
subjects: [{kind: ServiceAccount, name: unidash, namespace: unidash}]
```

To limit it to some namespaces, use `Role` and `RoleBinding` (with a `namespace:` each) in those namespaces instead of
the cluster-wide ones, keep nodes and namespaces in a small ClusterRole if you want them, and set **Only these
namespaces**.

Then make a kubeconfig that logs in as it, with `kubectl` and your admin kubeconfig:

```bash
kubectl apply -f unidash-rbac.yaml
TOKEN=$(kubectl create token unidash -n unidash --duration=8760h)   # a year; make a new one before then
SERVER=$(kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}')
kubectl config view --raw --minify -o jsonpath='{.clusters[0].cluster.certificate-authority-data}' | base64 -d > ca.crt
kubectl --kubeconfig unidash.kubeconfig config set-cluster cluster --server="$SERVER" --certificate-authority=ca.crt --embed-certs
kubectl --kubeconfig unidash.kubeconfig config set-credentials unidash --token="$TOKEN"
kubectl --kubeconfig unidash.kubeconfig config set-context unidash --cluster=cluster --user=unidash
kubectl --kubeconfig unidash.kubeconfig config use-context unidash
sudo install -o unidash -g unidash -m 600 unidash.kubeconfig /etc/unidash/kubeconfig
rm ca.crt unidash.kubeconfig
```

If `SERVER` says `127.0.0.1` and UniDash runs on another machine, put the cluster machine's address there instead
(k3s's certificate holds its own addresses; for another name, start k3s with `--tls-san NAME`). Something the role may
not read shows on the *Cluster* widget as *Its role may not read*, and in the source's log.

When UniDash runs **inside the cluster** (an agent as a pod), give that pod `serviceAccountName: unidash` and leave
**Kubeconfig** empty: it uses the pod's own token.

## What each button can break

Every action is its own permission (*Server settings → Users*), so people can be allowed to look without pressing.
Each one goes in UniDash's audit log.

| Action | What it does | What can go wrong |
|---|---|---|
| **Restart** (`restart`) | what `kubectl rollout restart` does: new pods replace the old, as the workload's update strategy says | With one replica, or a strategy that stops old pods first (`Recreate`, statefulsets), what it serves is down for a moment. A broken image or config is pulled in again: pods that ran fine can fail to come back |
| **Scale** (`scale`) | sets a deployment's or statefulset's replicas: a number, `+1` or `-1` | *Scale to 0* stops it entirely. If something else manages replicas (a HorizontalPodAutoscaler, Argo CD, Flux, Helm), it may undo this, or fight it. Scaling a statefulset down removes its highest-numbered pods; their volumes stay |
| **Delete pod** (`delete-pod`) | deletes a pod | A pod a workload owns is made again (a quick restart). One nothing owns (made by hand) is gone for good. Its `emptyDir` data goes with it |
| **Cordon** (`cordon`) | no new pods go to the node; the ones on it stay | Only that. If every node is cordoned, new pods wait in Pending. Doesn't move pods away (that's `kubectl drain`, which this module doesn't do) |
| **Uncordon** (`uncordon`) | new pods may go to the node again | Pods may land on a node you were fixing |
| **Run a command** (`exec`) | runs `sh -c COMMAND` in a pod's first container (or `container`), up to 45 s, and shows what it printed | Anything the container's user can do there. Containers without `sh` (distroless images) can't run it |
| **Shell** (`shell`) | a terminal in the pod, in the browser | The same, interactively. Treat it like an SSH login to that container |

From the API or a schedule, every action takes `id`: `kind/namespace/name` for workloads (`deployment/shop/web`),
`namespace/name` for pods, the node's name for nodes; `scale` takes `replicas`, `exec` takes `cmd`, and `exec` and
`shell` take an optional `container`.

## Settings

| Setting | |
|---|---|
| Kubeconfig | see *Which kubeconfig* |
| Context | the kubeconfig's context; empty: its current one |
| Only these namespaces | comma-separated; empty: all |
| Follow pods' logs | empty: no; `*` for all pods, or namespaces like `default,shop`. Up to 200 containers at once; for more, ship logs with Alloy or Fluent Bit to UniDash's Loki or OTLP address instead |
| Past logs to take the first time | like `1h`, for containers running when it starts; empty: from now. Pods that start later are read from their start, and a container's place is kept across restarts of UniDash |
| Seconds between readings | default 15 |

Events are labeled `stream=events`, `namespace`, `kind`; pod log lines `stream=pods`, `namespace`, `workload`,
`container`, with the pod's name as the field `pod`. In *Explore logs*: `{feed="server/k8s", stream="events"} |= "BackOff"`.

## What it doesn't do

- Old `auth-provider` logins in kubeconfigs (gcp, azure, oidc of before exec plugins): use an exec plugin or a token.
- A kubeconfig's `proxy-url`, and `$KUBECONFIG` with several files (it takes the first that exists).
- YAML in kubeconfigs beyond what kubectl and the installers write (no anchors or `|` blocks); JSON kubeconfigs work.
- Draining nodes, editing YAML, Helm, rollouts' history, custom resources.
- Big clusters: it reads whole lists every reading, fine for thousands of pods; the pods' records and history grow
  with them.

## How it works

The module is a wrapper around `unidash kubernetes`, built into UniDash, using only Go's standard library (no
client-go). `run` starts `unidash kubernetes watch`, which every reading lists the cluster's objects into the
module's records, prints the totals and the nodes' and pods' CPU and memory for its history tables, writes events it
hasn't yet (it keeps the last one's time in its state folder), and follows the chosen pods' logs
(`GET …/pods/NAME/log?follow=true`). An action runs `unidash kubernetes ACTION`. Exec and the shell use the API
server's websocket exec (`v5.channel.k8s.io`, or `v4` on servers before 1.30), as kubectl does since 1.31.
