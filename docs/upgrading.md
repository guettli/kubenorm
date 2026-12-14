---
title: Upgrading
nav_order: 8
---

# Upgrading

Every merge to main is a release, and a release may change the normalized
output: the common config learns new defaults and tool noise. Re-render in
the pull request that updates kubenorm, so the update and its effect on
`zz_rendered/` are reviewed together. The header of every written file
names the kubenorm version, so a re-render touches every file once.

The release notes list the pull requests that change the normalized output
in their own section, "Changes of the normalized output" (label
`output-change`, required by CI when the output of a golden test changes).
Renovate shows these notes in its pull request.

The texts of `kubenorm explain` and of the skip summary of `kubenorm diff`
are for humans and may change in any release. Since v1.69.0 they name the
rules of the common config by id (`skipResources[pods]`) instead of by
position (`skipResources[3]`). Scripts should use `diff --output json`.

Breaking changes of the CLI or of the Go package `normalize` need a new
major version.

## Earlier output changes

Releases before the release notes had this section, since v1.0.0:

| Release | Change |
| --- | --- |
| v1.60.0 | `norm` writes identical duplicates once instead of failing. |
| v1.59.0 | Non-string `apiVersion`, `kind`, `metadata.name`, `metadata.namespace`, labels and annotations are an error (`namespace: n` is a boolean in YAML 1.1). |
| v1.58.0 | `--redact-secrets` redacts the release of Helm release ConfigMaps. |
| v1.57.0 | `--redact-secrets` redacts credentials outside of Secrets (env, flags, tokens, private keys). |
| v1.55.0 | `--redact-secrets` drops the copies in Fleet and kapp annotations. |
| v1.53.0 | `--skip-owned` drops resources with any ownerReference, controlling or not. |
| v1.52.0 | Fleet/Wrangler tracking labels and annotations are removed. |
| v1.46.0 | `--secrets-as-stringdata` keeps values that are not printable text in `data`. |
| v1.42.0 | The namespace label `liqo.io/scheduling-enabled` is removed. |
| v1.39.0 | Metadata that controllers write at runtime is removed. |
| v1.37.0 | Defaults of CRD schemas are removed from custom resources. |
| v1.36.0 | Sync and copy bookkeeping of GitOps and replication tools is removed. |
| v1.35.0 | Job defaults that depend on other fields (`completions`, `parallelism`) are removed. |
| v1.33.0 | More api-server defaults and empty values are removed. |
| v1.29.0 | Restart timestamps in the content of custom resources stay. |
| v1.22.0 | The annotation `cattle.io/timestamp` is removed. |
| v1.20.0 | Empty optional strings in pod templates are removed. |
| v1.11.0 | Tracking labels and annotations of GitOps tools are removed. |
| v1.3.0 | More kinds are known as cluster-scoped, which changes their path and namespace handling. |
