package fix

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/touhidurabir/visor/internal/config"
	"github.com/touhidurabir/visor/internal/platform"
)

// Aside are the log and pid files that a supervisord run as root left in
// this user's folders. This user's supervisord can't write them, but may
// move them out of the way.
func Aside(d config.Discovery, inv config.Inventory) []string {
	paths := append([]string{d.LogFile, d.PidFile}, programLogs(inv)...)
	var out []string
	seen := map[string]bool{"": true}
	for _, p := range paths {
		if seen[p] || !filepath.IsAbs(p) {
			continue
		}
		seen[p] = true
		fi, err := os.Lstat(p)
		if err != nil || !fi.Mode().IsRegular() || unix.Access(p, unix.W_OK) == nil || !platform.DirWritable(filepath.Dir(p)) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// programLogs are the log files inv's programs name, for each copy.
func programLogs(inv config.Inventory) []string {
	var out []string
	for _, f := range inv.Files {
		for _, p := range f.Programs {
			start := 0
			if v, ok := p.Section.Get("numprocs_start"); ok {
				start, _ = strconv.Atoi(strings.TrimSpace(v))
			}
			for _, key := range []string{"stdout_logfile", "stderr_logfile"} {
				v, _ := p.Section.Get(key)
				if v = strings.TrimSpace(v); v == "" {
					continue
				}
				for i := start; i < start+min(p.NumProcs, 1000); i++ {
					out = append(out, config.Expand(v, map[string]string{"program_name": p.Name, "group_name": p.Group,
						"process_num": itoa(i), "numprocs": itoa(p.NumProcs), "here": filepath.Dir(f.Path)}))
				}
			}
		}
	}
	return out
}
