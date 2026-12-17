#!/bin/bash
# nlz: name=Zypper Update
# nlz: description=Refresh repositories and run zypper dup
# nlz: category=Updates
# nlz: requires-root=true
set -euo pipefail

if ! command -v zypper >/dev/null 2>&1; then
	echo "zypper is not installed" >&2
	exit 1
fi

zypper --non-interactive refresh
zypper --non-interactive dup
