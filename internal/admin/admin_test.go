package admin

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// programs is a folder with only the programs a script may run, so a script
// that runs any other one fails its test.
func programs(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range allowed[runtime.GOOS] {
		if p, err := exec.LookPath(name); err == nil {
			if err := os.Symlink(p, filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	return dir
}

// sh runs an operation's script as the tester, with stand-ins for launchctl,
// systemctl and the like first in its PATH. Never as root.
func sh(t *testing.T, o Op, standIns ...string) Result {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("never as root")
	}
	cmd := exec.Command("/bin/sh", append([]string{"-c", wrap(o.body), "visor"}, o.args...)...)
	cmd.Env = []string{"PATH=" + strings.Join(append(standIns, programs(t)), ":")}
	out, _ := cmd.CombinedOutput()
	r, ok := result(string(out))
	if !ok {
		t.Fatalf("no exit line: %s", out)
	}
	return r
}

type info struct {
	mode fs.FileMode
	uid  uint32
}

func (i info) Name() string       { return "" }
func (i info) Size() int64        { return 0 }
func (i info) Mode() fs.FileMode  { return i.mode }
func (i info) ModTime() time.Time { return time.Time{} }
func (i info) IsDir() bool        { return i.mode.IsDir() }
func (i info) Sys() any           { return &syscall.Stat_t{Uid: i.uid} }

func TestRootOnly(t *testing.T) {
	dir := info{fs.ModeDir | 0o755, 0}
	base := map[string]info{"/": dir, "/a": dir, "/a/b": dir, "/a/b/f": {0o644, 0}}
	with := func(path string, i info) func(string) (fs.FileInfo, error) {
		return func(p string) (fs.FileInfo, error) {
			if p == path {
				return i, nil
			}
			if i, ok := base[p]; ok {
				return i, nil
			}
			return nil, fs.ErrNotExist
		}
	}
	if err := rootOnly("/a/b/f", 0, with("", info{})); err != nil {
		t.Error(err)
	}
	for name, c := range map[string]struct {
		path string
		at   string
		i    info
	}{
		"group can write":    {"/a/b/f", "/a/b", info{fs.ModeDir | 0o775, 0}},
		"others can write":   {"/a/b/f", "/a", info{fs.ModeDir | fs.ModeSticky | 0o777, 0}},
		"another owner":      {"/a/b/f", "/a", info{fs.ModeDir | 0o755, 501}},
		"the file is theirs": {"/a/b/f", "/a/b/f", info{0o644, 501}},
		"a symlink":          {"/a/b/f", "/a/b", info{fs.ModeSymlink | 0o755, 0}},
		"dot dot":            {"/a/../a/b/f", "", info{}},
		"relative":           {"a/b", "", info{}},
		"control character":  {"/a/b\n", "", info{}},
		"missing":            {"/a/x", "", info{}},
	} {
		if err := rootOnly(c.path, 0, with(c.at, c.i)); err == nil {
			t.Errorf("%s: allowed", name)
		}
	}
	if runtime.GOOS == "darwin" {
		for in, want := range map[string]string{"/etc/x": "/private/etc/x", "/var/x": "/private/var/x", "/tmp": "/private/tmp", "/etcetera": "/etcetera"} {
			if got := realPath(in); got != want {
				t.Errorf("realPath(%s) = %s", in, got)
			}
		}
	}
}

// The shell's check gives the same answers, on real folders.
func TestScriptPathCheck(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	mk := func(name string, mode fs.FileMode) string {
		p := filepath.Join(dir, name)
		if err := os.Mkdir(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "f"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return filepath.Join(p, "f")
	}
	good := mk("good one", 0o755)
	group, other := mk("group", 0o775), mk("other", 0o757)
	if err := os.Symlink(filepath.Dir(good), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	me := itoa(os.Getuid())
	if base := rootOnly(dir, os.Getuid(), os.Lstat); base != nil {
		t.Skipf("the temp folder itself isn't closed: %v", base) // /tmp on Linux
	}
	for _, c := range []struct {
		path, owner string
		want        bool
	}{
		{good, me, true},
		{good, "0", false}, // the tester's, not root's
		{group, me, false},
		{other, me, false},
		{filepath.Join(dir, "link", "f"), me, false},
		{filepath.Join(dir, "good one", "missing"), me, false},
		{dir + "/group/../good one/f", me, false},
		{dir + "//good one/f", me, false},
		{"good one/f", me, false},
		{"", me, false},
		{"/", me, true},
	} {
		r := sh(t, Op{body: `root_only "$1" "$2"`, args: []string{c.path, c.owner}})
		if (r.Code == 0) != c.want {
			t.Errorf("root_only %q %s = %+v, want %v", c.path, c.owner, r, c.want)
		}
	}
}

var nasty = []string{"it's", `"`, "$(touch x)", "`touch x`", "a b  c", "-rf", "ü«»", "", "*", "\\", "%s", "; exit 9", "VISOR-EXIT:0"}

func TestResult(t *testing.T) {
	for out, want := range map[string]struct {
		r  Result
		ok bool
	}{
		"hello\n\nVISOR-EXIT:25\n":           {Result{25, "hello"}, true},
		"VISOR-EXIT:0\n":                     {Result{0, ""}, true},
		"VISOR-EXIT:0\nmore\n\nVISOR-EXIT:7": {Result{7, "VISOR-EXIT:0\nmore"}, true},
		"hello":                              {Result{0, "hello"}, false},
		"x VISOR-EXIT:0":                     {Result{0, "x VISOR-EXIT:0"}, false},
		"\nVISOR-EXIT:zero":                  {Result{0, "VISOR-EXIT:zero"}, false},
	} {
		if r, ok := result(out); r != want.r || ok != want.ok {
			t.Errorf("%q = %+v, %v", out, r, ok)
		}
	}
}

// A command that reads its input can't swallow the rest of the script, and
// a script that fails says its code.
func TestWrap(t *testing.T) {
	r := sh(t, Op{body: "read -r line\necho after >&2\nreturn 25"})
	if r.Code != 25 || r.Output != "after" {
		t.Errorf("%+v", r)
	}
	if r := sh(t, Op{body: "exit 3"}); r.Code != 3 {
		t.Errorf("%+v", r)
	}
}

// Nothing outside this package can ask for the administrator.
func TestOnlyAdminPackageElevates(t *testing.T) {
	root := "../.."
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (strings.HasPrefix(d.Name(), ".") && d.Name() != ".." || d.Name() == "node_modules" || d.Name() == "admin") {
			if p != root {
				return fs.SkipDir
			}
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, bad := range []string{"administrator privileges", `"pkexec"`, `/pkexec"`, "osascript"} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s mentions %s", p, bad)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSystemRunnerRefusesWithoutAWindow(t *testing.T) {
	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		t.Skip("there may be one here, and tests never raise it")
	}
	if _, err := System().Run(context.Background(), Op{}, nil); !errors.Is(err, ErrNoWindow) {
		t.Error(err)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
