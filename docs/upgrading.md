---
title: Upgrading
nav_order: 9
---

# Upgrading

Every merge to main is a release, and a release may change the normalized
output: the common config learns new defaults and tool noise. Re-render in
the pull request that updates kubenorm, so the update and its effect on
`zz_rendered/` are reviewed together. The header of every written file
names the kubenorm version, so a re-render touches every file once;
with `--version-header=once` (since v1.95.0) only `_kubenorm.yaml` changes,
see [Version header](norm.md#version-header).

The release notes list the pull requests that change the normalized output
in their own section, "Changes of the normalized output" (label
`output-change`, required by CI when the output of a golden test changes).
Renovate shows these notes in its pull request.

The texts of `kubenorm explain` and of the skip summary of `kubenorm diff`
are for humans and may change in any release. Since v1.69.0 they name the
rules of the common config by id (`skipResources[pods]`) instead of by
position (`skipResources[3]`). Scripts should use `diff --output json`.

## Compatibility

Removing or changing a command, a flag or an exported identifier of the Go
packages `normalize` and `podselector` needs a new major version. Until
then a renamed flag keeps working under its old name and prints a warning
(see [deprecated flags](#deprecated-flags)), and the API of the packages
only grows (CI checks this with `gorelease` on the module).

A stricter check is not a breaking change in this sense: a check that
turns silently wrong output into an error may come with a minor release.
If kubenorm fails after an update where the previous release passed, the
input or the call had a problem that the old release let through, for example a typo
that the api-server would silently drop. Every such release is listed in
[Stricter checks](#stricter-checks), with the way to get the old behavior
where there is one.

## Stricter checks

| Release | Change |
| --- | --- |
| v1.95.0 | `norm` fails with exit code 2, and writes nothing, if no resource is left after the filters, with `-o` and on stdout (#107). Before, it wrote an empty result, and `--clean-out-dir` replaced the tree with an empty one, which Flux prune turns into deleting everything the directory deployed. Use `--allow-empty` if the result may be empty, for example a call per namespace whose static input holds only comments or a `.gitkeep`, or a `--kind CustomResourceDefinition` call for a cluster without CRDs. `--check`, `diff` and `explain` are not affected. |
| v1.94.0 | On Windows, a pipe with content as stdin without `-` among the inputs is an error, like on Linux and macOS since v1.88.0 (#106). Before, only a file as stdin was checked on Windows. Pass `-`, or redirect stdin from `NUL` (`<NUL` in cmd, `</dev/null` in Git Bash). |
| v1.94.0 | On Windows, a template name that starts with `/`, like `/x` in an `include`, `extends` or `import` tag, is an error, like on Linux and macOS: the name is absolute, outside of the template directory (#106). Before, it read `x` next to the including template. Write the name relative to the including template. |
| v1.93.0 | A plain integer that does not fit in an int64, like `123456789012345678901234567890` or `0xFFFFFFFFFFFFFFFF`, is an error that names the line (#104). Before, it silently became a float64 (`1.2345678901234568e+29`). Quote it to keep it as a string. Decimals and exponents are float64 for kubectl too and are accepted as before. |
| v1.93.0 | `norm --clean-out-dir -o PATH` fails if `PATH` is a file, a symlink (also written `PATH/`), or the working directory or one of its parents (#104). Before, a file named `*.yaml`, like `values.yaml`, was replaced by a directory, and an absolute path to the working directory (`-o "$PWD"`) replaced it; `-o .` already failed. |
| v1.93.0 | A `List` whose `items` is not a list, like `items: null`, is an error that says so (#104). Before, it depended on `metadata`: without it, the document was dropped silently; with a `metadata.name`, it was written as a resource of kind `List`; with other metadata, it failed with "metadata.name is missing". Write `items: []` for an empty List. |
| v1.90.0 | `explain`, `diff`, `duplicates` and `api-versions` fail like `norm` (since v1.88.0) if stdin has content but `-` is not among the inputs, instead of silently ignoring stdin (#101). Pass `-`, or redirect stdin from `/dev/null` (`kubenorm diff a b </dev/null`), see below. |
| v1.88.0 | `norm` fails if stdin has content but `-` is not among the inputs (#99), instead of silently ignoring stdin. Pass `-` to read it. Where stdin has unrelated content, redirect it from `/dev/null`, see below. |
| v1.86.0 | `--template` renders only `*.yaml.j2` and `*.yml.j2` (#97): a plain `*.yaml` or `*.yml` file in a template directory, or a template file without that suffix, is an error. Rename the template to `*.yaml.j2`, or read a plain manifest with `--static-dir`. |
| v1.82.0 | A field that the type of a resource does not have is an error, in built-in kinds and in custom resources whose CRD is known (#93). Before, the field was silently removed or kept. Fix the typo, remove the field with a `removeFields` rule, or use `--allow-unknown-fields`, which warns and keeps the field. |
| v1.76.0 | A selector of a pod affinity, pod anti-affinity or topology spread constraint that matches no pod of the input in its namespace is an error (#87). Warn only with `--allow-unmatched-pod-selectors`. |
| v1.75.0 | Invalid label keys and values are an error (#86). |
| v1.59.0 | Non-string `apiVersion`, `kind`, `metadata.name`, `metadata.namespace`, `metadata.generateName`, labels and annotations are an error (#69, also in [Earlier output changes](#earlier-output-changes)). Quote the value. |
| v1.49.0 | Reverts v1.48.0 (#58), which let `norm -o DIR` write into an existing `DIR`: as before v1.48.0, an existing `DIR` is an error (#59). Use `--allow-existing-out-dir` or `--clean-out-dir`. |

Since v1.94.0 (#106), a symlink to a directory below a relative input
directory, like `in/alias -> real` read with `--static-dir in`, is skipped
with a warning (`skipped in/alias: it is the directory ..., which is read
already as in/real`), on every OS. In v1.93.0 such a link was read a second
time without a warning, and its resources were deduplicated; with an
absolute input path it was skipped already. The output is the same, there
is a new warning on stderr.

Since v1.93.0 (#104), two changes can change the output:

- Symlinks to directories below an input directory are followed. Before,
  they were skipped silently, and so were their manifests. A directory that
  is read already in the same input (a loop like `self -> .`, or a second
  link to one directory) is skipped with a warning, and so is a link to the
  input directory or one of its parents (`up -> ..`, `root -> /`) and a temporary
  directory `.NAME.kubenorm-*` that an interrupted `norm --clean-out-dir`
  left behind: delete it.
- A custom resource of a kind that ends with `List`, with a field `items`
  and a `metadata.name`, is written as a resource. Before, it was read like
  a `List`: its items were written instead. `apiVersion: v1, kind: List`
  is always a `List`, like for kubectl.

Since v1.88.0, a `norm` call without `-` (and since v1.90.0 a call of
`explain`, `diff`, `duplicates` or `api-versions`) fails in a `while read` loop as
long as lines are left to read (every iteration but the last): it inherits
the stdin of the loop. Redirect its stdin from `/dev/null`:

```bash
while read -r cluster; do
  kubenorm norm --static-dir "clusters/$cluster" --clean-out-dir -o "zz_rendered/$cluster" </dev/null
done <clusters.txt
```

The same applies to a script that is itself called with a pipe or a file
as stdin.

Since v1.96.0, `norm`, `explain`, `duplicates` and `api-versions` without
any input read stdin if it is a file with content
(`kubenorm norm -o out < all.yaml`), where they failed with "requires at
least 1 arg" before. A pipe is never read without `-`, so with a pipe (also
in a `while read` loop), an empty file, `/dev/null` or a terminal they
still fail. A call with an input, like the one in the loop above, is not
affected.

## New warnings

Since v1.92.0, `norm` writes one warning per Helm hook (a resource with the
annotation `helm.sh/hook`) to stderr, plus one hint, because Flux and
`kubectl apply` apply hooks like normal resources. The output and the exit
code do not change; `diff` and `explain` do not warn by default.
`--helm-hooks=keep` (or `helmHooks: keep` in `.kubenorm.yaml`, right for
Argo CD) silences it, see [Helm hooks](norm.md#helm-hooks).

## Deprecated flags

The old names still work, print a warning and will be removed with the
next major version:

| Old | New | Since |
| --- | --- | --- |
| `norm --remove-out-dir`, `-r` | `--clean-out-dir` | v1.19.0 |
| `norm --envsubst` | `--envsubst-dir` | v1.87.0 |
| `norm --template` | `--template-dir` | v1.87.0 |

`--envsubst` and `--template` also take a single file, the new flags take
directories only. Since v1.90.0 the warning is the one of the flag parser on
stderr, `Flag --NAME has been deprecated, ...`.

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
