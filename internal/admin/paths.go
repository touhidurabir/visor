package admin

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// macLinks are the folders macOS keeps as links. Nothing else is followed.
var macLinks = map[string]string{"/etc": "/private/etc", "/var": "/private/var", "/tmp": "/private/tmp"}

// realPath replaces macOS's own links at the start of a path.
func realPath(p string) string {
	if runtime.GOOS != "darwin" {
		return p
	}
	for from, to := range macLinks {
		if p == from || strings.HasPrefix(p, from+"/") {
			return to + strings.TrimPrefix(p, from)
		}
	}
	return p
}

// rootOnly checks that path, and every folder above it, belongs to owner or
// root and can't be written by anybody else, and that none is a symlink.
// The script checks the same again at the moment of use; this one is for
// saying no before anybody types a password.
func rootOnly(path string, owner int, lstat func(string) (fs.FileInfo, error)) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !plain(path) {
		return fmt.Errorf("%w: %q", ErrUnsafePath, path)
	}
	for p := path; ; p = filepath.Dir(p) {
		fi, err := lstat(p)
		if err != nil {
			return err
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok || fi.Mode()&fs.ModeSymlink != 0 || fi.Mode().Perm()&0o022 != 0 || (int(st.Uid) != owner && st.Uid != 0) {
			return fmt.Errorf("%w: %s", ErrUnsafePath, p)
		}
		if p == "/" {
			return nil
		}
	}
}

// RootOnly reports whether path and every folder above it are root's alone,
// so the administrator may change things there.
func RootOnly(path string) error { return rootOnly(realPath(path), 0, os.Lstat) }
