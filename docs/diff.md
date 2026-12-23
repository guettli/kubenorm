---
title: kubenorm diff and explain
nav_order: 5
---

# `kubenorm diff` and `kubenorm explain`

## `kubenorm diff`

Normalizes both sides with the same options and prints a unified diff.
Resources are paired by identity, not by file name, so differently organized
trees, single files and streams can be compared. Each side may contain a
resource only once (identical copies are fine): compare one cluster at a
time. The `---`/`+++` headers name the files a changed resource was read
from (`<file>/<path>` for stdin or a file with several resources). Files
are named with `/` on every OS, also on Windows, like `git apply` and
`patch` expect; so are the files in the lines below and in the JSON output.

A resource that exists on one side only is reported with one line instead
of its whole content. It names the file the resource was read from (plus
its path if the file holds several resources, like `stdin
(demo/ConfigMap/extra.yaml)`) and the tools that seem to manage it, read
from labels, annotations, ownerReferences and managedFields before
normalization removes them. The side (`old` or `new`) is the argument the
resource was found in. Here `current/` is a cluster dump and
`zz_rendered/` the desired state:

<!-- gendocs: session kubenorm diff current zz_rendered -->
```text
$ kubenorm diff current zz_rendered
Only in new: zz_rendered/demo/ConfigMap/added.yaml
Only in old: current/demo/ConfigMap/legacy.yaml managed by: kubectl apply
--- current/demo/apps_Deployment/web.yaml
+++ zz_rendered/demo/apps_Deployment/web.yaml
@@ -6,7 +6,7 @@
   name: web
   namespace: demo
 spec:
-  replicas: 2
+  replicas: 3
   selector:
     matchLabels:
       app: web
@@ -16,5 +16,5 @@
         app: web
     spec:
       containers:
-      - image: nginx:1.27
+      - image: nginx:1.28
         name: web
Skipped resources  old  new
  skipResources[pods] in common config
    Pod              1    0
```

The summary at the end goes to stderr, see
[skipped resources](#skipped-resources) below.

Known tools: Helm, Argo CD, Flux, Fleet and other Wrangler objectsets,
Rancher, kapp, `kubectl apply`, `--rendered-by`, Config Sync, kpt/cli-utils
inventories, OLM, cert-manager, Kyverno generate rules, Crossplane, Gardener,
the Kubernetes addon-manager, Kluctl, and the copies of Reflector, kubed
(config-syncer) and kubernetes-replicator. A copy is named first: it carries
the labels and annotations of its source, so the hints after it may describe
the source. Add your own tools with `ownerHints` (see [Config](config.md)).

A namespace that exists on one side only (neither its Namespace object nor
any resource in it is on the other side) gets one line for all its
resources, with the tools that seem to manage them:

```text
Only in new: namespace team (12 resources) managed by: helm release team/web
```

A namespace with a single resource, and every resource with `--full`, is
reported per resource as above.

Use `--full` to see the content as a diff from or to `/dev/null`. It labels
every resource with `a/<normalized path>` and `b/<normalized path>`, like
git, in the format of `git apply` and `patch -p1`. The header comment of a
file at the place where `norm -o` writes it is part of the diff, so the
patch applies to a tree written by `norm -o`. Apply it in the old
directory:

```terminal
kubenorm diff --full ../main/zz_rendered zz_rendered > changes.diff
patch -p1 -d ../main/zz_rendered < changes.diff   # or: cd ../main/zz_rendered && git apply ...
```

Whether a resource differs is decided without the header, so the files of
unchanged resources keep their old header (for example an older kubenorm
version).

```terminal
# What does this PR really change?
git worktree add ../main main
kubenorm diff ../main/zz_rendered zz_rendered

# Compare a cluster dump (from dumpall) with the desired state
dumpall --read-resource-names-from zz_rendered --clean-out-dir --ignore-config-use-common -o current
kubenorm diff current zz_rendered
```

A dump also contains what controllers and operators create from the desired
state (ReplicaSets, the RoleBindings of a Strimzi Kafka, ...).
`--skip-owned` drops them: every resource with an ownerReference, controlling
or not (a rendered manifest cannot contain one: it needs the owner's uid),
and the objects that Kubernetes autogenerates (default ServiceAccount,
`kube-root-ca.crt`, RBAC bootstrap objects, ...). A few controllers add an
ownerReference to objects you wrote: Cluster API to the ConfigMaps and
Secrets of a ClusterResourceSet and to the templates of a ClusterClass.
`kubenorm explain --skip-owned` shows why a resource is dropped.

For colors, write both sides with `norm -o` and use git:
`git diff --no-index old/ new/`.

Exit codes: `0` no differences, `1` differences, `2` error.

### Only some namespaces

`-n`/`--namespaces` (also for `norm`) takes a comma-separated list of
namespace names and globs. `_cluster` selects the cluster-scoped resources,
including all Namespace objects, like the `_cluster/` directory of `norm -o`.
A Namespace object is also selected by its own name. Globs match `_cluster`
too, so `*` keeps everything:

```terminal
kubenorm diff -n 'demo,team-*,_cluster' current zz_rendered
```

An entry that matches no resource of the input (on neither side) prints a
warning, so a misspelled namespace does not look like "no differences".
Entries that are not a valid namespace name, glob or `_cluster` are an
error.

`--exclude-namespaces` (also for `norm`, including `--check`, and `explain`)
does the opposite: it drops the namespaces of a comma-separated list of
names and globs, the Namespace object and everything inside, like
`excludeNamespaces` in a [config](config.md):

```terminal
kubenorm diff --exclude-namespaces 'kube-*,cattle-*' current zz_rendered
```

### Output formats

`--output json` writes the differences for scripts:
`{"version": 1, "resources": [...]}` with, per resource, its normalized
`path`, `status` (`added`, `deleted`, `modified`), `old` and `new` (left out
for the side without the resource) with the `file` (`-` for stdin) and
`managedBy`, and the unified `diff` (for added and deleted resources only
with `--full`; labeled like the text output, with `--full` including the
file header comments), plus the counts of skipped resources in `skipped`
(see below). The text format may change between releases; the JSON fields
stay within a `version`. The values of `managedBy` are for humans and may
change.

`--output stat` writes a summary, like `git diff --stat`: one line per
differing resource with its status (`A`dded, `D`eleted, `M`odified), the
normalized path and the number of changed lines, then a total. A
namespace that exists on one side only is one line, `A namespace team (12
resources)`, like in the text output:

<!-- gendocs: session kubenorm diff --output stat --no-skip-summary current zz_rendered -->
```text
$ kubenorm diff --output stat --no-skip-summary current zz_rendered
 A demo/ConfigMap/added.yaml     | 7 +++++++
 D demo/ConfigMap/legacy.yaml    | 7 -------
 M demo/apps_Deployment/web.yaml | 4 ++--
 3 resources changed (1 added, 1 deleted, 1 modified), 9 insertions(+), 9 deletions(-)
```

The files and managers of the resources are in the text and JSON output.
Like the text format, the stat format may change between releases.

### Skipped resources

If filters dropped resources, a summary on stderr counts them per reason and
kind, for the old and the new side. Reasons are the skip rules of the
config, `--skip-name-glob`, `--skip-owned`, `--namespaces`, `--kind`,
`--exclude-kinds`, `--name-regex`, `excludeNamespaces`, `--helm-hooks=drop`
(or `helmHooks: drop in <config file>`) and SOPS-encrypted files (kind
`(encrypted)`); `kubenorm explain` names them per resource:

```text
Skipped resources                          old  new
  --skip-owned: has ownerReference
    RoleBinding.rbac.authorization.k8s.io   12    0
  skipResources[pods] in common config
    Pod                                     85    0
```

The JSON output has the same counts in `skipped` (left out if nothing was
skipped): `[{"reason": ..., "kind": ..., "old": 12, "new": 0}, ...]`. Like
`managedBy`, the `reason` texts are for humans and may change.
`--no-skip-summary` hides the summary on stderr; `skipped` stays in the JSON.

### Rejected resources and Helm hooks

`diff` never fails because of `--reject-kinds`, `rejectKinds`,
`--helm-hooks=fail` or `helmHooks: fail`: it writes one warning per such
resource instead, `Warning: rejected: <path> (<rule>)`, once even if both
sides have it, and exits as without them. Helm hooks are kept silently
unless `--helm-hooks` or `helmHooks` of the config says otherwise. See
[Rejected resources in diff and explain](norm.md#rejected-resources-in-diff-and-explain).

## `kubenorm explain`

Shows, per resource, every change and the rule that made it, or why the
resource is dropped. A rule is named by its section and its `id`, or by its
position if it has no id (see [Config](config.md)); `kubenorm
show-common-config` shows the rules of the common config. Useful when
writing your own config: to turn a path of
the output into a field path, drop list indexes and write quoted keys with
escaped dots (`containers[0].image` -> `containers.image`,
`labels["helm.sh/chart"]` -> `labels.helm\.sh/chart`).

Items of lists like `containers` or `env` are paired by their name, so an
added or removed item is one line, and a new order of the items is
reported as `(order)`. `kubenorm explain --patches DIR` also shows the
changes of [patches](norm.md#patches---patches), see there for an example.
`explain` reads its inputs like `norm`, including `--static-dir`,
`--envsubst-dir` and `--template-dir` (since v1.90.0).

<!-- gendocs: session kubenorm explain manifests.yaml -->
```text
$ kubenorm explain manifests.yaml
demo/apps_Deployment/web.yaml (from manifests.yaml)
  ~ spec.template.spec.containers[0].resources.limits.cpu: "1000m" -> "1"  [quantityFields[apps-pod-template] in common config: ...*ontainers.resources.limits.*]
  - metadata.uid: "1234"  [removeFields[server-metadata] in common config: metadata.uid]
  - spec.progressDeadlineSeconds: 600  [removeFields[deployment-defaults] in common config: spec.progressDeadlineSeconds]
demo/Pod/debug.yaml (from manifests.yaml)
  dropped: skipResources[pods] in common config
```
