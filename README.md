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

Before and after `kubenorm norm`, shortened:

```diff
 apiVersion: apps/v1
 kind: Deployment
 metadata:
   labels:
     app: web
-    helm.sh/chart: web-1.2.3
-  creationTimestamp: "2026-01-01T00:00:00Z"
   name: web
   namespace: demo
 spec:
   replicas: 2
-  revisionHistoryLimit: 10
   template:
     spec:
       containers:
-      - name: web
-        image: nginx:1.27
-        imagePullPolicy: IfNotPresent
+      - image: nginx:1.27
+        name: web
         resources:
           limits:
-            cpu: 1000m
-            memory: 1024Mi
+            cpu: "1"
+            memory: 1Gi
-status:
-  replicas: 2
```

**Documentation: <https://guettli.github.io/kubenorm/>**, including
related tools like [dumpall](https://github.com/guettli/dumpall).

## Install

```terminal
mise use --pin github:guettli/kubenorm@latest
```

Or download a binary from the
[releases](https://github.com/guettli/kubenorm/releases).
