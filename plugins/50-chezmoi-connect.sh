#!/bin/bash
# nlz: name=Chezmoi Connect
# nlz: description=Clone a chezmoi-managed repo and apply it
# nlz: category=Dotfiles
# nlz: prompt=Repo: user/repo, git URL, or local path
# nlz: interactive=true
set -euo pipefail

repo="${1:-}"
if [ -z "$repo" ]; then
	echo "usage: nlz run chezmoi-connect <repo>" >&2
	exit 2
fi
if ! command -v chezmoi >/dev/null 2>&1; then
	echo "chezmoi is not installed" >&2
	exit 1
fi

if url=$(chezmoi git -- remote get-url origin 2>/dev/null); then
	echo "already connected to $url: disconnect first" >&2
	exit 1
fi
if src=$(chezmoi source-path 2>/dev/null) && [ -d "$src/.git" ]; then
	echo "the source directory $src already holds a repository: disconnect first" >&2
	exit 1
fi

# Chezmoi turns every file in the source tree into a target, so a checkout of any
# repository "manages" something. What identifies a dotfiles repository is its
# source-state layout: attribute prefixes, templates, and .chezmoi* files.
chezmoi_managed() {
	local src=$1
	find "$src" -path "$src/.git" -prune -o \
		\( -name '.chezmoi*' -o -name 'dot_*' -o -name 'private_*' -o -name 'readonly_*' \
		-o -name 'executable_*' -o -name 'symlink_*' -o -name 'encrypted_*' -o -name 'empty_*' \
		-o -name 'exact_*' -o -name 'create_*' -o -name 'modify_*' -o -name 'remove_*' \
		-o -name 'run_*' -o -name 'literal_*' -o -name '*.tmpl' \) \
		-print -quit | grep -q .
}

# Clone without applying first: a repository that is not chezmoi-managed must
# leave nothing behind. The TUI hands over the terminal for this plugin, so
# chezmoi may ask about every file that differs from the target state.
chezmoi init "$repo"
src=$(chezmoi source-path)

if ! chezmoi_managed "$src"; then
	echo "$repo is not chezmoi-managed: its source state has no dot_*, *.tmpl or .chezmoi* entries" >&2
	chezmoi purge --force
	echo "rolled back, nothing was applied" >&2
	exit 1
fi

chezmoi apply --interactive
echo "connected: $(chezmoi git -- remote get-url origin)"
echo "managed entries: $(chezmoi managed | wc -l)"
