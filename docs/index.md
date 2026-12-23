---
title: Home
nav_order: 1
---

# kubenorm

`kubenorm` normalizes Kubernetes manifests on disk so that two YAML
representations of the same desired state become byte-identical. It never
connects to a cluster. To dump the live resources of a cluster into the same
layout, use [dumpall](https://github.com/guettli/dumpall), which uses kubenorm
as a library.

It is made for the [Rendered Manifests Pattern](rmp.md)
(RMP): render Helm charts, kustomize overlays and plain manifests, normalize
the result, commit it, and review the real change in every pull request.

## Install

With [mise](https://mise.jdx.dev), pinned to the latest release:

```terminal
mise use --pin github:guettli/kubenorm@latest
```

This writes the exact version to `mise.toml`, so your laptop and CI use the
same kubenorm. `mise upgrade --bump github:guettli/kubenorm` moves to a newer
release. mise skips releases younger than 24 hours (`minimum_release_age`),
so `@latest` can be one release behind for a day. For `render.sh` and CI pin
helm the same way: `mise use --pin helm@latest`.

Alternatives: download a binary from the
[releases](https://github.com/guettli/kubenorm/releases), or
`go run github.com/guettli/kubenorm@latest` (needs Go).

## Quickstart

Needs kubenorm and helm, installed as above. Render a chart into one
file per resource and commit the result:

```terminal
helm template podinfo podinfo --repo https://stefanprodan.github.io/podinfo \
  --version 7.0.0 --namespace demo |
  kubenorm norm - --add-namespace-if-missing demo --clean-out-dir -o zz_rendered

find zz_rendered -type f
# zz_rendered/demo/Service/podinfo.yaml
# zz_rendered/demo/apps_Deployment/podinfo.yaml

git add zz_rendered && git commit -m "Render podinfo"
```

Change a value and render again. The diff shows the change, nothing else
(shortened):

```terminal
helm template podinfo podinfo --repo https://stefanprodan.github.io/podinfo \
  --version 7.0.0 --namespace demo --set replicaCount=3 |
  kubenorm norm - --add-namespace-if-missing demo --clean-out-dir -o zz_rendered

git diff
```

```diff
--- a/zz_rendered/demo/apps_Deployment/podinfo.yaml
+++ b/zz_rendered/demo/apps_Deployment/podinfo.yaml
@@ -8,7 +8,7 @@ metadata:
   name: podinfo
   namespace: demo
 spec:
-  replicas: 1
+  replicas: 3
   selector:
     matchLabels:
       app.kubernetes.io/name: podinfo
```

Next: put the commands into a `render.sh` and check in CI that
`zz_rendered/` is up to date, see [Rendered Manifests Pattern](rmp.md).

## What normalization does


- removes server-managed fields (`status`, `managedFields`, `uid`,
  `resourceVersion`, `creationTimestamp`, ...)
- removes values equal to the Kubernetes defaults (`imagePullPolicy: IfNotPresent`,
  `protocol: TCP`, `revisionHistoryLimit: 10`, probe defaults, ...)
- writes quantities in the canonical form of the api-server
  (`cpu: 1000m` → `cpu: "1"`, `memory: 1024Mi` → `memory: 1Gi`, `cpu: 0.5` → `cpu: 500m`)
- removes what the api-server drops when it stores an object: empty
  fields of built-in kinds (`selector: {}`, `matchLabels: {}`, `value: ""`,
  ...; the table is generated from `k8s.io/api`), empty fields of CRD
  schemas (`properties: {}`, `description: ""`, ...) and, if the CRD is
  known, `null` in non-nullable fields of custom resources
- fails on fields that the type of a resource does not have (`replcas: 2`):
  the api-server drops them, see `--allow-unknown-fields`
- removes tool noise (`helm.sh/chart` labels, tracking labels and
  annotations of kapp, Argo CD, Flux and Fleet/Wrangler,
  `last-applied-configuration`, restart timestamps, leader election, sync bookkeeping, ...)
- drops noise resources (Pods, Events, Leases, ControllerRevisions, cert-manager
  CertificateRequests, ...)
- writes strings that are a JSON object or array on one line, never
  folded. In `metadata.annotations` (not in pod templates) the trailing
  newline of such JSON is removed (`kubectl apply` writes one to
  `last-applied-configuration`), so it is `'{"a":1}'` instead of a block
  scalar `|`. Pretty-printed JSON keeps its block.
- sorts keys and writes every resource to its own stable path

While it reads the input, `kubenorm norm` can also change it, for the
things a chart's values can't do: set a missing namespace
([`--add-namespace-if-missing`](norm.md#namespaces-of-rendered-charts),
or per input with `--input-namespace`),
replace `${VAR}` placeholders ([`--envsubst-dir`](norm.md#variables---envsubst-dir)),
apply strategic merge or JSON 6902 patches from a directory
([`--patches`](norm.md#patches---patches)) and set labels and annotations
([`--set-label`](norm.md#labels-and-annotations)).

An example, `kubenorm norm deploy.yaml`:

Before:

<!-- gendocs: file deploy.yaml -->
```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: demo
  labels:
    app: web
    helm.sh/chart: web-1.2.3
  creationTimestamp: "2026-01-01T00:00:00Z"
spec:
  replicas: 2
  revisionHistoryLimit: 10
  selector:
    matchLabels: {app: web}
  template:
    metadata:
      labels: {app: web}
    spec:
      containers:
      - name: web
        image: nginx:1.27
        imagePullPolicy: IfNotPresent
        resources:
          limits: {cpu: 1000m, memory: 1024Mi}
status:
  replicas: 2
```

After:

<!-- gendocs: run kubenorm norm deploy.yaml -->
```yaml
# https://github.com/guettli/kubenorm version: vX.Y.Z
---
apiVersion: apps/v1
kind: Deployment
metadata:
  labels:
    app: web
  name: web
  namespace: demo
spec:
  replicas: 2
  selector:
    matchLabels:
      app: web
  template:
    metadata:
      labels:
        app: web
    spec:
      containers:
      - image: nginx:1.27
        name: web
        resources:
          limits:
            cpu: "1"
            memory: 1Gi
```

With `-o DIR` every resource gets its own file:

```text
NAMESPACE/[GROUP_]KIND/NAME.yaml        e.g. demo/apps_Deployment/web.yaml
_cluster/[GROUP_]KIND/NAME.yaml         without metadata.namespace, e.g. _cluster/Namespace/demo.yaml
```

kubenorm does not ask an api-server which kinds are namespaced. A resource
without `metadata.namespace` goes to `_cluster/`, even if its kind is
namespaced. `--add-namespace-if-missing NS` sets the namespace for such
resources; known cluster-scoped kinds (ClusterRole, Namespace, CRDs, ...)
stay without, see [Namespaces of rendered charts](norm.md#namespaces-of-rendered-charts).

The rules live in an [embedded common config](https://github.com/guettli/kubenorm/blob/main/normalize/common-config.yaml)
(`kubenorm show-common-config`) and can be extended with your own config files.

## Documentation

- [Rendered Manifests Pattern](rmp.md): render, normalize, commit, review
- [Example: two clusters](example.md): a complete setup with mise, helm
  and Argo CD that you can run
- [Migrate to the Rendered Manifests Pattern](migrate.md): move a running cluster over
- [kubenorm norm](norm.md): normalize files and streams, variables,
  patches, namespaces
- [Secrets](secrets.md): redact or decode Secret values
- [kubenorm diff and explain](diff.md): compare two trees, see which rule changed what
- [Config](config.md): your own rules
- [CLI reference](reference.md): every command and flag
- [Go library](library.md)
- [Upgrading](upgrading.md): output changes between releases
- [Compared to other tools](alternatives.md)
- [Development](development.md)

## Related

- [dumpall](https://github.com/guettli/dumpall) Dump all resources of a cluster into the same layout.
- [konmon](https://github.com/guettli/konmon) Kubernetes Condition Monitor: watch all resources, keep a history in SQLite, alert via Alertmanager.
- [korphan](https://github.com/guettli/korphan) Find orphaned Kubernetes resources.
