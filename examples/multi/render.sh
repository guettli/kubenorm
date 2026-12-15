#!/usr/bin/env bash
# render.sh: render one cluster into zz_rendered/$CLUSTER/. Run it with mise,
# which sets CLUSTER and the variables of the cluster (see mise.toml):
#
#   mise run render            all clusters, in parallel
#   mise run render:prod-eu    one cluster
#
# The layout of global/ and clusters/ is described in
# https://guettli.github.io/kubenorm/rmp.html#many-clusters-and-namespaces
#
# Needs bash 4.4 or newer (macOS: brew install bash).
set -euo pipefail
# Without this, a failed command inside $(...) does not stop the script.
shopt -s inherit_errexit nullglob

cd "$(dirname "$0")"

: "${CLUSTER:?not set, run: mise run render:CLUSTER}"
cluster_dir=clusters/$CLUSTER
if [ ! -d "$cluster_dir" ]; then
	echo "Error: $cluster_dir does not exist" >&2
	exit 1
fi

# renovate: datasource=helm depName=podinfo registryUrl=https://stefanprodan.github.io/podinfo
PODINFO_VERSION=7.0.0
PODINFO_REPO=https://stefanprodan.github.io/podinfo

work=$(mktemp -d)
# The new tree is written next to the old one, then swapped, see below.
new=zz_rendered/.$CLUSTER.new
trap 'rm -rf "$work" "$new"' EXIT
# mise stops the other clusters with SIGTERM if one fails: clean up then too.
trap 'exit 143' TERM

# chart REPO NAME VERSION: prints the path of the chart archive. A pinned
# version never changes, so each one is downloaded once and then read from
# the cache. Safe for parallel runs: the archive is moved into place in one
# step, on the same file system. `rm -rf ~/.cache/render-charts` is always safe.
chart() {
	local repo=$1 name=$2 version=$3
	local dir="${XDG_CACHE_HOME:-$HOME/.cache}/render-charts/${repo//[^A-Za-z0-9.-]/_}"
	local tgz="$dir/$name-$version.tgz"
	if [ ! -s "$tgz" ]; then
		mkdir -p "$dir"
		local tmp
		tmp=$(mktemp -d "$dir/.pull.XXXXXX")
		if [[ $repo == oci://* ]]; then
			helm pull "$repo/$name" --version "$version" -d "$tmp" >&2 || { rm -rf "$tmp"; return 1; }
		else
			helm pull "$name" --repo "$repo" --version "$version" -d "$tmp" >&2 || { rm -rf "$tmp"; return 1; }
		fi
		mv "$tmp"/*.tgz "$tgz"
		rm -rf "$tmp"
	fi
	echo "$tgz"
}

# level DIR...: sets args to the kubenorm inputs of the levels DIR...:
# DIR/static as input, DIR/subst with --envsubst, DIR/patches with
# --patches (applied level by level, in each level sorted by file name).
level() {
	args=()
	local dir
	for dir in "$@"; do
		if [ -d "$dir/static" ]; then args+=("$dir/static"); fi
		if [ -d "$dir/subst" ]; then args+=(--envsubst "$dir/subst"); fi
		if [ -d "$dir/patches" ]; then args+=(--patches "$dir/patches"); fi
	done
}

# values CHART DIR...: sets values to --values DIR/values/CHART.yaml for
# every level that has one.
values() {
	local chart=$1 dir
	shift
	values=()
	for dir in "$@"; do
		if [ -f "$dir/values/$chart.yaml" ]; then values+=(--values "$dir/values/$chart.yaml"); fi
	done
}

podinfo=$(chart "$PODINFO_REPO" podinfo "$PODINFO_VERSION")

# Every namespace into its own stream: --add-namespace-if-missing and
# ${NAMESPACE} differ per namespace.
for ns_dir in "$cluster_dir"/namespaces/*/; do
	ns_dir=${ns_dir%/}
	ns=${ns_dir##*/}
	values podinfo global "$cluster_dir" "$ns_dir"
	level global/every-namespace "$cluster_dir/every-namespace" "$ns_dir"
	helm template podinfo "$podinfo" --namespace "$ns" "${values[@]}" |
		NAMESPACE=$ns kubenorm norm - "${args[@]}" --add-namespace-if-missing "$ns" \
			>"$work/$ns.yaml"
done

# One call for the whole cluster: kubenorm fails if two sources define the
# same resource differently. The tree is written from scratch, so the files
# of deleted resources disappear. ${NAMESPACE} is not set on this level.
level global "$cluster_dir"
env -u NAMESPACE kubenorm norm "$work" "${args[@]}" --clean-out-dir -o "$new"

# Secrets do not belong in git. Use Sealed Secrets or External Secrets, or
# deploy SOPS-encrypted Secrets separately: kubenorm skips them.
if grep -rlx 'kind: Secret' "$new"; then
	echo "Error: Secrets in the render of $CLUSTER (listed above)" >&2
	exit 1
fi

# Swap in one step at the end: if anything above failed, or mise stopped
# this task because another cluster failed, the old tree stays complete.
rm -rf "zz_rendered/$CLUSTER"
mv "$new" "zz_rendered/$CLUSTER"
