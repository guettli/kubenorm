---
title: kubenorm norm
nav_order: 3
---

# `kubenorm norm`

Reads files, directories (recursive, `*.yaml` / `*.yml`) and stdin (`-`), in
any combination.

YAML is read with YAML 1.1 semantics, like kubectl: unquoted `y`, `n`, `yes`,
`no`, `on`, `off`, `true` and `false` are booleans. `apiVersion`, `kind`,
`metadata.name`, `metadata.namespace`, `metadata.generateName` and the values
of labels and annotations must be strings, so a value like `namespace: n` or
`enabled: on` is an error naming the document and the field (quote it), as it
is for kubectl and the api-server. Without this, `namespace: n` would silently
make a resource cluster-scoped. Documents with neither `kind` nor
`apiVersion` are not checked.

```terminal
# helm output -> normalized tree, one file per resource
helm template my-release ./chart | kubenorm norm --clean-out-dir -o zz_rendered/my-release -

# helm output plus hand-written manifests (static-input/ is read recursively)
helm template my-release ./chart | kubenorm norm --clean-out-dir -o zz_rendered/my-release - static-input/

# normalize to stdout (one multi-document stream, sorted)
kubenorm norm ./manifests

# CI guard: exit 1 and show a diff if hand-written manifests are not normalized
kubenorm norm ./k8s/plain --check
```

`--check` ignores comments, key order, file layout and empty
`labels`/`annotations` maps: it only fails if normalization would change the
content or drop a resource (for example a Pod, which the common config
skips). Resources outside `--namespaces`, `--kind`, `--exclude-kinds` or
`--name-regex` are not checked.

## Variables (`--envsubst`)

Files and directories given with `--envsubst` are read like the other
inputs, but `${NAME}` is replaced with the environment variable `NAME` first
(with [simplesub](https://github.com/guettli/simplesub)).
`subst/common/configmap.yaml`:

<!-- gendocs: file subst/common/configmap.yaml -->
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
CLUSTER=prod kubenorm norm plain/ --envsubst subst/common -o zz_rendered/prod
```

To stdout, without `-o`:

<!-- gendocs: session CLUSTER=prod kubenorm norm --envsubst subst/common -->
```text
$ CLUSTER=prod kubenorm norm --envsubst subst/common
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
read both as an argument and via `--envsubst`, so keep `subst/` outside the
directories you pass as arguments. `--envsubst` can't be combined with
`--check`. To check the placeholders only, without writing anything:

```terminal
CLUSTER=prod kubenorm norm --envsubst subst/common >/dev/null
```

The output depends on the environment, so render in CI with the same
variables. Don't put secrets in variables: they end up in `zz_rendered/`.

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

## Namespaces of rendered charts

Some charts rely on `helm --namespace` and do not set `metadata.namespace`.
`--add-namespace-if-missing NS` sets it on every namespaced resource without a
namespace, `--overwrite-namespace NS` sets it on all namespaced resources.

```terminal
helm template liqo liqo/liqo --namespace liqo | kubenorm norm - --add-namespace-if-missing liqo -o out/
```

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
`--add-namespace-if-missing` only fills empty references. An empty ServiceAccount
namespace in a RoleBinding means the namespace of the RoleBinding and stays
empty. `kubenorm explain` shows every change.

kubenorm warns on stderr if a `Namespace` object of the input is left behind by
`--overwrite-namespace`, and if a reference points to `default` although no
resource of the input is in `default`: usually the chart was rendered without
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

Secret values are kept as they are (the files are your own input). Use
`--redact-secrets` to replace them with a marker, or `--secrets-as-stringdata`
to decode `data` into readable `stringData`. `--redact-secrets` also removes
the annotations of Secrets that hold a copy of the values, whatever the
config: `kubectl.kubernetes.io/last-applied-configuration` (kubectl apply),
`objectset.rio.cattle.io/applied` (Fleet, Rancher) and `kapp.k14s.io/original`
(kapp). It also redacts `release` of Helm release ConfigMaps (labels
`owner=helm` and `name` with `HELM_DRIVER=configmap`, or `OWNER=TILLER` and
`NAME` of Helm 2), and drops the same annotations there: the release contains
the rendered manifests, Secrets included, gzipped. The common config skips the
Helm 3 release Secrets and ConfigMaps (`sh.helm.release.v1.*`) anyway.

`--redact-secrets` also redacts credentials outside of Secrets, and then drops
the same annotations of that object:

- the API tokens of Rancher (`management.cattle.io`): `token` of `Token` and
  `SamlToken` (plain text while the Rancher feature token-hashing is off), and
  the token in the status of `ClusterRegistrationToken` (also in its commands
  and manifest URL)
- literal values of `{name, value}` items with a credential name: `env` of
  containers in any Pod spec or template, and lists like `agentEnvVars` of
  Rancher. A credential name ends in `TOKEN`, `PASSWORD`, `SECRET`, `PASS`,
  `APIKEY`, `PASSPHRASE` or `API_KEY`, `ACCESS_KEY`, `PRIVATE_KEY`,
  `SECRET_KEY` (`API_TOKEN`, `DB_PASSWORD`, `AWS_SECRET_ACCESS_KEY`), not
  in another word (`TOKEN_FILE`, `SECRET_NAME`, `PASSWORD_MIN_LENGTH`).
  camelCase names count too (`dbPassword`). References (`$(VAR)`, `${VAR}`),
  paths, booleans and numbers stay: an all-digit password is not redacted.
- command line flags with such a name in any string (`--password=...`,
  `--clientSecret=...`), and as two arguments (`["--password", "..."]`)
- credentials with an unmistakable format, in any string (a config file in a
  ConfigMap, the args of a container): private keys (PEM, PGP, and
  base64-encoded PEM like `client-key-data`; certificates stay), JWTs,
  GitHub, GitLab and Slack tokens, Slack webhooks, AWS access key IDs,
  Rancher API and kubeconfig tokens, and the password of a URL
  (`scheme://user:PASSWORD@host`, also with an empty user; not a `${VAR}`
  placeholder)

`norm --check --redact-secrets` redacts the input side of its diff too, and
reports a file with such values as not normalized.

This finds what can be found without guessing. A password in a config file
under a name of its own stays: put it in a Secret.
`explain` shows the removed values as `(hidden)`. Values that are not printable
text (binary data, control characters other than newline, tab and carriage
return, or invisible characters like a non-breaking space, zero-width joiner or
BOM) stay base64-encoded in `data`. Existing `stringData` is folded in first,
so the result does not depend on how the input split the keys.

SOPS-encrypted documents (a top-level `sops` map with a `mac`) are skipped
with a note on stderr: re-encoding would reorder keys and break the SOPS MAC.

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
        files: ^k8s/plain/
```

The hook only sees the changed files. YAML files without `metadata`
(kustomization.yaml, CI configs) are ignored, but restrict the hook with
`files:` anyway: helm templates are not valid YAML.

Without mise, use the hook of this repository (`repo:
https://github.com/guettli/kubenorm`, `id: kubenorm-check`). It builds
kubenorm with Go; `prek update` (`pre-commit autoupdate`) sets `rev:` to the
latest release.
