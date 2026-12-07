//go:build !darwin

package procs

import (
	"os"
	"strconv"
)

// Cwd is the folder a process works in, "" when that is hidden (another
// user's process).
func Cwd(pid int) string {
	dir, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd")
	if err != nil {
		return ""
	}
	return dir
}
