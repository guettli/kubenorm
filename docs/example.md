---
title: "Example: two clusters"
nav_order: 3
---

# Example: two clusters

[examples/clusters](https://github.com/guettli/kubenorm/tree/main/examples/clusters)
is a complete [Rendered Manifests Pattern](rmp.md) setup that you can run
and deploy: two clusters, two namespaces in each, and two Deployments in
each namespace, a frontend and a backend of the public
[podinfo](https://github.com/stefanprodan/podinfo) chart. The frontend
calls the backend. [mise](https://mise.jdx.dev) pins kubenorm and helm and
runs the renders in parallel; Argo CD deploys the result. The CI of
kubenorm renders the example and fails if the committed output differs.

```text
examples/clusters/
  mise.toml                     tools and one task per release
  mise-scripts/                 the scripts of the tasks
  argocd/                       one Argo CD Application per cluster
  edge-cluster/
    shop-prd/
      frontend-values.yaml      helm values of the release frontend
      backend-values.yaml       helm values of the release backend
      static-input/             plain manifests of the namespace
    shop-tst/                   the same
    zz_rendered/                the output, committed; Argo CD reads it
  core-cluster/
    billing-prd/
    billing-tst/
    zz_rendered/
```

## Try it

Needs [mise](https://mise.jdx.dev). It installs the kubenorm and helm
versions of `mise.toml`:

```terminal
git clone https://github.com/guettli/kubenorm
cd kubenorm/examples/clusters
mise trust
mise run render
git status .    # nothing changed: zz_rendered/ is up to date
```

Deploy one cluster without Argo CD, for example to a
[kind](https://kind.sigs.k8s.io) cluster, and call the frontend, which
calls the backend:

```terminal
kind create cluster
kubectl apply -R -f edge-cluster/zz_rendered
kubectl -n shop-prd rollout status deployment frontend-podinfo backend-podinfo
kubectl -n shop-prd port-forward service/frontend-podinfo 9898:9898 &
curl -s -X POST localhost:9898/api/echo -d hello
```

```json
{
  "hostname": "frontend-podinfo-5d8c7b9f6-x2kqp",
  "body": "hello",
  "backends": [
    {
      "url": "http://backend-podinfo:9898/echo",
      "status": 202,
      "duration": "0.001598996s",
      "hostname": "backend-podinfo-67865dd794-bggt8"
    }
  ]
}
```

`kubectl apply -R` applies the files in the order of their paths, so the
Namespaces in `_cluster/` come first.

## One task per release

Every Helm release has its own task. The tasks of a cluster write to a
staging directory, in parallel, and a last task normalizes all of them in
one call:

```toml
[tools]
"github:guettli/kubenorm" = "1.88.0"
helm = "3.20.2"

[tasks.render]
description = "Render all clusters into <cluster>/zz_rendered/"
depends = ["render:*"]

[tasks."render:edge-cluster"]
description = "Render edge-cluster/zz_rendered/"
depends = ["render:edge-cluster:**"]
run = "mise-scripts/render-cluster-finalize.sh edge-cluster"

[tasks."render-prepare:edge-cluster"]
hide = true
run = "mise-scripts/render-cluster-prepare.sh edge-cluster"

[tasks."render:edge-cluster:shop-prd:frontend"]
depends = ["render-prepare:edge-cluster"]
run = "mise-scripts/render-podinfo.sh edge-cluster shop-prd frontend 7.0.0"

# ... the same for shop-prd:backend, shop-tst:frontend, shop-tst:backend
# and for core-cluster
```

- `mise run render` renders everything, `mise run render:edge-cluster` one
  cluster. `**` matches task names with more than one `:` below
  `render:edge-cluster:`, `*` only one level.
- `render-prepare:edge-cluster` runs once, before the releases of the
  cluster: it creates an empty `edge-cluster/.zz_rendered.tmp/`. The name
  does not start with `render:`, so `render:*` does not match it.
- The chart version is an argument of the task, so every release can have
  its own.

[render-podinfo.sh](https://github.com/guettli/kubenorm/blob/main/examples/clusters/mise-scripts/render-podinfo.sh)
renders one release. The inner `kubenorm norm` sets the namespace that
`helm template` leaves out and checks the release on its own:

```bash
helm template "$release" podinfo \
	--repo https://stefanprodan.github.io/podinfo \
	--version "$version" \
	--namespace "$ns" \
	--values "$ns/$release-values.yaml" |
	kubenorm norm - --add-namespace-if-missing "$ns" >"$out.part"

mv -- "$out.part" "$out"
```

[render-cluster-finalize.sh](https://github.com/guettli/kubenorm/blob/main/examples/clusters/mise-scripts/render-cluster-finalize.sh)
adds the plain manifests of the namespaces and writes the tree of the
cluster:

```bash
# The plain manifests of a namespace get its namespace if they have none.
for dir in */static-input; do
	ns=${dir%%/*}
	kubenorm norm --add-namespace-if-missing "$ns" --static-dir "$dir" >"$STAGE/$ns-static-input.yaml"
done

inputs=("$STAGE"/*.yaml)

# One call for the whole cluster: it fails if two inputs define the same
# resource differently, and it checks the pod selectors against the pods of
# all inputs.
mkdir -- "$STAGE/output"
kubenorm norm \
	--clean-out-dir \
	--out-dir "$STAGE/output" \
	--comment "Created by mise run render. DO NOT EDIT!" \
	"${inputs[@]}"

# Replace the old output only after all renders and checks succeeded.
rm -rf -- zz_rendered
mv -- "$STAGE/output" zz_rendered
```

If one task fails, mise does not run the finalize task, and the committed
`zz_rendered/` stays as it is.

## Typos stop the render

The values of every release spread its pods over the nodes. The selector
repeats the label of the pods, `app.kubernetes.io/name: frontend-podinfo`,
in every values file:

```yaml
affinity:
  podAntiAffinity:
    preferredDuringSchedulingIgnoredDuringExecution:
      - weight: 100
        podAffinityTerm:
          topologyKey: kubernetes.io/hostname
          labelSelector:
            matchLabels:
              app.kubernetes.io/name: frontend-podinfo
```

The api-server accepts a selector that matches no pod, and the scheduler
silently ignores it. kubenorm does not. With a typo in the label value,
`frontend-podnfo`:

```text
Error: pod selectors that match no pod of the input:
  Deployment shop-prd/frontend-podinfo from stdin: spec.template.spec.affinity.podAntiAffinity.preferredDuringSchedulingIgnoredDuringExecution[0].podAffinityTerm.labelSelector (app.kubernetes.io/name=frontend-podnfo) matches no pod of the input in its namespace, the labels of its pod are: app.kubernetes.io/name=frontend-podinfo
A typo in the selector or in the labels of the pod? If the selector selects pods of another input or of an operator, use --allow-unmatched-pod-selectors.
```

Quotes in the middle of a YAML string are part of the value, so
`frontend-"podinfo"` is a typo too. The api-server would reject it at deploy
time; kubenorm rejects it at render time:

```text
Error: document 2 in stdin (Deployment frontend-podinfo): spec.template.spec.affinity.podAntiAffinity.preferredDuringSchedulingIgnoredDuringExecution[0].podAffinityTerm.labelSelector.matchLabels["app.kubernetes.io/name"]: invalid label value "frontend-\"podinfo\"" (the quotes are part of the value): a valid label must be an empty string or consist of alphanumeric characters, '-', '_' or '.', and must start and end with an alphanumeric character (...)
```

See [kubenorm norm](norm.md) for what else is checked.

## Argo CD

[argocd/](https://github.com/guettli/kubenorm/tree/main/examples/clusters/argocd)
has one Application per cluster. It points at the `zz_rendered/` of the
cluster, in this repository, so you can use it as it is:

```yaml
# Applied once to the cluster that runs Argo CD:
#   kubectl apply -n argocd -f argocd/edge-cluster.yaml
# destination.name is the name of the cluster in Argo CD (argocd cluster add).
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: edge-cluster
  namespace: argocd
spec:
  project: default
  destination:
    name: edge-cluster
  source:
    repoURL: https://github.com/guettli/kubenorm
    targetRevision: main
    path: examples/clusters/edge-cluster/zz_rendered
    directory:
      recurse: true
  syncPolicy:
    automated:
      prune: true
      selfHeal: true
```

- `directory.recurse: true`: the files are in subdirectories.
- `prune: true` deletes a resource whose file disappears from
  `zz_rendered/`. This is why every render starts from an empty directory.
- `destination.name` selects the cluster by its name in Argo CD (instead
  of `destination.server`). Register it under this name:
  `argocd cluster add KUBE-CONTEXT --name edge-cluster`.
- No `destination.namespace`: every resource has its namespace in its
  file.

The live Application has more: `kubectl apply` writes
`last-applied-configuration`, the api-server `uid`, `resourceVersion` and
more, Argo CD its `status` and trigger annotations like
`argocd.argoproj.io/refresh`. kubenorm removes them, so a dump of the Argo
CD cluster, made with [dumpall](https://github.com/guettli/dumpall), matches
this file. Only during a sync it also has an `operation`.

## Update the chart versions with Renovate

The chart version is the last argument of the tasks in `mise.toml`.
Renovate updates the kubenorm and helm versions of `[tools]` by itself;
for the chart versions add a regex manager to `renovate.json5`:

```json5
customManagers: [
  {
    customType: "regex",
    managerFilePatterns: ["**/mise.toml"],
    matchStrings: ["render-podinfo\\.sh \\S+ \\S+ \\S+ (?<currentValue>[0-9.]+)\""],
    datasourceTemplate: "helm",
    depNameTemplate: "podinfo",
    registryUrlTemplate: "https://stefanprodan.github.io/podinfo",
  },
],
```

## Check in CI

Render in CI and fail the pull request if the committed output is not up
to date, see [Check in CI](rmp.md#check-in-ci). With mise:

```yaml
- uses: jdx/mise-action@v5 # installs kubenorm and helm of mise.toml
- run: mise run render
- name: zz_rendered/ is up to date
  run: |
    git add --intent-to-add .
    git diff --exit-code --stat HEAD || {
      echo "Run mise run render and commit the result"; exit 1; }
```
