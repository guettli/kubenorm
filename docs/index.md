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

What normalization does:

- removes server-managed fields (`status`, `managedFields`, `uid`,
  `resourceVersion`, `creationTimestamp`, ...)
- removes values equal to the Kubernetes defaults (`imagePullPolicy: IfNotPresent`,
  `protocol: TCP`, `revisionHistoryLimit: 10`, probe defaults, ...)
- writes quantities in the canonical form of the api-server
  (`cpu: 1000m` → `cpu: "1"`, `memory: 1024Mi` → `memory: 1Gi`, `cpu: 0.5` → `cpu: 500m`)
- removes tool noise (`helm.sh/chart` labels, tracking labels and
  annotations of kapp, Argo CD, Flux and Fleet/Wrangler,
  `last-applied-configuration`, restart timestamps, sync bookkeeping, ...)
- drops noise resources (Pods, Events, ControllerRevisions, cert-manager
  CertificateRequests, ...)
- sorts keys and writes every resource to its own stable path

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

## Documentation

- [Rendered Manifests Pattern](rmp.md): render, normalize, commit, review
- [kubenorm norm](norm.md): normalize files and streams
- [kubenorm diff and explain](diff.md): compare two trees, see which rule changed what
- [Config](config.md): your own rules
- [CLI reference](reference.md): every command and flag
- [Go library](library.md)
- [Development](development.md)

## Related

- [dumpall](https://github.com/guettli/dumpall) Dump all resources of a cluster into the same layout.
- [konmon](https://github.com/guettli/konmon) Kubernetes Condition Monitor: watch all resources, keep a history in SQLite, alert via Alertmanager.
- [korphan](https://github.com/guettli/korphan) Find orphaned Kubernetes resources.
