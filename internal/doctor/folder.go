package doctor

import (
	"path/filepath"
	"slices"
	"strings"
)

// sharedFolders hold other programs' files: giving one away breaks more
// than supervisord's configs.
var sharedFolders = []string{"/private/etc", "/private/var", "/private/tmp", "/usr/local", "/usr/local/etc", "/opt/homebrew", "/opt/homebrew/etc", "/home/linuxbrew/.linuxbrew/etc"}

// SafeFolder reports whether dir, the folder of [include] files=, can be
// created or given to somebody: an absolute folder of its own. It isn't
// when it is a system folder, home itself, or the folder supervisord.conf
// is in (files=*.ini), because those hold other files too.
func SafeFolder(dir, conf, home string) bool {
	if !filepath.IsAbs(dir) {
		return false
	}
	dir = filepath.Clean(dir)
	if filepath.Dir(dir) == "/" || slices.Contains(sharedFolders, dir) {
		return false
	}
	return (home == "" || dir != filepath.Clean(home)) && (conf == "" || dir != filepath.Dir(filepath.Clean(conf)))
}

// unsafeFolderText is the advice where SafeFolder says no.
const unsafeFolderText = "Visor can't suggest a safe command: the configs are in the same folder as other system files. Give them a folder of their own in [include] files=."

// maxNamedFiles is how many configs a suggested command names. With more,
// it names the folder alone.
const maxNamedFiles = 20

// folderArgs is dir and the files directly in it, quoted for a shell.
// named is false when there were too many to name.
func folderArgs(dir string, files []string) (args string, named bool) {
	out := []string{shellQuote(dir)}
	if len(files) > maxNamedFiles {
		return out[0], false
	}
	for _, f := range files {
		if filepath.Dir(f) == filepath.Clean(dir) {
			out = append(out, shellQuote(f))
		}
	}
	return strings.Join(out, " "), true
}

// FolderCommand gives this user the config folder and the configs in it,
// and nothing else ("" when that isn't safe).
func FolderCommand(dir, conf, home string, files []string) string {
	if !SafeFolder(dir, conf, home) {
		return ""
	}
	args, _ := folderArgs(dir, files)
	return `sudo chown -h "$(whoami)" ` + args
}
