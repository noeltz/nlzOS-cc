package ui

import (
	"sort"

	"github.com/noeltz/nlzOS-cc/internal/plugin"
)

// builtinProfiles is the menu key of the nlzOS profile manager.
const builtinProfiles = "profiles"

// withBuiltins merges the entries that are part of the binary with the shell
// plugins. Built-ins have no path and sort first within their category.
func withBuiltins(plugins []plugin.Plugin) []plugin.Plugin {
	all := append([]plugin.Plugin{{
		Slug:        builtinProfiles,
		Name:        "nlzOS Profiles",
		Description: "Choose the installer profiles and apply the change",
		Category:    "System",
		Builtin:     builtinProfiles,
		Executable:  true,
	}}, plugins...)
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].Category != all[j].Category {
			return all[i].Category < all[j].Category
		}
		return all[i].Path < all[j].Path
	})
	return all
}
