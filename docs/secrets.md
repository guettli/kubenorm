---
title: Secrets
parent: kubenorm norm
nav_order: 1
---

# Secrets

Secret values are kept as they are: the files are your own input. To keep
Secrets out of rendered manifests in git altogether, `--reject-kinds Secret`
(or `rejectKinds: [Secret]` in `.kubenorm.yaml`) makes `norm` fail, and
write nothing, if a Secret is left, see
[Rejected kinds](norm.md#rejected-kinds).

## Redact (`--redact-secrets`)

`--redact-secrets` replaces the values of Secrets with `REDACTED`, also
credentials in other objects:

<!-- gendocs: file secrets.yaml -->
```yaml
apiVersion: v1
kind: Secret
metadata:
  name: db
  namespace: demo
data:
  password: czNjcjN0
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: demo
spec:
  selector:
    matchLabels: {app: api}
  template:
    metadata:
      labels: {app: api}
    spec:
      containers:
      - name: api
        image: example/api:1.0
        args: ["--db-url=postgres://api:s3cr3t@db:5432/api"]
        env:
        - name: DB_PASSWORD
          value: s3cr3t
        - name: DB_PASSWORD_FILE
          value: /run/secrets/db
```

<!-- gendocs: run kubenorm norm --redact-secrets secrets.yaml -->
```yaml
# https://github.com/guettli/kubenorm version: vX.Y.Z
---
apiVersion: v1
data:
  password: REDACTED
kind: Secret
metadata:
  name: db
  namespace: demo
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: api
  namespace: demo
spec:
  selector:
    matchLabels:
      app: api
  template:
    metadata:
      labels:
        app: api
    spec:
      containers:
      - args:
        - --db-url=postgres://api:REDACTED@db:5432/api
        env:
        - name: DB_PASSWORD
          value: REDACTED
        - name: DB_PASSWORD_FILE
          value: /run/secrets/db
        image: example/api:1.0
        name: api
```

`DB_PASSWORD_FILE` stays: it names a file, it does not hold the password.

`--redact-secrets` also removes the annotations of Secrets that hold a
copy of the values, whatever the config: `kubectl.kubernetes.io/last-applied-configuration` (kubectl apply),
`objectset.rio.cattle.io/applied` (Fleet, Rancher) and `kapp.k14s.io/original`
(kapp). It also redacts `release` of Helm release ConfigMaps (labels
`owner=helm` and `name` with `HELM_DRIVER=configmap`, or `OWNER=TILLER` and
`NAME` of Helm 2), and drops the same annotations there: the release contains
the rendered manifests, Secrets included, gzipped. The common config skips the
Helm 3 release Secrets and ConfigMaps (`sh.helm.release.v1.*`) anyway.

### Credentials outside of Secrets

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

`explain` shows the removed values as `(hidden)`.

## Readable values (`--secrets-as-stringdata`)

`--secrets-as-stringdata` decodes `data` into readable `stringData`.
Values that are not printable text (binary data, control characters other than newline, tab and carriage
return, or invisible characters like a non-breaking space, zero-width joiner or
BOM) stay base64-encoded in `data`. Existing `stringData` is folded in first,
so the result does not depend on how the input split the keys.

## SOPS

SOPS-encrypted documents (a top-level `sops` map with a `mac`) are skipped
with a note on stderr: re-encoding would reorder keys and break the SOPS MAC.
