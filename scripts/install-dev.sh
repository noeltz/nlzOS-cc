#!/bin/bash
# Build nlz and install it, defaulting to ~/.local/bin.
#
# Running this again is an update: the binary is rebuilt and replaced, and the
# bundled plugins are refreshed, except for the ones you edited locally.
set -euo pipefail

cd "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/.."
dest="${1:-$HOME/.local/bin}"

if [ "$(id -u)" -eq 0 ]; then
	echo "run this as your user, not with sudo: the plugin directory is per-user" >&2
	exit 1
fi

if ! command -v go >/dev/null 2>&1; then
	echo "go is not installed" >&2
	exit 1
fi

# Build beside the target and rename into place: a running nlz keeps its inode.
mkdir -p "$dest"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "$tmp/nlz" .
if cmp -s "$tmp/nlz" "$dest/nlz"; then
	echo "nlz is up to date: $dest/nlz"
else
	install -m755 "$tmp/nlz" "$dest/nlz.new"
	mv -f "$dest/nlz.new" "$dest/nlz"
	echo "installed $dest/nlz"
fi

# Seed the bundled plugins and record what was shipped, so a later run can tell
# an untouched copy from one you edited.
plugins="${XDG_CONFIG_HOME:-$HOME/.config}/nlz/plugins"
manifest="$plugins/.installed"
mkdir -p "$plugins"
declare -A shipped=()
fresh=0
if [ -f "$manifest" ]; then
	while read -r name sum; do
		shipped["$name"]=$sum
	done <"$manifest"
else
	fresh=1
	echo "no install record in $plugins: refreshing every bundled plugin"
fi

added=0
updated=0
kept=0
: >"$manifest.new"
for plugin in plugins/*.sh; do
	name=$(basename "$plugin")
	printf '%s %s\n' "$name" "$(sha256sum <"$plugin" | cut -d' ' -f1)" >>"$manifest.new"
	if [ ! -e "$plugins/$name" ]; then
		install -m755 "$plugin" "$plugins/"
		added=$((added + 1))
	elif cmp -s "$plugin" "$plugins/$name"; then
		continue
	elif [ "$fresh" = 1 ] || [ "$(sha256sum <"$plugins/$name" | cut -d' ' -f1)" = "${shipped[$name]:-none}" ]; then
		install -m755 "$plugin" "$plugins/"
		updated=$((updated + 1))
	else
		echo "kept your version: $plugins/$name"
		kept=$((kept + 1))
	fi
done
mv -f "$manifest.new" "$manifest"
echo "$added new, $updated updated, $kept kept in $plugins"
