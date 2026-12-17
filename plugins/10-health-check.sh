#!/bin/bash
# nlz: name=System Health Check
# nlz: description=Failed units, disk usage, Btrfs state and recent journal errors
# nlz: requires-root=true
# nlz: category=Diagnostics
set -uo pipefail
# openSUSE keeps btrfs in /usr/sbin, which unprivileged sessions lack.
PATH=${PATH}:/usr/sbin:/sbin

section() { printf '\n== %s ==\n' "$1"; }

section "Failed systemd units"
if command -v systemctl >/dev/null 2>&1; then
	systemctl --failed --no-legend --no-pager || true
else
	echo "systemctl not found"
fi

section "Disk usage"
df -h -x tmpfs -x devtmpfs || true

section "Btrfs"
if ! command -v btrfs >/dev/null 2>&1; then
	echo "btrfs tools not installed"
elif [[ $(id -u) -ne 0 ]]; then
	echo "needs root"
elif [[ -z $(btrfs filesystem show 2>/dev/null) ]]; then
	echo "no btrfs filesystem detected"
else
	btrfs filesystem usage -T /
fi

section "Recent journal errors"
if command -v journalctl >/dev/null 2>&1; then
	journalctl -p 3 -n 20 --no-pager 2>/dev/null || echo "journal not readable (needs root)"
else
	echo "journalctl not found"
fi
