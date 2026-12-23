---
title: kubenorm norm
has_children: true
nav_order: 4
---

# `kubenorm norm`

Reads files, directories (recursive, `*.yaml` / `*.yml`) and stdin (`-`), in
any combination. Symlinks to directories are followed. A directory that is
read already in the same input (a symlink loop like `self -> .`, or a second
link to one directory: real directories are read before symlinked ones) is
skipped with a warning on stderr, and so is a link to the input directory or
one of its parents (`up -> ..`, `root -> /`), which would leave the input, and a
directory `.NAME.kubenorm-*`: an interrupted `norm --clean-out-dir` leaves
it next to the output directory; delete it. A file given twice, also by
another path (`dir` and `$PWD/dir`, or a symlink to it), is read once.

A `List` like the output of `kubectl get -o yaml` is read as its items:
`apiVersion: v1, kind: List` with a field `items`, or another kind that ends
with `List` (like `SecretList`) with `items` and no `metadata.name`. A
custom resource of a kind like `AllowList` has a name, so it is a resource
even with a field `items`. `items` must be a list; `items: null` is an
error.

Stdin is read if `-` is given. Without any input (no argument, no directory
flag), stdin is also read if it is a file with content:
`kubenorm norm -o out < all.yaml`. A pipe is never read without `-`, not even
one with data in it: whether its writer has written yet when `norm` starts is
a matter of timing (`helm template ... | kubenorm norm -o out` would fail
now and then), and in a `while read` loop the pipe is the input of the loop.
So with a pipe, an empty file, `/dev/null` or a terminal and no input,
`norm` fails with "requires at least 1 arg", as before; pass `-`.
`explain`, `duplicates` and `api-versions` read a file on stdin the same
way; `diff` always needs both sides.

With other inputs but without `-`, `norm` fails if stdin has
content (a pipe, or a file with unread content) instead of silently
ignoring it, so `helm template ... | kubenorm norm --static-dir DIR` (the
`-` forgotten) does not lose the output of helm. The check is best effort:
it sees only content that is there when the inputs are read; an empty pipe
passes. Pipes are checked on Linux, macOS and (since v1.94.0) Windows. A
terminal and `/dev/null` (`NUL` on Windows) are fine. Where stdin has
unrelated content, for example in a `while read` loop, redirect it from
`/dev/null`: `kubenorm norm --static-dir DIR -o out </dev/null`. See
[Upgrading](upgrading.md#stricter-checks).

YAML is read with YAML 1.1 semantics, like kubectl: unquoted `y`, `n`, `yes`,
`no`, `on`, `off`, `true` and `false` are booleans. `apiVersion`, `kind`,
`metadata.name`, `metadata.namespace`, `metadata.generateName` and the values
of labels and annotations must be strings, so a value like `namespace: n` or
`enabled: on` is an error naming the document and the field (quote it), as it
is for kubectl and the api-server. Without this, `namespace: n` would silently
make a resource cluster-scoped. Documents with neither `kind` nor
`apiVersion` are not checked.

Like kubectl, kubenorm reads an unquoted integer as a 64-bit integer and
every other number as a float64. An integer that does not fit, like
`123456789012345678901234567890` (it would become
`1.2345678901234568e+29`), `9223372036854775808` (written as
`9223372036854776000`) or `0xFFFFFFFFFFFFFFFF`, is an error that names
the document and the line in the file: quote it to keep it as a string.
Decimals and exponents (`3.14159265358979323846`, `1e-400`) are float64 as
for kubectl and the api-server, and are written in their shortest form. Errors count documents like a reader does, a document with only
comments included; stdin is named `stdin`.

Label keys and values must be strings with the syntax the api-server
accepts, so a typo like `app: flex-gateway-"gw"` is an error too. This
applies to `metadata.labels` of every kind and, in the built-in kinds, to
the labels of templates, to `matchLabels`, to `nodeSelector` and to the
`selector` of a Service: there the typo would otherwise be a selector that
matches nothing.

The labels of a pod are written twice: in the pod template and in the
selectors of its pod affinity, pod anti-affinity and topology spread
constraints. A typo in one of them is valid, and the selector silently
matches nothing. So a selector that matches no pod of the input in its
namespace is an error, which names the selector and the labels of the pod:

```text
Error: pod selectors that match no pod of the input:
  Deployment gw/gw from deploy.yaml: spec.template.spec.affinity.podAntiAffinity.requiredDuringSchedulingIgnoredDuringExecution[0].labelSelector (app=gw-intrn) matches no pod of the input in its namespace, the labels of its pod are: app=gw-intern
```

This applies to `norm` and `diff`; `explain` warns. The pods of the input
are the pod templates of the workloads (also of custom resources with
`spec.template`, like an OpenShift DeploymentConfig) and the Pods, also the
ones that a filter skips (the Pods of a cluster dump). The selectors of
Argo Rollouts are checked like the ones of Deployments; their pods can also
have the labels of the canary, stable, active and preview metadata. A
resource without namespace can be in any namespace. Resources with a
controller (the ReplicaSets of a Deployment, the Jobs of a CronJob) are not
checked, the controller is.
Labels that the config removes from pod templates (`helm.sh/chart`) are
ignored in the selectors, so the normalized output passes again.

If a selector selects pods that are not in the input, use
`--allow-unmatched-pod-selectors`: then it is a warning on stderr. Such
pods are pods of an operator (a CloudNativePG cluster), pods of another
chart rendered separately, or labels that are set at runtime (the role of a
database pod). Not checked are selectors of other namespaces
(`namespaceSelector`, `namespaces` with another namespace), with labels
that controllers add (`pod-template-hash`, `job-name`, ...), and empty
selectors. In the Go package it is a warning, unless
`Options.StrictPodSelectors` is set.

A field that the type of a resource does not have is an error, too. The
api-server drops it (or rejects the object, with kubectl's strict field
validation), so a typo like `replcas: 2` has no effect, and Argo CD shows
a diff that never goes away:

```text
Error: unknown fields, the api-server drops them:
  Deployment web/web from deploy.yaml: unknown field spec.template.spec.containers[0].imagePullPolicyy
```

Known are the fields of the built-in kinds (generated from `k8s.io/api`;
of CustomResourceDefinitions only `metadata`), and of custom resources whose
CRD is part of the input or given with `--crds`, by the CRD schema
(`x-kubernetes-preserve-unknown-fields` and `additionalProperties` allow
other fields; `metadata`, also of embedded resources, is checked like the
api-server does). Not checked are custom resources without known CRD (and
documents of other tools, like a Backstage `catalog-info.yaml`), the `spec`
of CRDs and APIServices, and API versions that `k8s.io/api` no longer has.
The common config removes `status`, so it is not checked either.

The field is removed from the output, as in the cluster. An unknown field
that is empty (`null`, `{}`, `[]`, `""`), or empty after the
`removeFields` rules (`{a: null}`), is removed without error: it has
no effect, and Go clients write `creationTimestamp: null` into the pod
templates of custom resources. A field that `keepFields` keeps or a
`removeFields` rule removes is no error: use a `removeFields` rule for the
typo of a chart you cannot change. If the cluster has another version than
kubenorm or the CRD, so that it knows the field (a new field, or an alpha
field that `k8s.io/api` has dropped since), use `--allow-unknown-fields`:
then it is a warning on stderr, and the field is kept, so a difference in
it stays visible in `kubenorm diff`. In the Go package it is such a
warning, unless `Options.StrictUnknownFields` is set.

```terminal
# helm output -> normalized tree, one file per resource
helm template my-release ./chart | kubenorm norm --clean-out-dir -o zz_rendered/my-release -

# helm output plus hand-written manifests (static-input/ is read recursively)
helm template my-release ./chart | kubenorm norm --clean-out-dir -o zz_rendered/my-release - --static-dir static-input/

# normalize to stdout (one multi-document stream, sorted)
kubenorm norm ./manifests

# CI guard: exit 1 and show a diff if hand-written manifests are not normalized
kubenorm norm --static-dir k8s/static-input --check

# the same check, while rendering: fail and write nothing if k8s/plain is not normalized
helm template my-release ./chart | kubenorm norm - --input-namespace -=my-ns --normalized-dir k8s/plain --clean-out-dir -o zz_rendered/
```

Manifests come from arguments (files, directories, `-` for stdin) and from
four directory flags, which take directories only and can be repeated:
`--static-dir` (read as they are, like a directory argument),
`--envsubst-dir` (`${NAME}` replaced, see below), `--template-dir`
(pongo2 templates, see below) and `--normalized-dir` (read like
`--static-dir`, but must already be normalized, see below). The examples name the directories after the
flags: `static-input/`, `envsubst-input/` and `template-input/`.

`--envsubst-dir` and `--template-dir` were called `--envsubst` and
`--template` before. The old names still work, also with a single file,
but print a warning and will be removed with the next major version.

`--check` ignores comments, key order, file layout and empty
`labels`/`annotations` maps: it only fails if normalization would change the
content or drop a resource (for example a Pod, which the common config
skips). Resources that `--namespaces`, `--kind`, `--exclude-kinds`,
`--name-regex`, `--exclude-namespaces`, `--skip-name-glob`, `--skip-owned` or
`--helm-hooks=drop` drop are not checked; `helmHooks: drop` in a config file
is a rule like `skipResources`, so `--check` fails for a hook. A Helm hook
with `--helm-hooks=fail` and a kind of `--reject-kinds` make `--check` fail
with exit code 2, like `norm` without `--check`; see [Helm hooks](#helm-hooks).

## Empty output

`norm` fails with exit code 2, and writes nothing, if no resource is left
after the filters: the input is empty, or the filters (`--kind`,
`--namespaces`, a `skipResources` rule, ...) dropped everything. An empty
result is usually a render that failed without an error (an empty pipe, a
values file that disables everything) or a wrong filter, and an empty tree
is dangerous: with `--clean-out-dir` it replaces the old one, and Flux
prune (or Argo CD with pruning) then deletes everything that the directory
deployed. An existing `--out-dir` stays as it was. This applies to `-o` and
to stdout. `--allow-empty` writes the empty result (stdout: only the header;
`-o`: an empty directory).

`--check` does not fail for an empty input: it writes nothing. `diff` and
`explain` neither: an empty side is a valid comparison (it shows what a
deletion would remove).

## Version header

Every written file starts with a comment that names the kubenorm version.
`--comment` adds a line of your own below it:

```yaml
# https://github.com/guettli/kubenorm version: vX.Y.Z
# rendered by render.sh, do not edit
apiVersion: v1
...
```

So every kubenorm update changes every file of a rendered tree, even if the
normalized content stays the same, and the pull request that updates
kubenorm can't be merged automatically without masking those lines.
`--version-header` changes that:

| Value | `-o DIR` | stdout |
| --- | --- | --- |
| `per-file` (default) | the version in every file | the version once at the top |
| `once` | the version only in `DIR/_kubenorm.yaml` | the version once at the top |
| `none` | no version | no version |

`_kubenorm.yaml` holds only comments, so it is valid YAML without a
resource:

```yaml
# https://github.com/guettli/kubenorm version: vX.Y.Z
# The version of kubenorm that wrote the files of this directory (norm --version-header=once).
```

kubenorm (`norm`, `diff`, `duplicates`, `--crds`), kustomize and Flux
(also when it generates a `kustomization.yaml` for a directory without one)
find no resource in it. It is written with the other files, so
`--clean-out-dir` replaces it in the same atomic swap, and removes it when
you go back to `per-file`. With `--allow-existing-out-dir`,
`_kubenorm.yaml` is rewritten if the call writes at least one other file,
so it names the version that wrote the last files; if the call writes
nothing new, an existing one stays. kubenorm replaces only a
`_kubenorm.yaml` that it wrote. `--comment` is written into every file
with any `--version-header`. `--version-header` is a flag only, not a
config key: the config has no output settings.

## Kustomization file

With `-o`, `--kustomization` also writes `DIR/kustomization.yaml`, which
lists every resource file of the directory, sorted:

```yaml
# Written by kubenorm norm --kustomization: lists every resource file of this directory.
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
resources:
- _cluster/Namespace/demo.yaml
- demo/ConfigMap/web.yaml
```

Use it where the tree is applied as a kustomization: `kubectl apply -k`,
`kustomize build`, an Argo CD application of type Kustomize. Flux
generates the same list itself if a directory has no `kustomization.yaml`.
Not with an Argo CD application of type directory: Argo CD would apply
`kustomization.yaml` as a resource. `_kubenorm.yaml` is not listed.

kubenorm does not read `kustomization.yaml` as a resource (it has no
`metadata`), so the tree can be read back with `norm`, `diff` or
`duplicates`. With `--clean-out-dir` it is part of the new tree and of the
atomic swap. With `--allow-existing-out-dir` it lists every `*.yaml` file
of the directory, also the ones of earlier calls; a subdirectory with a
`kustomization.yaml` of kubenorm (an earlier call with `-o DIR/sub
--kustomization`) is listed as a directory, not its files, like Flux
does it. It replaces only a `kustomization.yaml` that kubenorm wrote (the
first line above); for another one it fails before it writes anything.
A namespace named `kustomization.yaml` or `_kubenorm.yaml` is an error
with these flags.

## Already normalized manifests (`--normalized-dir`)

Hand-written manifests that are copied into the output should be in the
form that `norm` writes, so that the committed copy and the source do not
drift apart. `--normalized-dir DIR` reads `DIR` like `--static-dir`, and
compares every resource in it with its normalized version, like `--check`,
in the same call: with the same flags, config and CRDs (`--crds` and CRDs
of the other inputs). If one differs, `norm` writes the diff to stderr
(stdout may be the output), fails with exit code 2 and writes nothing.
`--check` exits with 1 for a difference, but `norm` refuses to write here,
as for `--reject-kinds` and `--helm-hooks=fail`, so it is an error:

```text
--- k8s/plain/cm.yaml
+++ normalized: ns/ConfigMap/ok.yaml
@@ -3,5 +3,7 @@
   a: "1"
 kind: ConfigMap
 metadata:
+  labels:
+    team: a
   name: ok
   namespace: ns
Error: --normalized-dir: not normalized (see the diff above), nothing was written: k8s/plain/cm.yaml
```

Like `--check`, it ignores comments, key order and the file layout, and a
resource that the config drops (a Pod) is not normalized. The flags that
change resources apply to it too: with `--set-label team=a`, the label must
be in the file; `--add-namespace-if-missing` needs the namespace in the
file (use `--input-namespace` for the other inputs instead); a patch of
`--patches` that matches it must already be applied. With `--check`,
`--normalized-dir` is an input like `--static-dir`. `explain` reads it like
`--static-dir`, so it shows what is not normalized. A file that is read
both via `--normalized-dir` and another input (the same directory, or a
symlink to it) is checked. The check runs before the one for
[empty output](#empty-output).

## Variables (`--envsubst-dir`)

Directories given with `--envsubst-dir` are read like `--static-dir`, but `${NAME}` is replaced with the environment variable `NAME` first
(with [simplesub](https://github.com/guettli/simplesub)).
`envsubst-input/configmap.yaml`:

<!-- gendocs: file envsubst-input/configmap.yaml -->
```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: cluster-info
  namespace: podinfo
data:
  greeting: Hello from ${CLUSTER}   # replaced: Hello from prod
  script: echo $HOME                # stays: no braces
```

```terminal
CLUSTER=prod kubenorm norm --static-dir static-input --envsubst-dir envsubst-input -o zz_rendered/prod
```

To stdout, without `-o`:

<!-- gendocs: session CLUSTER=prod kubenorm norm --envsubst-dir envsubst-input -->
```text
$ CLUSTER=prod kubenorm norm --envsubst-dir envsubst-input
# https://github.com/guettli/kubenorm version: vX.Y.Z
---
apiVersion: v1
data:
  greeting: Hello from prod
  script: echo $HOME
kind: ConfigMap
metadata:
  name: cluster-info
  namespace: podinfo
```

The rules are strict on purpose, so a typo can't slip through:

- Only `${NAME}` is replaced. `$NAME` without braces stays as it is, so shell
  scripts in ConfigMaps keep working.
- NAME is 1 to 64 characters `a-z`, `A-Z`, `0-9` and `_`. Anything else after
  `${` is an error, also defaults like `${NAME:-x}`. There is no escape.
- `${NAME}` is replaced everywhere in the file, also in YAML comments.
- A variable that is not set is an error; set to `""` is fine. kubenorm
  reports every placeholder error with file and line, and writes nothing.
- Values are inserted as they are, not quoted. A value with `: ` or a newline
  can break the YAML.

Directories are read recursively (`*.yaml`, `*.yml`). A file must not be
read both as an argument and via `--envsubst-dir`, so keep `envsubst-input/`
outside the directories you pass as arguments or to `--static-dir`.
`--envsubst-dir` can't be combined with `--check`. To check the placeholders only, without writing anything:

```terminal
CLUSTER=prod kubenorm norm --envsubst-dir envsubst-input >/dev/null
```

The output depends on the environment, so render in CI with the same
variables. Don't put secrets in variables: they end up in `zz_rendered/`.

## Templates (`--template-dir`)

<!-- Jekyll would read the template syntax as Liquid. -->
{% raw %}
`--envsubst-dir` only replaces variables. For conditions and loops,
`--template-dir` renders the template files (`*.yaml.j2`, `*.yml.j2`) of a
directory with [pongo2](https://github.com/flosch/pongo2) (Django
template syntax, close to Jinja) before they are read. The `.j2` suffix
keeps YAML linters and editors from reading a template as YAML, and gives
Jinja syntax highlighting. `--template-values` gives the template a YAML mapping as
`values`, `env("NAME")` reads an environment variable.
`template-input/configmaps.yaml.j2`:

<!-- gendocs: file template-input/configmaps.yaml.j2 -->
```jinja
{% for team in values.teams %}
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ team.name }}-settings
  namespace: {{ team.name }}
data:
  cluster: {{ env("CLUSTER") }}
{% if team.debug %}
  logLevel: debug
{% else %}
  logLevel: info
{% endif %}
{% include "_owner.j2" %}
{% endfor %}
```

`template-input/_owner.j2`, included above:

<!-- gendocs: file template-input/_owner.j2 -->
```jinja
  owner: {{ team.owner|lower }}
```

`values-prod.yaml`:

<!-- gendocs: file values-prod.yaml -->
```yaml
teams:
- name: web
  owner: Alice
  debug: true
- name: shop
  owner: Bob
```

<!-- gendocs: session CLUSTER=prod kubenorm norm --template-dir template-input --template-values values-prod.yaml -->
```text
$ CLUSTER=prod kubenorm norm --template-dir template-input --template-values values-prod.yaml
# https://github.com/guettli/kubenorm version: vX.Y.Z
---
apiVersion: v1
data:
  cluster: prod
  logLevel: info
  owner: bob
kind: ConfigMap
metadata:
  name: shop-settings
  namespace: shop
---
apiVersion: v1
data:
  cluster: prod
  logLevel: debug
  owner: alice
kind: ConfigMap
metadata:
  name: web-settings
  namespace: web
```

The rules:

- `env("NAME")` fails if `NAME` is not set, like `--envsubst-dir`.
- **A typo is not an error**: an unknown variable or key renders as an
  empty string, as in Django, so `{{ vaules.x }}` and `{{ values.nope }}`
  both give `""`. pongo2 has no strict mode. Review the rendered output (it
  is committed, see [RMP](rmp.md)); use `{{ values.x|default:"..." }}`
  where an empty value is intended.
- Values render like YAML: `1.0` and `0.1` as written, `true`/`false`,
  dates as written, lists and mappings as JSON (which is YAML too), for
  example `args: {{ values.args }}`. Values are inserted as they are, not
  quoted. Numbers and booleans keep their type in `{% if %}`.
- Autoescaping (for HTML) is off, in included templates too: `<` and `&`
  stay as they are.
- A line with only a tag leaves an empty line. That matters in a block
  scalar (`key: |`); start the tag with `{%-` there, which removes the
  whitespace before it, the line break included:

  ```yaml
  conf: |
    a=1
    {%- if values.debug %}
    debug=true
    {%- endif %}
  ```

- `{% include %}`, `{% extends %}` and `{% import %}` resolve names relative
  to the including file. Only files below the template path (the
  directory given to `--template-dir`) can be
  read; `{% ssi %}` is not available. A name that starts with `/` is
  absolute on every OS, so it is outside of the template path: an error.
  On Windows, so is a name that starts with `\` or a drive like `C:`.
- Directories are read recursively. Only `*.yaml.j2` and `*.yml.j2`
  (any case) are rendered as manifests. Name included files for example
  `_owner.j2`: a `*.yaml.j2` would be rendered on its own too.
- Strict, so nothing is dropped silently:
  - A plain `*.yaml` or `*.yml` file in a template directory is an error,
    unless it is read in another way, like a `--template-values` or
    `--patches` file next to the templates.
  - A template directory without templates is an error.
  - A template given as an argument or found in an input directory (or an
    `--envsubst-dir` directory) is an error, so a forgotten `--template-dir` can't
    empty the output.
- A later `--template-values` file replaces the top-level keys of an
  earlier one, so `--template-values common.yaml --template-values prod.yaml`
  overrides the defaults per cluster. A values file has one YAML document
  with a mapping; duplicate keys are an error.
- kubenorm reports the errors of all templates with file, line and column,
  and writes nothing. A file must be read in one way only: as an argument,
  via `--envsubst-dir`, as `--template-values` or as `--patches`.
  `--template-dir` can't be combined with `--check`.

{% endraw %}

## Patches (`--patches`)

Some changes can't be made with the values of a chart: a sidecar, a limit
the chart does not expose, a label on one resource. `--patches` applies
patches from files and directories to the input, before normalization:

<!-- gendocs: file patches/010-resources.yaml -->
```yaml
# Containers are merged by name: the limits of web change, a sidecar is added.
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: demo
spec:
  template:
    spec:
      containers:
      - name: web
        resources:
          limits:
            memory: 2Gi
      - name: log-shipper
        image: fluent/fluent-bit:4.0
```

<!-- gendocs: file patches/020-team.yaml -->
```yaml
# "*": the Deployment web in every namespace. TEAM comes from the environment.
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: "*"
  labels:
    team: ${TEAM}
```

<!-- gendocs: file patches/030-json-patch.yaml -->
```yaml
# JSON patch (RFC 6902): fail if the first container is not web, then set
# its image by list index. Works for custom resources too.
apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
  namespace: demo
$jsonPatch:
- op: test
  path: /spec/template/spec/containers/0/name
  value: web
- op: replace
  path: /spec/template/spec/containers/0/image
  value: nginx:1.28
```

<!-- gendocs: session TEAM=platform kubenorm norm deploy.yaml --patches patches -->
```text
$ TEAM=platform kubenorm norm deploy.yaml --patches patches
# https://github.com/guettli/kubenorm version: vX.Y.Z
---
apiVersion: apps/v1
kind: Deployment
metadata:
  labels:
    app: web
    team: platform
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
      - image: nginx:1.28
        name: web
        resources:
          limits:
            cpu: "1"
            memory: 2Gi
      - image: fluent/fluent-bit:4.0
        name: log-shipper
```

The rules:

- A patch names its target with `apiVersion` (only the group counts),
  `kind`, `metadata.name` and `metadata.namespace`. The namespace is
  required, unless the kind is cluster-scoped (then it must be missing, and
  a namespace that the resource carries anyway is ignored). It is a glob:
  `"*"` patches the resource in every namespace, `team-*` in the namespaces
  starting with `team-`. `"*"` also matches a namespaced resource that has
  no namespace (below `_cluster/`).
- A patch that matches no resource is an error, and nothing is written. So
  a renamed resource or a typo does not silently disable a patch.
- The kinds of `k8s.io/api` (all versions, `apps/v1beta1` included) get a
  [strategic merge patch](https://kubernetes.io/docs/tasks/manage-kubernetes-objects/update-api-object-kubectl-patch/),
  like `kubectl patch`: lists like `containers`, `env` or `ports` are
  merged by their key, and `$patch: delete` removes an item. The patch
  strategies are those of the newest version of the kind. Other kinds get
  a JSON merge patch ([RFC 7386](https://www.rfc-editor.org/rfc/rfc7386)):
  maps are merged, `null` removes a key, lists are replaced as a whole. This
  includes custom resources, CustomResourceDefinitions and APIServices.
- A directive (`$patch`, `$retainKeys`, `$setElementOrder/...`) below a
  field that the resource does not have is an error: write the field
  without it.
- A patch with only `$patch: delete` besides the target removes the
  resource.
- A patch with a `$jsonPatch` list besides the target applies
  [JSON patch](https://www.rfc-editor.org/rfc/rfc6902) operations instead
  of a merge patch, to any kind: `add`, `remove`, `replace`, `move`, `copy`
  and `test`, with JSON pointers (`/spec/containers/0/image`, `~1` for a
  `/` in a key) and list indexes. Use it where a merge patch can't reach,
  like one item of a list of a custom resource, and `test` to fail loudly
  when a chart reorders a list:

  ```yaml
  apiVersion: example.com/v1
  kind: Widget
  metadata:
    name: w
    namespace: demo
  $jsonPatch:
  - op: test
    path: /spec/template/spec/initContainers/1/name
    value: init-config
  - op: replace
    path: /spec/template/spec/initContainers/1/resources
    value:
      limits:
        memory: 256Mi
  ```

  The operations are applied in order. `add` needs the parent: `add
  /metadata/labels/team` fails if the resource has no labels, add
  `/metadata/labels` with `{team: x}` instead. `test` compares numbers by
  value (`1` equals `1.0`) and `null` is a value. A failing `test`, a path
  that does not exist (also for `replace`, which `kubectl patch` would
  add), a negative list index or one with a leading zero (`01`), `-` for
  an existing item (`remove /spec/list/-`) and an unknown field of an
  operation are errors that name the file, the document and the operation,
  like `patch from
  patches/x.yaml document 2 for Widget demo/w from in.yaml:
  $jsonPatch[0] (test "/spec/template/spec/initContainers/1/name"): test
  failed: ... is "init-db", want "init-config"`. `$jsonPatch` can't be
  combined with other fields (write a second document for a merge patch)
  and is only allowed at the top level. An operation must not change the
  group of `apiVersion`, `kind`, `metadata.name` or `metadata.namespace`,
  which select the target. The key starts with
  `$`, so it can't clash with a field of a resource: Kubernetes field names
  are identifiers, and `$` marks the directives of patches.
- Patches are applied in order: the `--patches` flags in the order given, a
  directory recursively with its files sorted by path in byte order (like
  `LC_ALL=C sort`: `10-x.yaml` comes before `9-x.yaml`, so use `010-`,
  `020-`, ...), the documents of a file from top to bottom. A later patch
  overrides an earlier one.
- `${NAME}` is replaced with the environment variable `NAME` in every patch,
  with the strict rules of [`--envsubst-dir`](#variables---envsubst-dir): a
  variable that is not set is an error. `$patch` and `$jsonPatch` are not
  touched. The value is inserted as text: in a JSON pointer, a `/` in the
  value adds a level, so write keys with `/` as `~1`
  (`/metadata/annotations/example.com~1team`) and use variables in
  pointers only for values without `/`.
- Patches are applied after `--add-namespace-if-missing` and
  `--overwrite-namespace`, so they target the final namespace, and before
  the filters and the normalization, so their result is normalized too.
- Every document of a patch file is a patch: a document without
  `metadata` (a typo like `metdata:`) is an error, not ignored. SOPS-encrypted
  patches and Lists are errors too.
- A file must not be read both as an input and as a patch. `--patches`
  can't be combined with `--check`.

`kubenorm explain --patches DIR` shows every change of a patch:

<!-- gendocs: session TEAM=platform kubenorm explain deploy.yaml --patches patches -->
```text
$ TEAM=platform kubenorm explain deploy.yaml --patches patches
demo/apps_Deployment/web.yaml (from deploy.yaml)
  ~ spec.template.spec.containers[0].resources.limits.memory: "1024Mi" -> "2Gi"  [patch patches/010-resources.yaml]
  + spec.template.spec.containers[1]: {"image":"fluent/fluent-bit:4.0","name":"log-shipper"}  [patch patches/010-resources.yaml]
  + metadata.labels.team: "platform"  [patch patches/020-team.yaml]
  ~ spec.template.spec.containers[0].image: "nginx:1.27" -> "nginx:1.28"  [patch patches/030-json-patch.yaml]
  ~ spec.template.spec.containers[0].resources.limits.cpu: "1000m" -> "1"  [quantityFields[apps-pod-template] in common config: ...*ontainers.resources.limits.*]
  - metadata.creationTimestamp: "2026-01-01T00:00:00Z"  [removeFields[server-metadata] in common config: metadata.creationTimestamp]
  - metadata.labels["helm.sh/chart"]: "web-1.2.3"  [removeFields[server-metadata] in common config: ...labels.helm\.sh/chart]
  - status: {"replicas":2}  [removeFields[server-metadata] in common config: status]
  - spec.template.spec.containers[0].imagePullPolicy: "IfNotPresent"  [removeFields[apps-pod-template-defaults] in common config: ...template.spec.*ontainers.imagePullPolicy]
  - spec.revisionHistoryLimit: 10  [removeFields[deployment-defaults] in common config: spec.revisionHistoryLimit]
```

## Helm and kustomize

kubenorm reads stdin, so it fits behind every renderer:

```terminal
kustomize build overlays/prod | kubenorm norm --clean-out-dir -o zz_rendered/prod -
```

With Helm 3 it also works as a post-renderer (Helm 4 only accepts
post-renderer plugins, use the pipe there):

```terminal
helm template demo ./chart --post-renderer kubenorm --post-renderer-args norm --post-renderer-args -
```

Use it for `helm template` (rendering for review, diff or RMP), not for
`helm install` / `helm upgrade`: the common config drops resources like bare
Pods, which would then not be deployed.

## Helm hooks

`helm template` renders the hooks of a chart too: resources with the
annotation `helm.sh/hook` (`pre-install`, `post-upgrade`, `test`, the
`crd-install` of Helm 2, ...). Helm runs a hook at its point of the release
and deletes it again, depending on `helm.sh/hook-delete-policy`. Flux and
`kubectl apply` know nothing of that: they apply a hook once, together with
everything else, and keep it, so a migration Job runs before the new
Deployment exists. Argo CD is different: it runs a resource with this
annotation as a sync hook (except `crd-install`), whatever the source
type, so with Argo CD use `--helm-hooks=keep`.

`--helm-hooks` says what `norm` does with them:

- `warn` (the default) keeps them and writes one short warning per hook to
  stderr, then one hint:

  ```text
  Warning: Helm hook pre-install: app/batch_Job/migrate.yaml
  Warning: Flux and kubectl apply Helm hooks like normal resources; --helm-hooks=drop, fail or keep (keep for Argo CD, which runs them as hooks)
  ```

- `fail` fails with exit code 2 and writes nothing. The error lists every
  hook with its source and hook types. `--check` fails the same way.
- `drop` drops them like a filter (`kubenorm explain` shows
  `dropped: --helm-hooks=drop: Helm hook ...`, the skip summary of
  `kubenorm diff` counts them).
- `keep` keeps them without a warning.

Hooks that a filter drops (`--kind`, a `skipResources` rule, a patch with
`$patch: delete`, ...) are not reported. The check runs before
normalization, so a `removeFields` rule that removes the annotation does
not hide a hook. With `fail`, setting the annotation `helm.sh/hook` with
`--set-annotation` or `setMetadata` is an error: it is set after the check.

`helmHooks:` in a [config file](config.md) sets the mode, the flag
overrides it. A message names where the mode comes from
(`--helm-hooks=drop` or `helmHooks: drop in .kubenorm.yaml`).

Instead of `drop`, you can leave the hooks out when rendering: `helm
template --no-hooks` (and `--skip-tests` for test hooks), with `fail` to
make sure none comes back. Check what the hooks of a chart do first: some
charts create objects they need in hooks, for example the certificates of
their webhooks in a hook Job. Without the hook, the chart does not work.

`diff` and `explain` never fail because of Helm hooks, see
[Rejected resources in diff and explain](#rejected-resources-in-diff-and-explain).

## Rejected kinds

`--reject-kinds KIND[,KIND]` (globs like `--kind`, repeatable) fails with
exit code 2 and writes nothing if a resource of such a kind is left after the
filters. The error lists every such resource with its source:

```terminal
$ helm template ./chart | kubenorm norm - --reject-kinds Secret -o zz_rendered
Error: resources of a rejected kind:
  Secret app/db from stdin (--reject-kinds Secret)
a Secret belongs into git encrypted (SOPS) or not at all (an external secret operator)
Remove these resources from the input, or drop them with --exclude-kinds or a skipResources rule.
```

Use it for kinds that must never end up in git in plain text, like
`Secret`. `rejectKinds:` in a [config file](config.md) adds kinds. A
resource that `--exclude-kinds` or another filter drops is not rejected.
SOPS-encrypted documents are never written and not checked.

## Rejected resources in diff and explain

`diff` and `explain` write no manifests, so they never fail because of
`--reject-kinds`, `rejectKinds`, `--helm-hooks=fail` or `helmHooks: fail`;
`kubenorm diff` of a cluster dump works with `rejectKinds: [Secret]` in
`.kubenorm.yaml`. `diff` writes one warning per rejected resource
(`Warning: rejected: app/Secret/db.yaml (rejectKinds in .kubenorm.yaml:
Secret)`), once even if both sides have it; `explain` shows
`rejected, norm fails: ...` below the resource. Their default for Helm
hooks is `keep`: they warn about hooks only with `--helm-hooks=warn` or
`helmHooks: warn`. `drop` works as a filter, like in `norm`.

## Namespaces of rendered charts

Some charts rely on `helm --namespace` and do not set `metadata.namespace`.
`--add-namespace-if-missing NS` sets it on every namespaced resource without a
namespace, `--overwrite-namespace NS` sets it on all namespaced resources.

```terminal
helm template liqo liqo/liqo --namespace liqo | kubenorm norm - --add-namespace-if-missing liqo -o out/
```

`--input-namespace PATH=NS` (repeatable) does the same as
`--add-namespace-if-missing NS`, but only for the resources of one input,
so one call can read several charts with different namespaces and plain
manifests that already have theirs, without a kustomize step per chart:

```terminal
helm template liqo liqo/liqo --namespace liqo |
  kubenorm norm - --input-namespace -=liqo --static-dir k8s/plain -o out/
```

`PATH` is an input as given: an argument, a directory of `--static-dir`,
`--envsubst-dir` or `--template-dir`, or `-` for stdin. `dir` and `dir/`
are the same input, `dir` and `/abs/dir` are not. A `PATH` that is not an
input, or that is given twice, is an error, and so is an invalid
namespace. A `--normalized-dir` is an error too: its manifests must have
their namespace already, and a namespace set by `norm` would make them not
normalized. `--input-namespace` wins over `--add-namespace-if-missing`,
which applies to the other inputs, and it excludes `--overwrite-namespace`
(checked before stdin is read). A file that is read via two inputs (a
directory and a file in it, a directory below another one, or a symlink)
must get the same namespace from both, otherwise `norm` fails: read it via
one input only. `--check` and `explain` (shown as
`[--input-namespace]`) apply it like `norm`.

kubenorm has no api-server to ask whether a kind is cluster-scoped. It uses,
in this order:

1. CRDs contained in the input or given with `--crds` (`spec.scope`),
2. the `clusterScopedResources` section of your config,
3. a built-in list of Kubernetes kinds and the cluster-scoped CRDs of common
   projects (cert-manager, Gateway API, Cilium, Calico, Antrea, Kyverno,
   Gatekeeper incl. its constraints, Crossplane, Karpenter, Kueue, Argo, ...),
   taken from their CRD manifests.

Everything else is treated as namespaced. The namespace is set before
filtering, so `--namespaces` and skip rules see the new value.

References to namespaces inside objects move along:

- `subjects[].namespace` of ServiceAccounts in RoleBindings and ClusterRoleBindings,
- `webhooks[].clientConfig.service.namespace` of Mutating- and
  ValidatingWebhookConfigurations,
- `spec.service.namespace` of APIServices,
- `spec.conversion.webhook.clientConfig.service.namespace` of CRDs,
- the cert-manager annotations `cert-manager.io/inject-ca-from` and
  `inject-ca-from-secret` (`namespace/name`).

`--overwrite-namespace` rewrites a reference if it points to a namespace of a
resource in the input (these resources move, so the reference has to move
too). References to other namespaces, like `kube-system`, stay.
`--add-namespace-if-missing` and `--input-namespace` only fill empty
references (`--input-namespace` those of its input). An empty ServiceAccount
namespace in a RoleBinding means the namespace of the RoleBinding and stays
empty. `kubenorm explain` shows every change.

kubenorm warns on stderr if a `Namespace` object of the input is left behind by
`--overwrite-namespace`, and if a reference points to `default` although no
resource of the input is in `default` (also not after `--input-namespace`): usually the chart was rendered without
`helm template --namespace`, which charts use for references.

Compared to the namespace transformer of kustomize: kubenorm knows cluster-scoped
CRDs (kustomize sets a namespace on a `ClusterIssuer`), does not rename
`Namespace` objects, rewrites webhook service references, and only moves
references that point to moved namespaces (kustomize: subjects named `default`).

## Labels and annotations

`--set-label key=value` and `--set-annotation key=value` (repeatable) set a
label or annotation in `metadata` of every resource, replacing an existing
value. Pod templates and selectors are not changed. The values are set after
the remove rules, so a rule does not remove them. Keys and label values are
checked like the api-server does (not the total size of annotations).

To tell the reader of a resource, also in the cluster, which script
rendered it, use `--rendered-by`. It sets the annotation
`kubenorm.guettli.github.io/rendered-by`, which takes any value, also a
path. `kubenorm diff` shows it under "managed by" for resources on one side
only.

```terminal
helm template ./chart | kubenorm norm - --rendered-by foo/render.sh -o zz_rendered
```

Use it instead of `app.kubernetes.io/managed-by`: label values can't hold a
path, and that label names the tool that manages the resource in the
cluster (Helm adopts resources only if it says `Helm`).

`norm --check` with these flags fails until the files carry the values.
`diff` sets them on both sides, so differences in these keys are hidden.

```terminal
helm template ./chart | kubenorm norm - --set-label team=platform -o zz_rendered
```

## Secrets

Secret values are kept as they are (the files are your own input).
`--redact-secrets` replaces them, also credentials outside of Secrets, and
`--secrets-as-stringdata` makes them readable. `--reject-kinds Secret` makes
a Secret an error, see [Rejected kinds](#rejected-kinds) and
[Secrets](secrets.md).

## pre-commit / prek

Use the kubenorm of your `mise.toml`, so the hook, `render.sh` and CI run the
same version:

```yaml
repos:
  - repo: local
    hooks:
      - id: kubenorm-check
        name: kubenorm norm --check
        entry: mise exec -- kubenorm norm --check
        language: system
        types: [yaml]
        files: ^k8s/static-input/
```

The hook only sees the changed files. YAML files without `metadata`
(kustomization.yaml, CI configs) are ignored, but restrict the hook with
`files:` anyway: helm templates are not valid YAML.

Without mise, use the hook of this repository (`repo:
https://github.com/guettli/kubenorm`, `id: kubenorm-check`). It builds
kubenorm with Go; `prek update` (`pre-commit autoupdate`) sets `rev:` to the
latest release.
