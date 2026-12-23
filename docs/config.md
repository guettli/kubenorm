---
title: Config
nav_order: 6
---

# Config

```yaml
removeFields:
  - id: prod-api                 # optional, names the rule in explain
    group: apps
    kind: Deployment
    namespace: prod-*
    name: api-*
    fields:
      - status
      - metadata.annotations.example\.com/build-id
      - path: spec.replicas        # only remove if the value matches
        value: 1
      - path: metadata.labels      # only remove if empty
        omitempty: true
      - path: spec.ports.targetPort
        omitIfEqualToSibling: port
      - path: spec.completions     # only remove if parallelism is not set
        value: 1
        ifSiblingAbsent: parallelism  # also: ifSiblingPresent
      - path: spec.clusterIP     # remove unless the value is None
        exceptValue: None

skipResources:
  - kind: Event
  - group: apps
    kind: Deployment
    namespace: test-*
    name: debug-*

excludeNamespaces:
  - foo-*

clusterScopedResources:
  - group: example.com
    kind: Cluster*

quantityFields:
  - group: example.com
    kind: Database
    fields:
      - spec.storage.size
      - ...resources.limits.*

setMetadata:                   # set labels/annotations, after removeFields
  - kind: Deployment
    namespace: prod-*
    labels:
      team: platform
    annotations:
      example.com/owner: platform-team

ownerHints:                    # extra "managed by" hints of kubenorm diff
  - label: example.com/team
    text: team {value}         # default: "<key> {value}"
  - annotation: example.com/tool
    value: pulumi              # only if the value matches
    text: pulumi

keepFields:                    # never removed by removeFields or pruning
  - kind: Deployment
    fields:
      - metadata.annotations.configmanagement\.gke\.io/token

rejectKinds:                   # norm fails if one of these is left (kind globs)
  - Secret

helmHooks: fail                # warn (default of norm), fail, drop or keep
```

- Matchers (`group`, `kind`, `namespace`, `name`) are globs; omitted means `*`.
  Resources without `metadata.namespace` (cluster-scoped kinds, but also
  namespaced kinds that miss it) match the namespace `_cluster`.
  `--namespaces` keeps them only if it lists `_cluster` (Namespace objects
  also by their name).
- Field paths use dots; escape literal dots as `\.`. Segments may use `*` / `?`.
  A bare `*` matches every key, also keys containing `/`; other globs do not
  match `/`, so `helm*` does not match `helm.sh/chart`.
  `...` matches any depth (`...labels.helm\.sh/chart`). Lists are walked
  automatically (`webhooks.clientConfig.caBundle`).
- `excludeNamespaces` drops the Namespace object and everything inside.
- `quantityFields` lists fields holding quantities. They are canonicalized
  exactly like the api-server does (`resource.ParseQuantity(v).String()`).
  The common config covers Pod specs of all built-in workloads, PVCs, PVs,
  ResourceQuotas and LimitRanges. Custom resources are only touched if their
  CRD is part of the input or given with `--crds DIR` (fields of type
  `resource.Quantity`, recognized by `x-kubernetes-int-or-string` and the
  quantity pattern) or if you list the fields here: other fields may only look
  like quantities. The CRD-based detection also works with `--no-common-config`.
  With `kubenorm diff`, put the CRDs on both sides (or on none) or use
  `--crds`, which applies to both sides, else the quantities differ.
  `--crds` only reads CRDs and ignores everything else, so it can point at a
  whole rendered tree: `kubenorm norm --check ./plain --crds ./zz_rendered`.
- Defaults of CRD schemas: if the CRD of a custom resource is part of the
  input or given with `--crds`, fields that hold the `default` of the schema
  (of the resource's API version) are removed, like the built-in defaults in
  the common config: the api-server sets them when they are absent. A parent
  is compared after its children lost their defaults, so an object that holds
  only defaults ends up as `{}` (and goes, if that is its default, too). This
  also works with `--no-common-config`. Like quantities, give `kubenorm diff`
  the CRDs on both sides or with `--crds`.
- Empty fields of built-in kinds: the api-server drops a field tagged
  `omitempty` in `k8s.io/api` when it is empty (`""`, `false`, `0`, `{}`,
  `[]`) or, for a pointer field, `null`. kubenorm removes them, too
  (`selector: {}` of a Service, `matchLabels: {}`, `value: ""` of an env
  var, ...), from a table generated from the Go types of `k8s.io/api`. A
  value of the wrong type (`value: 0` in a string field) is kept: the
  api-server rejects it. Fields that the table does not know are unknown
  fields, see below. This is no config rule and works with
  `--no-common-config`.
- Unknown fields: the api-server drops a field that the type of the
  resource does not have, so kubenorm removes it and fails (with
  `--allow-unknown-fields` it warns and keeps it), see
  [kubenorm norm](norm.md). Known are the fields of the built-in kinds and
  of custom resources whose CRD is known. `keepFields` keeps an unknown
  field, and an unknown field that a `removeFields` rule removes or
  leaves empty (`{a: null}`) is no error.
- Pruning by CRD schemas: if the CRD of a custom resource is part of the
  input or given with `--crds`, kubenorm prunes the resource like the
  api-server does (its structural pruning): fields the schema (of the
  resource's API version) does not know are removed, unless
  `x-kubernetes-preserve-unknown-fields` or `additionalProperties` allows
  them, and `null` in fields that are not `nullable` is removed (or becomes
  the `default`, if there is one). A removed unknown field is an error
  (see above). CRDs with `preserveUnknownFields: true` (legacy) and
  `apiextensions.k8s.io/v1beta1` CRDs are not pruned, like in the
  cluster.
- `setMetadata` sets labels and annotations in `metadata` of the matching
  resources (pod templates are not changed), after `removeFields`. If
  several rules set a key, the later one wins (common config, then the
  config files in order); `--set-label`, `--set-annotation` and
  `--rendered-by` are applied last and win. A key without a value is an
  error, write `''` for an empty value. Put the rule in `.kubenorm.yaml`
  instead of repeating flags in render scripts.
- `ownerHints` adds hints to the "managed by" list of `kubenorm diff` for
  resources that carry a label or annotation, for tools kubenorm does not
  know. `{value}` in `text` is the value of the key (shortened after 100
  characters). Hints are read from the input before normalization, so keys
  set by `setMetadata` or `--set-label` do not trigger them.
- `keepFields` protects fields from all `removeFields` rules, also from
  those of the common config and the defaults read from CRDs, and from the
  pruning like the api-server (see above). Use it to
  keep a single field instead of disabling the whole common config, for
  example the commit of Config Sync in a cluster dump. Matchers and paths
  work like in `removeFields`, but only plain paths (no `value`, `omitempty`
  or other conditions). A path keeps exactly the field it names: `spec.template.spec.containers` keeps the list, but
  not the defaults inside it, use `...containers.*` for that. If a rule
  removes a parent (`status`), the kept child stays in it
  (`status.observedGeneration`). `kubenorm explain` does not list kept
  fields. `--keep-field PATH` (repeatable) does the same for all resources
  without a config file. Other steps still apply: quantities are
  canonicalized, and `managedFields` need `--keep-managed-fields`.
- `id` (optional, in `removeFields`, `skipResources`, `quantityFields` and
  `setMetadata`) names the rule in `kubenorm explain` (and, for
  `skipResources`, in the skip summary of `kubenorm diff`):
  `removeFields[prod-api] in <config file>` instead of
  `removeFields[1] in <config file>`, which changes when you add a rule
  before it. Lowercase letters, digits and `-`, starting with a letter,
  unique within the section of the file. Every rule of the common config has
  one.
- `rejectKinds` lists kind globs (like `--kind`): `norm` (also with
  `--check`) fails if a resource of such a kind is left after the filters,
  see [Rejected kinds](norm.md#rejected-kinds); `diff` and `explain` only
  report it. The lists of all config files and `--reject-kinds` add up.
- `helmHooks` sets what happens to Helm hooks (annotation `helm.sh/hook`):
  `warn`, `fail`, `drop` or `keep`, see [Helm hooks](norm.md#helm-hooks).
  The last config file that sets it wins; `--helm-hooks` overrides it.
  `fail` fails only `norm`; `diff` and `explain` report the hooks, see
  [Rejected resources in diff and explain](norm.md#rejected-resources-in-diff-and-explain).
  Unlike `--helm-hooks=drop`, `helmHooks: drop` is a rule like
  `skipResources`: `--check` fails for a hook.
- The config is parsed strictly; unknown keys are an error.

`--config FILE` (repeatable) adds your rules to the common config,
`--no-common-config` disables the embedded one.

A `.kubenorm.yaml` in the current directory or a parent directory is loaded
automatically, before the `--config` files. Only the nearest one is loaded.
The search stops at the root of the git repository (the directory with
`.git`) or at your home directory; outside of both it goes up to `/`.
Disable this with `--no-config-discovery`.
