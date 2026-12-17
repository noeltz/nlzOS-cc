package nlzos

import (
	"os/exec"
	"strings"
)

// Installed reports which of the packages are installed. A package that is not
// installed is left out, so a removal proposal only names real targets.
func Installed(packages []string) (map[string]bool, error) {
	installed := make(map[string]bool, len(packages))
	if len(packages) == 0 {
		return installed, nil
	}
	args := append([]string{"-q", "--qf", "%{NAME}\n", "--"}, packages...)
	output, err := exec.Command("/usr/bin/rpm", args...).Output()
	// rpm exits 1 when any query misses; the names it did print are still valid.
	for _, line := range strings.Split(string(output), "\n") {
		if name := strings.TrimSpace(line); name != "" {
			installed[name] = true
		}
	}
	if err != nil {
		if _, ok := err.(*exec.ExitError); ok {
			return installed, nil
		}
		return nil, err
	}
	return installed, nil
}
