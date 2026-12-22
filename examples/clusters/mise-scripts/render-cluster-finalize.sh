#!/usr/bin/env bash
# Normalizes the renders of one cluster, together with the plain manifests
# of its namespaces (<namespace>/static-input/), into <cluster-dir>/zz_rendered/.
set -Eeuo pipefail

if (($# != 1)); then
	echo "Usage: $(basename "$0") <cluster-dir>" >&2
	exit 2
fi

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../$1"
STAGE=.zz_rendered.tmp

trap 'rm -rf -- "$STAGE"' EXIT

shopt -s nullglob

# The plain manifests of a namespace get its namespace if they have none.
for dir in */static-input; do
	ns=${dir%%/*}
	kubenorm norm --add-namespace-if-missing "$ns" --static-dir "$dir" >"$STAGE/$ns-static-input.yaml"
done

inputs=("$STAGE"/*.yaml)
if ((${#inputs[@]} == 0)); then
	echo "No renders in $PWD/$STAGE" >&2
	exit 1
fi

# One call for the whole cluster: it fails if two inputs define the same
# resource differently, and it checks the pod selectors against the pods of
# all inputs.
mkdir -- "$STAGE/output"
kubenorm norm \
	--clean-out-dir \
	--out-dir "$STAGE/output" \
	--comment "Created by mise run render. DO NOT EDIT!" \
	"${inputs[@]}"

# Replace the old output only after all renders and checks succeeded.
rm -rf -- zz_rendered
mv -- "$STAGE/output" zz_rendered
