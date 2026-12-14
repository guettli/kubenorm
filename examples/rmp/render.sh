#!/usr/bin/env bash
# render.sh: render the manifests of every cluster into zz_rendered/CLUSTER/.
# Run it after every change of a version, a values file, plain/ or subst/,
# and commit zz_rendered/ together with the change. The output of subst/
# depends on the environment: render in CI with the same variables.
#
#   values/common/CHART.yaml    values of a chart for all clusters
#   values/CLUSTER/CHART.yaml   overrides for one cluster (optional)
#   plain/common/, plain/CLUSTER/  hand-written manifests (optional)
#   subst/common/, subst/CLUSTER/  manifests with ${VAR} placeholders (optional)
#
# Needs kubenorm v1.64.0 or newer (norm --envsubst).
#
# Needs bash 4.4 or newer (macOS: brew install bash).
set -euo pipefail
# Without this, a failed command inside $(...) does not stop the script.
shopt -s inherit_errexit

cd "$(dirname "$0")"

CLUSTERS=(staging prod)

# One variable per version. The comment above it lets Renovate update it
# (customManagers in renovate.json5, see
# https://guettli.github.io/kubenorm/rmp.html#several-clusters).
# renovate: datasource=helm depName=podinfo registryUrl=https://stefanprodan.github.io/podinfo
PODINFO_VERSION=7.0.0
PODINFO_REPO=https://stefanprodan.github.io/podinfo

# Directories whose manifests contain ${NAME} placeholders. kubenorm
# --envsubst replaces each with the environment variable NAME; CLUSTER is the
# name of the cluster. NAME is 1 to 64 characters a-z, A-Z, 0-9 and _.
# $NAME without braces stays as it is; there are no defaults and no escape.
# A variable that is not set stops the render (one that is set to "" does
# not). List as many directories as you need; missing ones are skipped.
subst_args() {
	local cluster=$1 d
	subst=()
	for d in subst/common "subst/$cluster"; do
		if [ -d "$d" ]; then subst+=(--envsubst "$d"); fi
	done
}

# Check the placeholders of every cluster before rendering any: an unset
# variable must stop the render before --clean-out-dir removes an old tree.
for cluster in "${CLUSTERS[@]}"; do
	subst_args "$cluster"
	if [ ${#subst[@]} -gt 0 ]; then
		CLUSTER=$cluster kubenorm norm "${subst[@]}" >/dev/null
	fi
done

# chart REPO NAME VERSION: prints the path of the chart archive. A pinned
# version never changes, so each one is downloaded once and then read from
# the cache. `rm -rf ~/.cache/render-charts` is always safe.
chart() {
	local repo=$1 name=$2 version=$3
	local dir="${XDG_CACHE_HOME:-$HOME/.cache}/render-charts/${repo//[^A-Za-z0-9.-]/_}"
	local tgz="$dir/$name-$version.tgz"
	if [ ! -s "$tgz" ]; then
		mkdir -p "$dir"
		tmp=$(mktemp -d "$dir/.pull.XXXXXX")
		trap 'rm -rf "$tmp"' EXIT
		if [[ $repo == oci://* ]]; then
			helm pull "$repo/$name" --version "$version" -d "$tmp" >&2
		else
			helm pull "$name" --repo "$repo" --version "$version" -d "$tmp" >&2
		fi
		mv "$tmp"/*.tgz "$tgz"
	fi
	echo "$tgz"
}

podinfo=$(chart "$PODINFO_REPO" podinfo "$PODINFO_VERSION")

for cluster in "${CLUSTERS[@]}"; do
	podinfo_values=()
	for f in values/common/podinfo.yaml "values/$cluster/podinfo.yaml"; do
		if [ -f "$f" ]; then podinfo_values+=(--values "$f"); fi
	done
	plain=()
	for d in plain/common "plain/$cluster"; do
		if [ -d "$d" ]; then plain+=("$d"); fi
	done
	subst_args "$cluster"

	# Everything of one cluster in one call: kubenorm fails if two sources
	# define the same resource differently. --clean-out-dir removes the old
	# tree first, so the files of deleted resources disappear.
	helm template podinfo "$podinfo" --namespace podinfo "${podinfo_values[@]}" |
		CLUSTER=$cluster kubenorm norm - "${plain[@]}" "${subst[@]}" \
			--add-namespace-if-missing podinfo \
			--clean-out-dir -o "zz_rendered/$cluster"
done

# Secrets do not belong in git. Use Sealed Secrets or External Secrets, or
# deploy SOPS-encrypted Secrets separately: kubenorm skips them.
if grep -rlx 'kind: Secret' zz_rendered; then
	echo "Error: Secrets in zz_rendered/ (listed above)" >&2
	exit 1
fi
