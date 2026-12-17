#!/bin/bash
# nlz: name=Chezmoi Disconnect
# nlz: description=Forget the chezmoi repo, keeping the deployed files
# nlz: category=Dotfiles
set -euo pipefail

if ! command -v chezmoi >/dev/null 2>&1; then
	echo "chezmoi is not installed" >&2
	exit 1
fi

if ! src=$(chezmoi source-path 2>/dev/null) || [ ! -d "$src" ]; then
	echo "chezmoi is not initialized: nothing to disconnect"
	exit 0
fi

url=$(chezmoi git -- remote get-url origin 2>/dev/null || true)
# purge keeps the target state: the files stay, only chezmoi's source state,
# config and cache go.
chezmoi purge --force
echo "disconnected${url:+ from $url}"
echo "deployed files are untouched, they are simply no longer managed"
