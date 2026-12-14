# kubenorm: normalize Kubernetes YAML for clean diffs

`kubenorm` normalizes Kubernetes manifests on disk so that two YAML
representations of the same desired state become byte-identical: it removes
server-managed fields, default values and tool noise, writes quantities in
canonical form, sorts keys, and writes every resource to its own stable path
(`NAMESPACE/[GROUP_]KIND/NAME.yaml`). It never connects to a cluster.

It is made for the
[Rendered Manifests Pattern](https://guettli.github.io/kubenorm/rmp.html):
render Helm charts, kustomize overlays and plain manifests, normalize the
result, commit it, and review the real change in every pull request.

```terminal
helm template my-release ./chart | kubenorm norm - --clean-out-dir -o zz_rendered
kubenorm diff ../main/zz_rendered zz_rendered
```

**Documentation: <https://guettli.github.io/kubenorm/>**

## Install

```terminal
mise use --pin github:guettli/kubenorm@latest
```

Or download a binary from the
[releases](https://github.com/guettli/kubenorm/releases).

## Related

- [dumpall](https://github.com/guettli/dumpall) Dump all resources of a cluster into the same layout.
- [konmon](https://github.com/guettli/konmon) Kubernetes Condition Monitor: watch all resources, keep a history in SQLite, alert via Alertmanager.
- [korphan](https://github.com/guettli/korphan) Find orphaned Kubernetes resources.
