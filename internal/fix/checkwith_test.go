package fix

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckWith(t *testing.T) {
	bin := realSupervisord(t)
	conf, a := testConf(t, "[program:a]\ncommand=%(here)s/a.sh\nstdout_logfile=%(here)s/a.log\n")
	b := filepath.Join(filepath.Dir(a), "b.ini")
	for name, c := range map[string]struct {
		changed map[string][]byte
		says    string
	}{
		"nothing changes":      {nil, ""},
		"a good change":        {map[string][]byte{a: []byte("[program:a]\ncommand=/bin/cat\n")}, ""},
		"a bad change":         {map[string][]byte{a: []byte("[program:a]\n")}, "does not specify a command"},
		"a bad new file":       {map[string][]byte{b: []byte("[program:b]\n")}, "does not specify a command"},
		"the bad file goes":    {map[string][]byte{a: nil}, ""},
		"a folder that's gone": {map[string][]byte{b: []byte("[program:b]\ncommand=x\nstdout_logfile=%(here)s/nope/b.log\n")}, "does not exist"},
	} {
		out, ok, ran := CheckWith(context.Background(), bin, conf, "/", c.changed)
		if !ran || ok != (c.says == "") || !strings.Contains(out, c.says) {
			t.Errorf("%s: %q, ok %v, ran %v", name, out, ok, ran)
		}
		if strings.Contains(out, "visor-check-") {
			t.Errorf("%s: names the copy: %s", name, out)
		}
	}
	if os.Getuid() != 0 {
		if err := os.Chmod(a, 0); err != nil {
			t.Fatal(err)
		}
		if out, _, ran := CheckWith(context.Background(), bin, conf, "/", map[string][]byte{b: []byte("[program:b]\n")}); ran {
			t.Errorf("judged a setup it can't read: %s", out)
		}
	}
}

func TestReplaceInclude(t *testing.T) {
	for in, want := range map[string]string{
		"[include]\nfiles = a b\n":                               "[include]\nfiles=X\n",
		"[x]\nfiles=1\n[include]\nFiles: a\n  b\n[y]\nfiles=2\n": "[x]\nfiles=1\n[include]\nfiles=X\n[y]\nfiles=2\n",
		"[x]\n": "[x]\n",
	} {
		if got := string(replaceInclude([]byte(in), "X")); got != want {
			t.Errorf("%q = %q", in, got)
		}
	}
}
