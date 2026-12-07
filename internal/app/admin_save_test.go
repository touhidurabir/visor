package app

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/touhidurabir/visor/internal/admin"
	"github.com/touhidurabir/visor/internal/apply"
	"github.com/touhidurabir/visor/internal/mcp"
	"github.com/touhidurabir/visor/internal/supervisor"
	"github.com/touhidurabir/visor/internal/supervisor/supervisortest"
)

// protected is a tab on a real supervisord whose config folder the tester
// can't write, with an administrator who can. asked counts the passwords.
type protected struct {
	tab   *Tab
	i     *supervisortest.Instance
	dir   string
	asked int
	// answer is what the window says; nil: the password was right.
	answer error
	last   []admin.Change
}

func protect(t *testing.T) *protected {
	t.Helper()
	i := supervisortest.Start(t, supervisortest.Sleeper)
	i.WaitFor(t, "sleeper", supervisor.StateRunning)
	rt, _ := newRuntimeWith(t, RuntimeOptions{ConfigPath: i.ConfigPath(), Interval: 100 * time.Millisecond})
	p := &protected{tab: newTab(rt, func(string, any) {}, ""), i: i, dir: filepath.Join(i.Dir(), "conf.d")}
	waitOverview(t, p.tab.Server, 10*time.Second, "connected", func(v OverviewView) bool { return v.Server.Health == "ok" })
	rt.saver = &adminSaver{canAsk: func() bool { return true }, rootOnly: func(path string) error {
		if strings.HasPrefix(path, p.dir) || path == i.ConfigPath() {
			return nil
		}
		return admin.ErrUnsafePath
	}, check: func(string, map[string][]byte) (string, bool) { return "", false }, do: p.do}
	p.shut(t)
	t.Cleanup(func() { _ = os.Chmod(p.dir, 0o700) })
	return p
}

func (p *protected) shut(t *testing.T) {
	t.Helper()
	es, _ := os.ReadDir(p.dir)
	for _, e := range es {
		if fi, err := e.Info(); err == nil {
			_ = os.Chmod(filepath.Join(p.dir, e.Name()), fi.Mode().Perm()&^0o200)
		}
	}
	if err := os.Chmod(p.dir, 0o500); err != nil {
		t.Fatal(err)
	}
}

func (p *protected) do(changes []admin.Change) (admin.Result, error) {
	p.asked++
	p.last = changes
	if _, err := admin.ChangeFiles(changes); err != nil {
		return admin.Result{}, err
	}
	if p.answer != nil {
		return admin.Result{}, p.answer
	}
	defer func() { _ = os.Chmod(p.dir, 0o500) }()
	_ = os.Chmod(p.dir, 0o700)
	for _, c := range changes {
		if c.Hash != "" {
			if old, err := os.ReadFile(c.Path); err != nil || apply.Hash(old) != c.Hash {
				return admin.Result{Code: admin.CodeChanged, Output: c.Path}, nil
			}
		}
		_ = os.Chmod(c.Path, 0o600)
		mode := c.Mode
		if mode == 0 {
			mode = 0o644
		}
		var err error
		if c.Content == nil {
			err = os.Remove(c.Path)
		} else if err = os.WriteFile(c.Path, c.Content, 0o600); err == nil {
			err = os.Chmod(c.Path, mode&^0o200)
		}
		if err != nil {
			return admin.Result{Code: admin.CodeWrite, Output: err.Error()}, nil
		}
	}
	return admin.Result{}, nil
}

const sleep2 = "[program:sleeper]\ncommand=sleep 4000\n"

func TestAdminSave(t *testing.T) {
	p := protect(t)
	path := filepath.Join(p.dir, "sleeper.ini")
	f, err := p.tab.Config.Read(path)
	if err != nil || !f.Writable || !f.Admin {
		t.Fatalf("%v %+v", err, f)
	}
	if v := p.tab.Config.Folder(); !v.Writable || !v.Admin {
		t.Fatalf("%+v", v)
	}
	res, err := p.tab.Config.Save(path, sleep2, f.Hash)
	if err != nil || p.asked != 1 || len(res.Changed) != 1 {
		t.Fatalf("%v, asked %d times, %+v", err, p.asked, res)
	}
	if b, _ := p.tab.Config.Backups(path); len(b) != 1 || b[0].Content != f.Content {
		t.Errorf("backups: %+v", b)
	}
	// The same content again is no outside change.
	if b, _ := os.ReadFile(path); string(b) != sleep2 {
		t.Errorf("%s", b)
	}
}

func TestAdminCreateRemoveRestoreKeepsTheMode(t *testing.T) {
	p := protect(t)
	secret := filepath.Join(p.dir, "secret.ini")
	if _, err := p.tab.Config.Create("secret.ini", "[program:secret]\ncommand=sleep 100\nenvironment=KEY=\"x\"\n"); err != nil || p.asked != 1 {
		t.Fatalf("%v, asked %d times", err, p.asked)
	}
	_ = os.Chmod(secret, 0o400) // root keeps it private
	if _, err := p.tab.Server.RemoveFromSupervisor(secret); err != nil || p.asked != 2 {
		t.Fatalf("%v, asked %d times", err, p.asked)
	}
	gone, err := p.tab.Config.RemovedFiles()
	if err != nil || len(gone) != 1 {
		t.Fatalf("%v %+v", err, gone)
	}
	if _, err := p.tab.Config.Restore(secret, gone[0].BackupID); err != nil || p.asked != 3 {
		t.Fatalf("%v, asked %d times", err, p.asked)
	}
	if p.last[0].Mode.Perm()&0o077 != 0 {
		t.Errorf("a private config came back with mode %o", p.last[0].Mode)
	}
}

func TestAdminImportAsksOnce(t *testing.T) {
	p := protect(t)
	items := []ImportItem{}
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		items = append(items, ImportItem{FileName: n + ".ini", Content: "[program:" + n + "]\ncommand=sleep 100\nautostart=false\n"})
	}
	p.answer = admin.ErrDismissed
	if _, err := p.tab.Config.Import(items, false); !errors.Is(err, ErrAskedInVain) || p.asked != 1 {
		t.Fatalf("%v, asked %d times", err, p.asked)
	}
	if es, _ := os.ReadDir(p.dir); len(es) != 1 {
		t.Errorf("something was written: %v", es)
	}
	p.answer, p.asked = nil, 0
	out, err := p.tab.Config.Import(items, true)
	if err != nil || p.asked != 1 || len(out) != 5 {
		t.Fatalf("%v, asked %d times, %+v", err, p.asked, out)
	}
	for _, r := range out {
		if !r.Written || r.Error != "" || !r.Started {
			t.Errorf("%+v", r)
		}
	}
}

func TestAdminImportTakenBack(t *testing.T) {
	p := protect(t)
	// Visor's own checks and the copy say yes, and supervisord says no.
	out, err := p.tab.Config.Import([]ImportItem{
		{FileName: "ok.ini", Content: "[program:ok]\ncommand=sleep 100\n"},
		{FileName: "bad.ini", Content: "[program:bad]\ncommand=sleep 100 %(ENV_NOBODY_HAS_THIS)s\n"},
	}, true)
	if err != nil || p.asked != 2 {
		t.Fatalf("%v, asked %d times, %+v", err, p.asked, out)
	}
	for _, r := range out {
		if r.Written || r.Started || !strings.Contains(r.Error, "took the new files out again") {
			t.Errorf("%+v", r)
		}
	}
	if es, _ := os.ReadDir(p.dir); len(es) != 1 {
		t.Errorf("%v", es)
	}
}

func TestAdminDismissedKeepsEverything(t *testing.T) {
	p := protect(t)
	p.answer = admin.ErrDismissed
	path := filepath.Join(p.dir, "sleeper.ini")
	f, _ := p.tab.Config.Read(path)
	if _, err := p.tab.Config.Save(path, sleep2, f.Hash); !errors.Is(err, ErrAskedInVain) || !strings.Contains(err.Error(), "password window was closed") {
		t.Errorf("save: %v", err)
	}
	if _, err := p.tab.Config.Create("new.ini", "[program:new]\ncommand=sleep 1\n"); !errors.Is(err, ErrAskedInVain) {
		t.Errorf("create: %v", err)
	}
	before := p.i.WaitFor(t, "sleeper", supervisor.StateRunning).PID
	if _, err := p.tab.Server.RemoveFromSupervisor(path); !errors.Is(err, ErrAskedInVain) {
		t.Errorf("remove: %v", err)
	}
	if now := p.i.WaitFor(t, "sleeper", supervisor.StateRunning).PID; now != before {
		t.Error("its program was stopped although the person said no")
	}
	if b, _ := p.tab.Config.Backups(path); len(b) != 0 {
		t.Errorf("backups of nothing: %+v", b)
	}
}

func TestAdminCheckedFirst(t *testing.T) {
	p := protect(t)
	p.tab.RT.saver.check = func(string, map[string][]byte) (string, bool) {
		return "Error: program section program:sleeper does not specify a command in section 'program:sleeper' (file: 'x')", true
	}
	path := filepath.Join(p.dir, "sleeper.ini")
	f, _ := p.tab.Config.Read(path)
	_, err := p.tab.Config.Save(path, sleep2, f.Hash)
	if !errors.Is(err, ErrCheckRefused) || p.asked != 0 || !strings.Contains(err.Error(), "save it anyway") {
		t.Fatalf("%v, asked %d times", err, p.asked)
	}
	// Another text is checked again; the same one goes through.
	if _, err := p.tab.Config.Save(path, sleep2+"; x\n", f.Hash); !errors.Is(err, ErrCheckRefused) || p.asked != 0 {
		t.Fatalf("%v, asked %d times", err, p.asked)
	}
	if _, err := p.tab.Config.Save(path, sleep2+"; x\n", f.Hash); err != nil || p.asked != 1 {
		t.Fatalf("%v, asked %d times", err, p.asked)
	}
}

func TestAdminUndoAsksAgain(t *testing.T) {
	p := protect(t)
	path := filepath.Join(p.dir, "sleeper.ini")
	f, _ := p.tab.Config.Read(path)
	_, err := p.tab.Config.Save(path, "[program:sleeper]\ncommand=sleep %(ENV_NOBODY_HAS_THIS)s\n", f.Hash)
	if !errors.Is(err, ErrRejected) || p.asked != 2 {
		t.Fatalf("%v, asked %d times", err, p.asked)
	}
	if b, _ := os.ReadFile(path); string(b) != f.Content {
		t.Errorf("not put back: %s", b)
	}
}

// An AI tool never raises a password window.
func TestMCPNeverAsks(t *testing.T) {
	p := protect(t)
	g := &tabTarget{t: p.tab.quiet(), name: "This computer"}
	path := filepath.Join(p.dir, "sleeper.ini")
	f, _ := g.t.Config.Read(path)
	if f.Writable || f.Admin || g.t.Config.Folder().Writable {
		t.Errorf("%+v %+v", f, g.t.Config.Folder())
	}
	for name, do := range map[string]func() (any, error){
		"save": func() (any, error) { return g.SaveConfig("x", mcp.SaveIn{Path: path, Content: sleep2, Hash: f.Hash}) },
		"create": func() (any, error) {
			return g.CreateConfig("x", mcp.CreateIn{FileName: "n.ini", Content: "[program:n]\ncommand=sleep 1\n"})
		},
		"remove": func() (any, error) { return g.RemoveConfig("x", mcp.PathIn{Path: path}) },
	} {
		if _, err := do(); !errors.Is(err, apply.ErrNotWritable) || !strings.Contains(err.Error(), "save it in Visor instead") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if p.asked != 0 {
		t.Errorf("asked %d times", p.asked)
	}
}

func TestAdminOnlyWhereItIsSafe(t *testing.T) {
	p := protect(t)
	link := filepath.Join(p.dir, "link.ini")
	_ = os.Chmod(p.dir, 0o700)
	if err := os.Symlink(filepath.Join(p.dir, "sleeper.ini"), link); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(p.dir, 0o500)
	s := p.tab.RT.saver
	if s.may(p.i.ConfigPath(), link) {
		t.Error("a link")
	}
	if s.may("/home/penny/supervisord.conf", filepath.Join(p.dir, "sleeper.ini")) {
		t.Error("a supervisord.conf of the person's chose the folder")
	}
	if s.may(p.i.ConfigPath(), "/somewhere/else.ini") {
		t.Error("a folder others can write")
	}
	if !s.may(p.i.ConfigPath(), filepath.Join(p.dir, "sleeper.ini")) || !s.may(p.i.ConfigPath(), filepath.Join(p.dir, "new.ini")) {
		t.Error("a file of root's alone")
	}
	if err := s.change(admin.Change{Path: p.dir + "/big.ini", Content: make([]byte, admin.MaxFile+1)}); !errors.Is(err, apply.ErrNotWritable) || p.asked != 0 {
		t.Errorf("too big: %v", err)
	}
	s.canAsk = func() bool { return false } // a Mac
	if s.may(p.i.ConfigPath(), filepath.Join(p.dir, "sleeper.ini")) {
		t.Error("on a Mac")
	}
	var none *adminSaver // a server's tab
	if none.may(p.i.ConfigPath(), filepath.Join(p.dir, "sleeper.ini")) {
		t.Error("on a server")
	}
}
