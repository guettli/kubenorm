---
title: Rendered Manifests Pattern
has_children: true
nav_order: 2
---

# Rendered Manifests Pattern

With the [Rendered Manifests Pattern](https://akuity.io/blog/the-rendered-manifests-pattern)
nothing is templated at deploy time. A script renders everything into plain
YAML, the result is committed, and your favorite GitOps tool (Flux, Argo CD,
Rancher Fleet, ...) applies exactly these files:

1. `render.sh` runs `helm template` (or `kustomize build`), which writes one
   big multi-document YAML stream to stdout.
2. kubenorm reads the stream, sets the namespace if it is missing, normalizes
   every resource and writes it to its own file below `zz_rendered/`.
3. `zz_rendered/` is committed to git, together with the change of the chart
   version or the values.
4. The GitOps tool reads `zz_rendered/`, not the chart.

```bash
#!/usr/bin/env bash
# render.sh: render all charts and manifests into zz_rendered/
set -euo pipefail

helm template cert-manager cert-manager --repo https://charts.jetstack.io \
  --version v1.21.3 --namespace cert-manager -f values/cert-manager.yaml |
  kubenorm norm - --input-namespace -=cert-manager --normalized-dir k8s/plain \
    --clean-out-dir --version-header=once -o zz_rendered
```

One call reads the output of the chart on stdin (`-`) and the plain
manifests of `k8s/plain`, and writes the whole tree. `helm template
--namespace` does not put the namespace on every resource of a chart:
`--input-namespace -=cert-manager` sets it on the namespaced resources of
stdin that have none, and only there (`--add-namespace-if-missing` would
set it on the plain manifests too). `--normalized-dir` reads `k8s/plain`
like `--static-dir`, but fails with exit code 2, and writes nothing, if a
manifest there is not normalized; the diff on stderr shows what to fix. So
the hand-written manifests stay in the form that is committed below
`zz_rendered/`, checked with the same CRDs and flags, without a separate
`kubenorm norm --check` call.

`--clean-out-dir` replaces the old
`zz_rendered/`, so every file is created from scratch. This is
important: otherwise the files of deleted resources stay in `zz_rendered/`,
the pull request does not show the deletion, and the GitOps tool keeps the
resources. To protect you from a typo, kubenorm removes only a directory that
contains nothing but `*.yaml` files, never a file or a symlink. The new tree is
written to a temporary directory next to `zz_rendered/` and then swapped
into place, so a failure (a full disk, two names that are one file on a
case-insensitive file system like the default one of macOS) leaves the old tree as
it was. On Linux the swap is atomic. Elsewhere (or on a file system without
`renameat2` exchange) the old tree is moved aside first: if kubenorm is
killed between the two renames, `zz_rendered/` is missing and the old tree
is in `.zz_rendered.kubenorm-*/old`. If kubenorm is killed while it writes,
a directory `.zz_rendered.kubenorm-*` may be left next to `zz_rendered/`;
it is skipped (with a warning) when its parent is read as input: remove it.
`--clean-out-dir` refuses to replace the working directory or one of its
parents.

If no resource is left, `norm` fails and keeps the old tree: an empty
`zz_rendered/` would make the GitOps tool prune everything. Pass
`--allow-empty` only to a call whose result may really be empty, see
[Empty output](norm.md#empty-output).

`--version-header=once` writes the kubenorm version into
`zz_rendered/_kubenorm.yaml` instead of into every file. Without it, every
update of kubenorm changes every file of the tree; with it, a kubenorm
update whose output is the same changes one line, and the pull request of
Renovate can be merged automatically when CI passes. See
[Version header](norm.md#version-header).

Only one input can be stdin. With several charts, render each one into a
file and give every file its namespace. The chart names and the values
files below are placeholders: fill in your charts and your values.

```bash
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# values/app-a.yaml and values/app-b.yaml: your values for the two charts.
helm template app-a ./charts/app-a --namespace team-a -f values/app-a.yaml >"$tmp/app-a.yaml"
helm template app-b ./charts/app-b --namespace team-b -f values/app-b.yaml >"$tmp/app-b.yaml"

kubenorm norm "$tmp/app-a.yaml" "$tmp/app-b.yaml" \
  --input-namespace "$tmp/app-a.yaml=team-a" \
  --input-namespace "$tmp/app-b.yaml=team-b" \
  --normalized-dir k8s/plain --clean-out-dir --version-header=once -o zz_rendered
```

Without `--clean-out-dir`, `-o` fails if the directory exists. Use
`--allow-existing-out-dir` only if several calls must write into one
directory: a file that is already there must have identical content
(apart from the version header, so a tree of an older kubenorm is fine),
otherwise the call fails and writes nothing, and the files of deleted
resources are kept, so the problem above comes back. Prefer one
`--clean-out-dir` directory per call, see
[Split the render by component](#split-the-render-by-component).
`-v`/`--verbose` prints every written file to stderr.

Every document on stdout starts with `---`, so the output of several
`kubenorm norm` calls can be piped into one. Two charts that render the same
resource with different content fail the last call; identical copies are
written once.

```yaml
# For example an Argo CD Application
spec:
  source:
    repoURL: https://github.com/example/gitops
    path: zz_rendered
    directory:
      recurse: true
```

No surprises anymore: every change is visible in the GitOps pull request, for
example a chart update that adds a Deployment, a values change that drops a
NetworkPolicy, or a new chart default. kubenorm removes the noise
(`helm.sh/chart` labels, defaults, key order), so the diff of `zz_rendered/`
shows only real changes.

`helm template` does not talk to a cluster. It does not know the Kubernetes
version or the APIs of your cluster, and `lookup` returns nothing:

- Pass `--kube-version 1.34.0` to helm if a chart checks
  `.Capabilities.KubeVersion` (for example to choose an API version).
- Pass `--api-versions monitoring.coreos.com/v1` (repeatable) to helm if a
  chart checks `.Capabilities.APIVersions`. Without it, such a chart silently
  leaves out its `ServiceMonitor`, although your cluster has the CRD.
  `kubenorm api-versions` lists them from your rendered CRDs, see
  [Split the render by component](rmp.md#split-the-render-by-component).
- If a chart uses `lookup` (for example to reuse an existing Secret), set the
  value in your values file instead.
- Helm hooks (`helm.sh/hook`: migration Jobs, test Pods, ...) are rendered
  too, and Flux applies them like normal resources (Argo CD runs them as
  sync hooks, so keep them there: `helmHooks: keep`). With Flux, check what
  the hooks of a chart do (some create objects the chart needs), pass
  `--no-hooks` (and `--skip-tests`) to `helm template` where you can do
  without them, and put `helmHooks: fail` into `.kubenorm.yaml` (or pass
  `--helm-hooks=fail`), so a hook that slips through fails the render
  instead of only warning, see [Helm hooks](norm.md#helm-hooks).
- A chart that renders a Secret puts its values into git in plain text.
  `rejectKinds: [Secret]` in `.kubenorm.yaml` (or `--reject-kinds Secret`)
  fails the render, and lists the Secrets, before anything is written; see
  [Rejected kinds](norm.md#rejected-kinds) and [Secrets](secrets.md).

## Several clusters

[Example: two clusters](example.md) is a complete setup that you can run
and deploy: two clusters with two namespaces each, one mise task per Helm
release, and an Argo CD Application per cluster.

- one output tree per cluster (`edge-cluster/zz_rendered`,
  `core-cluster/zz_rendered`), each with its own `--clean-out-dir`. Point
  the GitOps tool of each cluster at its tree; with one shared tree each
  cluster would prune the resources of the others.
- one `kubenorm norm` call per cluster reads all its renders: it fails if
  two of them define the same resource differently.

Flux needs no `kustomization.yaml` in the tree, it generates one with every
manifest below the path. Where the tree is applied as a kustomization
(`kubectl apply -k`, an Argo CD application of type Kustomize), add
`--kustomization`: kubenorm then writes `kustomization.yaml` with every
resource file, in the same atomic swap as the tree. Not for an Argo CD
application of type directory, like the one above, see
[Kustomization file](norm.md#kustomization-file).

## Update the versions with Renovate

Put every version in a variable of `render.sh` with a `# renovate:` comment
above it:

```bash
# renovate: datasource=helm depName=cert-manager registryUrl=https://charts.jetstack.io
CERT_MANAGER_VERSION=v1.21.3
```

Then add this to `renovate.json5`:

```json5
customManagers: [
  {
    customType: "regex",
    managerFilePatterns: ["**/render.sh"],
    matchStrings: [
      "# renovate: datasource=(?<datasource>\\S+) depName=(?<depName>\\S+)( registryUrl=(?<registryUrl>\\S+))?\\n\\w+=(?<currentValue>\\S+)",
    ],
  },
],
```

A Renovate pull request changes only the version, not `zz_rendered/`: the
CI check below fails until someone runs `./render.sh` and pushes the result
to the branch.

## Check in CI

Render in CI and fail the pull request if the committed `zz_rendered/` is not
up to date. `jdx/mise-action` installs the kubenorm version of your
`mise.toml`:

```yaml
# .github/workflows/rendered.yml
name: rendered
on: pull_request
jobs:
  rendered:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: jdx/mise-action@v5 # installs the tools of mise.toml: kubenorm, helm
      - run: ./render.sh
      - name: zz_rendered/ is up to date
        run: |
          git add --intent-to-add zz_rendered
          git diff --exit-code --stat HEAD -- zz_rendered || {
            echo "Run ./render.sh and commit zz_rendered/"; exit 1; }
```

Every written file starts with a header naming the kubenorm version, so a
render with another version shows up in the diff; with
`--version-header=once` only `zz_rendered/_kubenorm.yaml` changes.

## Migrate to the Rendered Manifests Pattern

To move an existing cluster to the Rendered Manifests Pattern without
recreating anything, see [Migrate to the Rendered Manifests Pattern](migrate.md).

## Split the render by component

One `render.sh` for a big cluster gets slow, and every change renders
everything. Split it by component (usually one chart, kustomization or
directory of plain manifests), not by namespace: a chart writes into its
namespace and creates cluster-scoped resources, and several charts share a
namespace like `monitoring`. Every component gets its own directory, and its
own `--clean-out-dir`, so components render independently and in parallel,
and the diff still shows deleted resources:

```text
zz_rendered/
  crds/            every CustomResourceDefinition of the cluster
  cert-manager/
  monitoring-vmagent/
```

Two things need the CRDs of the whole cluster, not only those of the
component: `helm template --api-versions` and kubenorm (scope, quantity
fields and schema defaults of custom resources). So the CRDs are a
component of their own, rendered first, and every other component reads
them from `zz_rendered/crds`:

```bash
# crds: the CustomResourceDefinitions of all charts, with the values of the
# components (values/cert-manager.yaml sets crds.enabled: true). Charts with
# CRDs in crds/ need --include-crds.
{
  helm template cert-manager cert-manager --repo https://charts.jetstack.io \
    --version v1.21.3 --namespace cert-manager -f values/cert-manager.yaml
  helm template traefik traefik --repo https://traefik.github.io/charts \
    --version 39.0.7 --namespace kube-system --include-crds -f values/traefik.yaml
} | kubenorm norm - --kind CustomResourceDefinition --clean-out-dir --version-header=once -o zz_rendered/crds

# Every other component, in any order or in parallel. Assign first: set -e
# does not stop at a failed $(...) inside the arguments of helm.
api_versions=$(kubenorm api-versions zz_rendered/crds)
helm template vmagent victoria-metrics-agent --repo https://victoriametrics.github.io/helm-charts \
  --version 0.51.0 --namespace monitoring -f values/vmagent.yaml --api-versions "$api_versions" |
  kubenorm norm - --crds zz_rendered/crds --exclude-kinds CustomResourceDefinition \
    --add-namespace-if-missing monitoring --clean-out-dir --version-header=once -o zz_rendered/monitoring-vmagent
```

A cluster without any CRD gets an empty `zz_rendered/crds`: pass
`--allow-empty` to that call, otherwise `norm` fails because no resource is
left (see [Empty output](norm.md#empty-output)).

`kubenorm api-versions` prints the versions comma-separated, as
`--api-versions` of helm takes them; `--separator ' '` changes that. If the
input has no CRDs, it prints a warning on stderr and nothing on stdout, and
exits 0.

`zz_rendered/crds` is committed, so a component can be rendered alone
without rendering the CRDs first. A changed CRD can change other components:
kubenorm removes the schema defaults of a CRD from its custom resources. So
render everything after a CRD change, and always in CI.

`norm` fails if one call reads the same resource twice with different
content; identical copies, like a CRD that two charts ship, are written
once. Separate calls do not see each other, so check the directories that
are applied to one cluster together:

```terminal
kubenorm duplicates zz_rendered
```

It lists every resource that is defined more than once, with its files, and
exits 1.
