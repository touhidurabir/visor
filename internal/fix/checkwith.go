package fix

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/touhidurabir/visor/internal/config"
)

var includeFiles = regexp.MustCompile(`(?mi)^files[ \t]*[=:].*(?:\r?\n[ \t]+\S.*)*`)

// CheckWith is CheckConfig for configs that aren't saved yet: changed maps
// an include file's path to its new content (nil: the file goes). It asks
// about a copy of the whole setup in a temporary folder, so the answer can
// be wrong where a config depends on something the copy hasn't got. ran is
// false when the setup can't be copied, for example because only root may
// read one of its files.
func CheckWith(ctx context.Context, supervisord, conf, work string, changed map[string][]byte, env ...string) (out string, ok, ran bool) {
	main, err := os.ReadFile(filepath.Clean(conf))
	if err != nil {
		return "", false, false
	}
	d, err := config.Resolve(conf)
	if err != nil {
		return "", false, false
	}
	inv, err := config.LoadInventory(d)
	if err != nil {
		return "", false, false
	}
	tmp, err := os.MkdirTemp("", "visor-check-")
	if err != nil {
		return "", false, false
	}
	defer func() { _ = os.RemoveAll(tmp) }()

	files := map[string][]byte{}
	for _, f := range inv.Files {
		if _, edited := changed[f.Path]; edited {
			continue
		}
		if files[f.Path], err = os.ReadFile(f.Path); err != nil {
			return "", false, false
		}
	}
	for p, b := range changed {
		if b != nil {
			files[p] = b
		}
	}
	names := []string{} // pairs: the copy's path, the real one
	n := 0
	for p, b := range files {
		n++
		to := filepath.Join(tmp, itoa(n)+"-"+filepath.Base(p)+".conf")
		// %(here)s means the folder of the file it stands in.
		b = bytes.ReplaceAll(b, []byte("%(here)s"), []byte(strings.ReplaceAll(filepath.Dir(p), "%", "%%")))
		if err := os.WriteFile(to, b, 0o600); err != nil {
			return "", false, false
		}
		names = append(names, to, p)
	}
	main = bytes.ReplaceAll(main, []byte("%(here)s"), []byte(strings.ReplaceAll(filepath.Dir(conf), "%", "%%")))
	to := filepath.Join(tmp, "supervisord.main")
	if err := os.WriteFile(to, replaceInclude(main, filepath.Join(tmp, "*.conf")), 0o600); err != nil {
		return "", false, false
	}
	out, ok, ran = CheckConfig(ctx, supervisord, to, work, env...)
	return strings.NewReplacer(append(names, to, conf)...).Replace(out), ok, ran
}

// replaceInclude points [include] files= at the copies.
func replaceInclude(main []byte, glob string) []byte {
	i := bytes.Index(main, []byte("[include]"))
	if i < 0 {
		return main
	}
	end := len(main)
	if j := bytes.Index(main[i+1:], []byte("\n[")); j >= 0 {
		end = i + 1 + j
	}
	section := includeFiles.ReplaceAllLiteral(main[i:end], []byte("files="+glob))
	return append(append(bytes.Clone(main[:i]), section...), main[end:]...)
}
