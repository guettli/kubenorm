#!/usr/bin/env bash
# Renders one release of the podinfo chart into the staging directory of
# the cluster: <cluster-dir>/<namespace>/<release>-values.yaml are its values.
set -Eeuo pipefail

if (($# != 4)); then
	echo "Usage: $(basename "$0") <cluster-dir> <namespace> <release> <chart-version>" >&2
	exit 2
fi

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../$1"
STAGE=.zz_rendered.tmp

ns=$2
release=$3
version=$4
out="$STAGE/$ns-$release.yaml"

echo "Rendering $1/$ns/$release (podinfo $version)"

# Renamed only on success, so the staging directory holds complete renders.
helm template "$release" podinfo \
	--repo https://stefanprodan.github.io/podinfo \
	--version "$version" \
	--namespace "$ns" \
	--values "$ns/$release-values.yaml" |
	kubenorm norm - --add-namespace-if-missing "$ns" >"$out.part"

mv -- "$out.part" "$out"
