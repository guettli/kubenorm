---
title: Compared to other tools
nav_order: 10
---

# Compared to other tools

kubenorm works on files and never talks to a cluster. Its output is a tree
of normalized files that you commit, so the review happens in git, with the
tools you already use. The tools below answer related questions and often
work well together with kubenorm.

| Tool | Input | Needs a cluster | Removes defaults and tool noise | Output |
| --- | --- | --- | --- | --- |
| kubenorm | files, stdin | no | yes, configurable | normalized files, diff |
| `kubectl diff` | files | yes | the api-server applies the defaults | diff against the live objects |
| helm-diff | Helm release | yes | no | diff of a `helm upgrade` |
| `argocd app diff`, `flux diff kustomization` | the app or Kustomization of the GitOps tool | yes | partly | diff against the live objects |
| kubectl-neat | `kubectl get` output | no | yes, fixed rules | cleaned YAML on stdout |
| dyff | two YAML files | no | no | semantic diff |

## `kubectl diff`

`kubectl diff` sends your manifests to the api-server with a server-side
dry run and compares the result with the live objects. It is exact, but it
needs access to the cluster and only shows the difference at the moment it
runs. kubenorm compares desired states with each other, for example the
`zz_rendered/` of `main` and of a pull request, without a cluster. To
compare with the cluster, dump it with [dumpall](https://github.com/guettli/dumpall)
and run `kubenorm diff`, see [Migrate](migrate.md).

## helm-diff

The helm-diff plugin shows what `helm upgrade` would change in a release.
It needs the cluster, works for Helm only, and the diff disappears after
the upgrade. With the [Rendered Manifests Pattern](rmp.md) the rendered
result is committed: every chart update and values change is reviewed in
the pull request, whatever renders it (Helm, kustomize, plain manifests),
and stays in the git history.

## `argocd app diff` and `flux diff kustomization`

The GitOps tools compare their desired state with the live objects. They
render charts at deploy time, so a pull request that changes a chart
version shows only the version. With rendered manifests the same pull
request shows the resulting change of every resource, and the GitOps tool
applies plain files.

## kubectl-neat

kubectl-neat removes clutter from the output of `kubectl get`: status,
managed fields and some defaults. kubenorm does that too, and also writes
quantities in canonical form, sorts keys, removes the labels and
annotations of Helm, Argo CD, Flux, Fleet and kapp, reads the defaults of
CRD schemas, writes one file per resource and has `diff`, `explain` and
`--check`. Its rules are configurable, see [Config](config.md).

## dyff

dyff shows the semantic difference of two YAML files and pairs Kubernetes
resources by their identity. It does not remove defaults or tool noise, so
a diff of a cluster dump against rendered manifests is long. kubenorm
normalizes both sides first; `kubenorm diff` prints a unified diff, and you
can still run dyff or `git diff` on the trees that `kubenorm norm -o`
writes.

## kustomize

kustomize builds manifests, kubenorm normalizes them:
`kustomize build | kubenorm norm -`. kubenorm's
[`--patches`](norm.md#patches---patches) covers strategic merge patches and
JSON 6902 patches (including `test`) of rendered charts, with `${NAME}`
variables and an error for a patch that matches nothing. kustomize has more:
patches selected by labels, generators, components and replacements. Compared to the namespace transformer
of kustomize, see [Namespaces of rendered charts](norm.md#namespaces-of-rendered-charts).

A kustomization that only patches rendered manifests maps to `--patches`
files, one document per patch:

| kustomization.yaml `patches:` | kubenorm patch document |
| --- | --- |
| `target.group`/`target.version` | `apiVersion` (only the group is compared) |
| `target.kind`, `target.name` | `kind`, `metadata.name` |
| `target.namespace` | `metadata.namespace` (required for namespaced kinds; a glob, `"*"` for all) |
| `patch: \|-` with a list of operations (JSON 6902) | the same list as YAML under `$jsonPatch:` |
| `patch: \|-` with a partial resource (strategic merge) | the partial resource itself, with the target fields |
| `target.labelSelector`, `annotationSelector`, regex names | no equivalent: one patch per resource, or a namespace glob |

For example

```yaml
# kustomization.yaml
patches:
- target: {group: example.com, version: v1, kind: Widget, name: w, namespace: demo}
  patch: |-
    - op: replace
      path: /spec/replicas
      value: 2
```

becomes

```yaml
apiVersion: example.com/v1
kind: Widget
metadata:
  name: w
  namespace: demo
$jsonPatch:
- op: replace
  path: /spec/replicas
  value: 2
```

Unlike kustomize, a patch that matches nothing is an error.
