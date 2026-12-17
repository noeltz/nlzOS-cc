#!/bin/bash
# nlz: name=Snapper Create
# nlz: description=Create a pre-change Snapper snapshot
# nlz: category=Snapshots
# nlz: requires-root=true
set -euo pipefail

if ! command -v snapper >/dev/null 2>&1; then
	echo "snapper is not installed" >&2
	exit 1
fi

if ! compgen -G '/etc/snapper/configs/*' >/dev/null; then
	echo "no snapper configs found: this host does not use Btrfs snapshots" >&2
	exit 1
fi

description="${1:-nlz manual snapshot}"
snapper create --description "$description"
