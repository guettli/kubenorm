---
title: Rendered Manifests Pattern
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

{
  helm template cert-manager cert-manager --repo https://charts.jetstack.io \
    --version v1.21.3 --namespace cert-manager -f values/cert-manager.yaml |
    kubenorm norm - --add-namespace-if-missing cert-manager
} | kubenorm norm --clean-out-dir -o zz_rendered - k8s/plain
```

A chart that needs its own flags, like the namespace of the cert-manager
chart, gets an inner `kubenorm norm` call that writes to stdout. The last call
reads stdin and the plain manifests of `k8s/plain`, and writes the whole tree. `--clean-out-dir` deletes the old
`zz_rendered/` first, so every file is created from scratch. This is
important: otherwise the files of deleted resources stay in `zz_rendered/`,
the pull request does not show the deletion, and the GitOps tool keeps the
resources. To protect you from a typo, kubenorm removes only a directory that
contains nothing but `*.yaml` files.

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

## Several clusters

[examples/rmp/render.sh](https://github.com/guettli/kubenorm/blob/main/examples/rmp/render.sh) is a complete script for
several clusters, tested in the CI of kubenorm. Copy it and adapt it:

- one output tree per cluster (`zz_rendered/staging`, `zz_rendered/prod`),
  each with its own `--clean-out-dir`. Point the GitOps tool of each cluster
  at its tree; with one shared tree each cluster would prune the resources of
  the others.
- values in `values/common/CHART.yaml`, overrides in
  `values/CLUSTER/CHART.yaml`; plain manifests in `plain/common/` and
  `plain/CLUSTER/`
- manifests with `${VAR}` placeholders in `subst/common/` and
  `subst/CLUSTER/` (`${CLUSTER}` is the name of the cluster), see
  [Variables](norm.md#variables---envsubst). If a variable is not set, the render
  stops before it writes anything.
- a download cache for charts: a pinned chart version is pulled once
- every version in a variable with a `# renovate:` comment above it
- fails if a Secret ends up in `zz_rendered/`

Flux needs no `kustomization.yaml` in the tree, it generates one with every
manifest below the path.

To let Renovate update the versions, add this to `renovate.json5`:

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

## Many clusters and namespaces

[examples/multi](https://github.com/guettli/kubenorm/tree/main/examples/multi)
renders N clusters with M namespaces each, all built the same way, with a
podinfo release in every namespace. It is tested in the CI of kubenorm.

Everything is configured on three levels. Each level has the same
directories, all optional:

```text
global/                           every cluster
clusters/CLUSTER/                 one cluster
clusters/CLUSTER/namespaces/NS/   one namespace; the directory decides that NS exists
                                  (an empty one needs a file like .gitkeep for git)

  values/podinfo.yaml   helm values, a later level overrides an earlier one
  static/               plain manifests
  subst/                manifests with ${NAME} placeholders (--envsubst)
```

On the first two levels, `every-namespace/` (with `static/` and `subst/`)
holds manifests that are rendered into every namespace: of every cluster in
`global/every-namespace/`, of one cluster in
`clusters/CLUSTER/every-namespace/`. Typical content is the Namespace object,
a default-deny NetworkPolicy, a LimitRange or an Ingress.

On the namespace levels (`every-namespace/` and `namespaces/NS/`), manifests
without `metadata.namespace` get the namespace, and `${NAMESPACE}` is its
name. On `global/` and `clusters/CLUSTER/` there is no namespace: a
namespaced resource there must set `metadata.namespace`, otherwise it ends
up below `_cluster/`, and `${NAMESPACE}` is an unset variable.

[mise](https://mise.jdx.dev) pins kubenorm and helm, holds the variables
and runs the clusters in parallel. `mise.toml` has no scripts, only one
task per cluster that calls `render.sh` with the variables of the cluster:

```toml
[env]                 # variables of all clusters
OWNER = "platform-team"

[tasks."render:prod-eu"]
run = "./render.sh"
env = { CLUSTER = "prod-eu", DOMAIN = "eu.example.com" }

[tasks.render]        # mise run render: all clusters, in parallel
depends = ["render:*"]
```

`render.sh` renders one cluster. Per namespace it pipes `helm template`
with the values of the three levels, together with the `every-namespace/`
manifests and the manifests of the namespace, into
`kubenorm norm --add-namespace-if-missing NS`, which writes a normalized
stream to a temporary directory. One last `kubenorm norm` reads these
streams plus `static/` and `subst/` of `global/` and of the cluster, and
writes `zz_rendered/CLUSTER/` with `--clean-out-dir`. So:

- a new namespace is a new directory, a new cluster a directory plus a task;
- two sources that define the same resource differently fail the render;
- a variable that is not set stops the render. `render.sh` writes the new
  tree next to the old one and swaps them at the end, so a failed or stopped
  render (mise stops the other clusters when one fails) leaves the old tree
  complete.

`render.sh` needs bash 4.4 or newer (macOS: `brew install bash`). Helm
values files are not run through `--envsubst`: put values that differ
per cluster or namespace into the values file of that level.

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
render with another version shows up in the diff.

## Migrate to the Rendered Manifests Pattern

You start with resources in the cluster that were applied by hand
(`kubectl apply`, `helm install`) or rendered at deploy time (an Argo CD
Application with a Helm chart as source, a Flux HelmRelease). At the end the
same resources come from `zz_rendered/`, and nothing in the cluster was
recreated.

1. Install the tools:

   ```terminal
   mise use --pin github:guettli/kubenorm@latest github:guettli/dumpall@latest helm@latest
   ```

2. Collect what is deployed now. For each Helm release take the chart and
   version from `helm list -A` and the values from
   `helm get values RELEASE -n NS -o yaml > values/RELEASE.yaml` (this works
   for `helm install` and Flux). For Argo CD take chart, version and values
   from the Application. Resources applied by hand can be dumped with
   [dumpall](https://github.com/guettli/dumpall), per namespace that contains
   only such resources:

   ```terminal
   dumpall -n legacy --skip-owned --ignore-config-use-common -o k8s/plain
   ```

3. Write `render.sh` (see above) with the same chart versions, values,
   release names and namespaces, and run it.

4. Compare the rendered state with the cluster, and adapt values or manifests
   until the diff is empty:

   ```terminal
   dumpall --read-resource-names-from zz_rendered --clean-out-dir --ignore-config-use-common -o current
   kubenorm diff current zz_rendered
   ```

5. Find resources that exist in the cluster but not in `zz_rendered/`, for
   example a Namespace created by `helm install --create-namespace`. Dump the
   whole namespaces. Resources only on the left side are missing from the
   render: add them to `k8s/plain`, except the HelmRelease and its source,
   which step 7 deletes:

   ```terminal
   dumpall -n demo,legacy --skip-owned --clean-out-dir --ignore-config-use-common -o all
   kubenorm diff all zz_rendered
   ```

6. Commit `render.sh`, the values, `k8s/plain` and `zz_rendered/`, and add the
   CI check.

7. Let the GitOps tool apply `zz_rendered/`. Hand the resources over without
   deleting them:
   - Argo CD: change the source of the existing Application in place, from
     the chart to `path: zz_rendered/...` with `directory.recurse: true`. The
     resources keep their tracking, Argo CD updates them in place.
   - Flux: set `spec.suspend: true` on the HelmRelease first, then delete the
     HelmRelease and its HelmRepository or OCIRepository (Flux skips the Helm
     uninstall for a suspended HelmRelease). Then create a Kustomization for
     `zz_rendered/...`; it takes over the existing resources.
   - `helm install` or `kubectl apply`: create the Application or Kustomization
     for `zz_rendered/...`.

   Then remove the Helm release history, so that nobody runs `helm upgrade`
   on top. It only deletes Secrets (ConfigMaps with
   `HELM_DRIVER=configmap`), not the resources:

   ```terminal
   kubectl delete secret -n NS -l owner=helm,name=RELEASE
   kubectl delete configmap -n NS -l owner=helm,name=RELEASE
   ```

8. Run the diff of step 4 again: it stays empty.

The resources keep their UID. Argo CD (client-side apply) removes the defaults
that kubenorm dropped, and the api-server sets them again: the `generation` of
a Deployment goes up once, but the Pod template is unchanged, so no Pods are
restarted. Flux (server-side apply) leaves fields set by Helm, like the
`app.kubernetes.io/managed-by: Helm` label, on the objects; they are harmless.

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
} | kubenorm norm - --kind CustomResourceDefinition --clean-out-dir -o zz_rendered/crds

# Every other component, in any order or in parallel. Assign first: set -e
# does not stop at a failed $(...) inside the arguments of helm.
api_versions=$(kubenorm api-versions zz_rendered/crds)
helm template vmagent victoria-metrics-agent --repo https://victoriametrics.github.io/helm-charts \
  --version 0.51.0 --namespace monitoring -f values/vmagent.yaml --api-versions "$api_versions" |
  kubenorm norm - --crds zz_rendered/crds --exclude-kinds CustomResourceDefinition \
    --add-namespace-if-missing monitoring --clean-out-dir -o zz_rendered/monitoring-vmagent
```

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
