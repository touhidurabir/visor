package config

import (
	"os"
	"path/filepath"
	"testing"
)

// A project's one file often has its programs in supervisord.conf itself.
func TestLoadAllHasTheMainFilesPrograms(t *testing.T) {
	t.Run("included", func(t *testing.T) { testLoadAll(t, "inc.conf") })
	t.Run("a glob that matches supervisord.conf too", func(t *testing.T) { testLoadAll(t, "*.conf") })
}

func testLoadAll(t *testing.T, files string) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "supervisord.conf")
	for p, body := range map[string]string{
		conf:              "[supervisord]\n[include]\nfiles=" + files + "\n[program:main]\ncommand=/x\n[group:g]\nprograms=main,inc\n",
		dir + "/inc.conf": "[program:inc]\ncommand=/y\n",
	} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d, err := Resolve(conf)
	if err != nil {
		t.Fatal(err)
	}
	inv, err := LoadAll(d)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	n := 0
	for _, f := range inv.Files {
		for _, p := range f.Programs {
			got[p.Name] = p.Group
			n++
		}
	}
	if n != 2 || got["main"] != "g" || got["inc"] != "g" {
		t.Errorf("%d programs: %v", n, got)
	}
}
