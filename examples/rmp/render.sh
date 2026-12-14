#!/usr/bin/env bash
# render.sh: render the manifests of every cluster into zz_rendered/CLUSTER/.
# Run it after every change of a version, a values file or plain/, and commit
# zz_rendered/ together with the change.
#
#   values/common/CHART.yaml    values of a chart for all clusters
#   values/CLUSTER/CHART.yaml   overrides for one cluster (optional)
#   plain/common/, plain/CLUSTER/  hand-written manifests (optional)
#   subst/common/, subst/CLUSTER/  manifests with ${VAR} placeholders (optional)
#
# Needs a8m/envsubst (mise use aqua:a8m/envsubst) for subst/.
#
# Needs bash 4.4 or newer (macOS: brew install bash).
set -euo pipefail
# Without this, a failed command inside $(...) does not stop the script.
shopt -s inherit_errexit

cd "$(dirname "$0")"

CLUSTERS=(staging prod)

# One variable per version. The comment above it lets Renovate update it
# (customManagers in renovate.json5, see the kubenorm README).
# renovate: datasource=helm depName=podinfo registryUrl=https://stefanprodan.github.io/podinfo
PODINFO_VERSION=7.0.0
PODINFO_REPO=https://stefanprodan.github.io/podinfo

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

# Directories whose manifests contain ${VAR} placeholders. envsubst replaces
# them before kubenorm reads the files. CLUSTER is the name of the cluster,
# every other variable comes from the environment. A variable that is not set
# stops the render: it would end up as an empty string in the cluster. Write
# $$ for a literal $; ${VAR:-default} sets a default. $1, $2, ... are kept.
# Add as many directories as you need; missing ones are skipped.
subst_dirs() {
	local cluster=$1
	echo subst/common "subst/$cluster"
}

# Substitute for every cluster before rendering any: an unset variable must
# stop the render before --clean-out-dir removes the old tree.
substituted=$(mktemp -d)
trap 'rm -rf "$substituted"' EXIT
for cluster in "${CLUSTERS[@]}"; do
	read -ra dirs <<<"$(subst_dirs "$cluster")"
	for d in "${dirs[@]}"; do
		if [ ! -d "$d" ]; then continue; fi
		while IFS= read -r -d '' f; do
			out="$substituted/$cluster/$f"
			mkdir -p "$(dirname "$out")"
			if ! CLUSTER=$cluster envsubst -no-unset -no-digit -i "$f" -o "$out"; then
				echo "Error: envsubst $f (cluster $cluster) failed, see above" >&2
				exit 1
			fi
		done < <(find "$d" -type f \( -name '*.yaml' -o -name '*.yml' \) -print0)
	done
done

for cluster in "${CLUSTERS[@]}"; do
	podinfo_values=()
	for f in values/common/podinfo.yaml "values/$cluster/podinfo.yaml"; do
		if [ -f "$f" ]; then podinfo_values+=(--values "$f"); fi
	done
	plain=()
	for d in plain/common "plain/$cluster"; do
		if [ -d "$d" ]; then plain+=("$d"); fi
	done
	if [ -d "$substituted/$cluster" ]; then plain+=("$substituted/$cluster"); fi

	# Everything of one cluster in one call: kubenorm fails if two sources
	# define the same resource differently. --clean-out-dir removes the old
	# tree first, so the files of deleted resources disappear.
	helm template podinfo "$podinfo" --namespace podinfo "${podinfo_values[@]}" |
		kubenorm norm - "${plain[@]}" --add-namespace-if-missing podinfo \
			--clean-out-dir -o "zz_rendered/$cluster"
done

# Secrets do not belong in git. Use Sealed Secrets or External Secrets, or
# deploy SOPS-encrypted Secrets separately: kubenorm skips them.
if grep -rlx 'kind: Secret' zz_rendered; then
	echo "Error: Secrets in zz_rendered/ (listed above)" >&2
	exit 1
fi
