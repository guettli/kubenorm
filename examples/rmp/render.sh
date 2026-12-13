#!/usr/bin/env bash
# render.sh: render the manifests of every cluster into zz_rendered/CLUSTER/.
# Run it after every change of a version, a values file or plain/, and commit
# zz_rendered/ together with the change.
#
#   values/common/CHART.yaml    values of a chart for all clusters
#   values/CLUSTER/CHART.yaml   overrides for one cluster (optional)
#   plain/common/, plain/CLUSTER/  hand-written manifests (optional)
set -euo pipefail
# Without this, a failed command inside $(...) does not stop the script.
shopt -s inherit_errexit

cd "$(dirname "$0")"

CLUSTERS=(staging prod)

# One variable per version. The comment above it lets Renovate update it
# (customManagers in renovate.json5, see the kubenorm README).
# renovate: datasource=helm depName=podinfo registryUrl=https://stefanprodan.github.io/podinfo
PODINFO_VERSION=7.0.0

# chart REPO NAME VERSION: prints the path of the chart archive. A pinned
# version never changes, so each one is downloaded once and then read from
# the cache. `rm -rf ~/.cache/render-charts` is always safe.
chart() {
	local repo=$1 name=$2 version=$3
	local dir="${XDG_CACHE_HOME:-$HOME/.cache}/render-charts/${repo//[^A-Za-z0-9.-]/_}"
	local tgz="$dir/$name-$version.tgz"
	if [ ! -s "$tgz" ]; then
		mkdir -p "$dir"
		local tmp
		tmp=$(mktemp -d "$dir/.pull.XXXXXX")
		if [[ $repo == oci://* ]]; then
			helm pull "$repo/$name" --version "$version" -d "$tmp" >&2
		else
			helm pull "$name" --repo "$repo" --version "$version" -d "$tmp" >&2
		fi
		mv "$tmp/$name-$version.tgz" "$tgz"
		rmdir "$tmp"
	fi
	echo "$tgz"
}

# values CLUSTER CHART: prints the --values flags for the values files that exist.
values() {
	local f
	for f in "values/common/$2.yaml" "values/$1/$2.yaml"; do
		if [ -f "$f" ]; then echo "--values=$f"; fi
	done
}

podinfo=$(chart https://stefanprodan.github.io/podinfo podinfo "$PODINFO_VERSION")

for cluster in "${CLUSTERS[@]}"; do
	mapfile -t podinfo_values < <(values "$cluster" podinfo)
	plain=()
	for d in plain/common "plain/$cluster"; do
		if [ -d "$d" ]; then plain+=("$d"); fi
	done

	# Everything of one cluster in one call: kubenorm fails if two sources
	# define the same resource differently. --clean-out-dir removes the old
	# tree first, so the files of deleted resources disappear.
	helm template podinfo "$podinfo" --namespace podinfo "${podinfo_values[@]}" |
		kubenorm norm - "${plain[@]}" --add-namespace-if-missing podinfo \
			--clean-out-dir -o "zz_rendered/$cluster"
done

# Secrets do not belong in git. Use SOPS, Sealed Secrets or External Secrets.
if grep -rlx 'kind: Secret' zz_rendered; then
	echo "Error: Secrets in zz_rendered/ (listed above)" >&2
	exit 1
fi
