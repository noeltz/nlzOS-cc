#!/bin/bash
# nlz: name=Chezmoi Status
# nlz: description=Show the connected chezmoi repo
# nlz: category=Dotfiles
set -euo pipefail

if ! command -v chezmoi >/dev/null 2>&1; then
	echo "chezmoi is not installed" >&2
	exit 1
fi

if ! src=$(chezmoi source-path 2>/dev/null) || [ ! -d "$src" ]; then
	echo "not connected: no chezmoi source directory"
	exit 0
fi
echo "source: $src"

if url=$(chezmoi git -- remote get-url origin 2>/dev/null); then
	echo "connected: $url"
	echo "managed entries: $(chezmoi managed 2>/dev/null | wc -l)"
else
	echo "not connected: the source directory has no origin remote"
fi
