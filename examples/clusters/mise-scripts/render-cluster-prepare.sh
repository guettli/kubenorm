#!/usr/bin/env bash
# Creates an empty staging directory for the renders of one cluster.
set -Eeuo pipefail

if (($# != 1)); then
	echo "Usage: $(basename "$0") <cluster-dir>" >&2
	exit 2
fi

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../$1"
STAGE=.zz_rendered.tmp

# On the same file system as zz_rendered/, so the finalize step can move it.
rm -rf -- "$STAGE"
mkdir -- "$STAGE"
