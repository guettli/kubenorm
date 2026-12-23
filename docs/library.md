---
title: Go library
nav_order: 8
---

# Go library

The normalization is a Go package, used by [dumpall](https://github.com/guettli/dumpall)
as well:

```go
import "github.com/guettli/kubenorm/normalize"

cfg, _ := normalize.LoadConfig(true, "my-rules.yaml") // common config + own rules
opts := &normalize.Options{Config: cfg, SkipOwned: true}
resources, _ := normalize.ReadPaths([]string{"./manifests"}, os.Stdin)
resources, _ = opts.Process(resources)
rendered, _ := normalize.Render(resources)
_ = rendered.WriteDir("out")
```

Patches, like `kubenorm norm --patches`: `ReadPatches` reads them (with
`${NAME}` replaced by the lookup function), `Options.Patches` applies them
in `Process`, after the namespace options and before normalization. A
patch document is a merge patch or, with a `$jsonPatch` list, JSON 6902
operations, see [Patches](norm.md#patches---patches).

```go
patches, err := normalize.ReadPatches([]string{"./patches"}, []string{"./manifests"}, os.LookupEnv)
if err != nil {
	return err
}
opts.Patches = patches
```

`Options.RejectKinds` (and `rejectKinds` of the config) makes `Process`
fail with `ErrRejectedKind` for a kept resource of such a kind (and
`ErrRejectedSecret` if a Secret is among them); `Options.HelmHooks`
(`HelmHooksKeep`, `HelmHooksWarn`, `HelmHooksFail`, `HelmHooksDrop`; the
zero value uses `helmHooks` of the config, else `HelmHooksKeep`) handles
Helm hooks like `--helm-hooks`. With `Options.RejectedAsWarnings` (like
`kubenorm diff`) they are warnings instead. `Explain` does not fail for
them, it sets `Explanation.Rejected`.

## Pod selectors

The package `podselector` finds the label selectors of pod affinity, pod
anti-affinity and topology spread constraints in a pod spec, the ones
`kubenorm norm` checks against the pods of its input. It has no other
dependency than apimachinery; [konmon](https://github.com/guettli/konmon)
uses it to check them against the pods of a cluster.

```go
import "github.com/guettli/kubenorm/podselector"

if t, ok := podselector.TemplateOf(obj); ok { // a Pod, a built-in workload or an Argo Rollout
	for _, s := range podselector.SelectorsOf(t.Spec, t.Path+".spec", t.Namespace) {
		fmt.Println(s.Path, s.Selector) // match s.Selector against pod labels
	}
}
```

`SelectorsOf` returns the selectors of pods in the pod's own namespace.
`AllSelectorsOf` also returns the ones of terms with `namespaces` or a
`namespaceSelector`; `s.InNamespace(ns, nsLabels)` tells whether such a
selector selects pods in a namespace with these labels.

## Why not kyaml?

kubenorm reads and writes YAML like kubectl (`sigs.k8s.io/yaml` and
apimachinery), not with [kyaml](https://pkg.go.dev/sigs.k8s.io/kustomize/kyaml)
from kustomize/kpt. The two libraries have different goals:

- kyaml edits files that humans maintain. It keeps comments, key order and
  style, so that a tool changes as little as possible. Its formatter
  (`kio/filters.FormatFilter`) only reorders keys, and does not remove defaults,
  server fields or tool noise.
- kubenorm brings every input into one canonical form: two inputs with the same
  meaning must become byte-identical.

Using kubectl's libraries gives:

- output byte-identical to `kubectl get -o yaml` (keys sorted, lists not indented),
- the same parsing as kubectl and the api-server: YAML 1.1 (`image: y` becomes
  `true`, as kubectl would send it), integers as int64,
- fewer dependencies, and a single object model (`map[string]any`).

The trade-off: comments are lost. This is fine for rendered manifests, but it
means kubenorm does not rewrite hand-written files in place: `norm --check`
(and `norm --normalized-dir` while rendering) reports, `norm -o` writes a
new tree.
