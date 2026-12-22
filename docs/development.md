---
title: Development
nav_order: 11
---

# Development

- `mise install` installs the tools of `mise.toml` (go, prek, golangci-lint,
  betterleaks for the secrets hook, helm for
  `scripts/render-golden-inputs.sh` and lychee to check the links in the docs)
  in the versions CI uses,
  `prek install` the git hook. `prek run --all-files` runs the same checks
  as CI.
- `go test ./...` runs unit tests, golden tests (`testdata/golden`, rendered
  helm charts) and the seeds of the fuzz test. Update golden files with
  `go test -run TestGolden -update`, inputs with `scripts/render-golden-inputs.sh`.
- `normalize/patchmeta_generated.go` holds the patch strategies and merge
  keys of the built-in kinds for `--patches`, read from `k8s.io/api` by
  `go generate ./normalize` (`internal/patchmetagen`). So the binary does
  not link `k8s.io/api`. A test fails if the table is not up to date, for
  example after an update of `k8s.io/api`.
- `go test ./normalize -run '^$' -fuzz FuzzIdempotent` checks that
  normalizing twice changes nothing.
- `scripts/check-defaults.sh` sends the golden outputs to a real kube-apiserver
  (envtest, no container runtime) with `kubectl apply --dry-run=server` and
  fails if the api-server adds a default that the common config does not
  remove. CI runs it for every change.
- Releases follow [semver](https://semver.org). Every merge to main creates the
  next minor release, once CI passed for it. A pull request that changes the
  normalized output (the `want.yaml` of a golden test with unchanged input)
  needs the label `output-change`, see [Upgrading](upgrading.md).
  Removing or changing a command, a flag or an exported identifier of the
  Go packages `normalize` and `podselector` needs a new major version
  (module path `github.com/guettli/kubenorm/v2`, tagged by hand); the
  `api-compat` job of CI runs `gorelease` on the module, so their API may
  only grow.
  Deprecate instead of removing. A stricter check that turns silently
  wrong output into an error may come with a minor release: list it in
  [Stricter checks](upgrading.md#stricter-checks).
- The documentation is `docs/`, published with GitHub Pages (Jekyll, theme
  just-the-docs, configured in `docs/_config.yml`) on every push to main.
  `docs/reference.md` is generated from the help texts by `go run ./internal/cmd/gendocs`
  (a prek hook). The same command updates the examples in `docs/*.md`: a
  code block after `<!-- gendocs: file F -->`, `<!-- gendocs: run CMD -->` or
  `<!-- gendocs: session CMD -->` is replaced with the file of
  `docs/examples/`, the output of the command, or both the command and its
  output. The commands run in `docs/examples/` (config discovery included,
  so don't put a `.kubenorm.yaml` above the repository). `go test` fails if
  an example is not up to date. The help of a command links to its page
  (`docPages` in `main.go`).
- The `docs` job of CI builds `docs/` like GitHub Pages does and checks the
  links between the pages with [lychee](https://lychee.cli.rs), anchors
  included. `docs-links.yml` checks the external links once a week.
