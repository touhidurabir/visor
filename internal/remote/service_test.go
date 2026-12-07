package remote_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/touhidurabir/visor/internal/remote"
)

// services is a server with a stand-in systemd: known are the units it has.
func services(t *testing.T, known, start string) (b *remote.Bridge, dir string) {
	t.Helper()
	dir = t.TempDir()
	proc := filepath.Join(dir, "proc")
	if err := os.MkdirAll(proc, 0o755); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
echo "$*" >> ` + dir + `/calls
case "$1" in
cat) for u in ` + known + `; do [ "$3" = "$u" ] && exit 0; done; exit 1 ;;
is-active) if [ -f ` + dir + `/active ]; then echo active; exit 0; fi; if [ -f ` + dir + `/failed ]; then echo failed; else echo inactive; fi; exit 3 ;;
--no-ask-password) ` + start + ` ;;
esac
`
	for name, body := range map[string]string{"systemctl": script, "journalctl": "#!/bin/sh\necho \"journal $*\" >> " + dir + "/calls\ni=0; while [ $i -lt 30 ]; do i=$((i+1)); echo \"line $i\"; done\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c, _ := connect(t, []string{"VISOR_BRIDGE_BIN=" + dir, "VISOR_BRIDGE_PROC=" + proc})
	b, err := remote.StartBridge(context.Background(), c, remote.BridgeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return b, dir
}

func calls(dir string) string {
	b, _ := os.ReadFile(filepath.Join(dir, "calls"))
	return string(b)
}

const etcConf = "/etc/supervisor/supervisord.conf"

func TestStartUnit(t *testing.T) {
	for _, c := range []struct{ known, want string }{{"supervisor supervisord", "supervisor"}, {"supervisord", "supervisord"}} {
		b, dir := services(t, c.known, "touch $(dirname $0)/active")
		s, err := b.StartUnit(context.Background(), etcConf)
		if err != nil || s.Unit != c.want || s.State != "active" {
			t.Fatalf("%v %+v", err, s)
		}
		if !strings.Contains(calls(dir), "--no-ask-password start "+c.want+"\n") {
			t.Errorf("%s", calls(dir))
		}
		// It runs: a second click starts nothing.
		if s, err := b.StartUnit(context.Background(), etcConf); err != nil || s.State != "active" || strings.Count(calls(dir), "start ") != 1 {
			t.Errorf("%v %+v\n%s", err, s, calls(dir))
		}
	}
}

func TestStartUnitWithoutOne(t *testing.T) {
	b, dir := services(t, "''", "touch $(dirname $0)/active")
	if s, err := b.StartUnit(context.Background(), etcConf); err != nil || s.Unit != "" || s.State != "" || strings.Contains(calls(dir), "start") {
		t.Errorf("%v %+v", err, s)
	}
}

// supervisord runs, though its socket file is gone: never a second one.
func TestStartUnitNeverASecond(t *testing.T) {
	b, dir := services(t, "supervisor", "touch $(dirname $0)/active")
	p := filepath.Join(dir, "proc", "812")
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(p, "cmdline"), []byte("/usr/bin/python3\x00/usr/bin/supervisord\x00-n\x00-c\x00"+etcConf+"\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	if s, err := b.StartUnit(context.Background(), etcConf); err != nil || s.State != "running" || calls(dir) != "" {
		t.Errorf("%v %+v %s", err, s, calls(dir))
	}
	for _, style := range []string{"-nc\x00" + etcConf, "-c" + etcConf, "--configuration=" + etcConf, "-c\x00../etc/supervisor/supervisord.conf"} {
		if err := os.WriteFile(filepath.Join(p, "cmdline"), []byte("/usr/bin/python3\x00-m\x00supervisor.supervisord\x00"+style+"\x00"), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Symlink("/usr", filepath.Join(p, "cwd"))
		if s, err := b.StartUnit(context.Background(), etcConf); err != nil || s.State != "running" || calls(dir) != "" {
			t.Errorf("%q isn't seen: %v %+v", style, err, s)
		}
	}
	if s, err := b.StartUnit(context.Background(), "/srv/other.conf"); err != nil || s.State != "active" {
		t.Errorf("another config's: %v %+v", err, s)
	}
}

func TestStartUnitThatFails(t *testing.T) {
	b, dir := services(t, "supervisor", "touch $(dirname $0)/failed; echo 'Job for supervisor.service failed'; exit 1")
	s, err := b.StartUnit(context.Background(), etcConf)
	if !strings.Contains(calls(dir), "journal -u supervisor --since @") {
		t.Errorf("an earlier run's lines are in it too:\n%s", calls(dir))
	}
	if err != nil || s.State != "failed" || len(s.Journal) != 21 || s.Journal[0] != "Job for supervisor.service failed" || s.Journal[20] != "line 30" {
		t.Errorf("%v %+v", err, s)
	}
}

// While systemctl works, everything else on the connection goes on.
func TestStartUnitDoesNotBlock(t *testing.T) {
	b, _ := services(t, "supervisor", "sleep 3; touch $(dirname $0)/active")
	done := make(chan remote.UnitState, 1)
	go func() {
		s, _ := b.StartUnit(context.Background(), etcConf)
		done <- s
	}()
	time.Sleep(500 * time.Millisecond)
	for i := range 20 {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		if err := b.Ping(ctx); err != nil {
			t.Fatalf("ping %d: %v", i, err)
		}
		cancel()
	}
	select {
	case <-done:
		t.Error("it finished before the pings: nothing was tested")
	default:
	}
	if s := <-done; s.State != "active" {
		t.Errorf("%+v", s)
	}
}

func TestCreateDir(t *testing.T) {
	b, _ := services(t, "supervisor", "true")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dir, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	good := filepath.Join(dir, "conf.d")
	if err := b.CreateDir(context.Background(), good); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(good); err != nil || !fi.IsDir() || fi.Mode().Perm() != 0o755 {
		t.Errorf("%v %v", err, fi)
	}
	for name, p := range map[string]string{
		"there already":      good,
		"no parent":          dir + "/a/b",
		"through a link":     dir + "/link/x",
		"a link is there":    dir + "/link",
		"relative":           "x",
		"dot dot":            dir + "/conf.d/../y",
		"a slash at the end": dir + "/z/",
		"two slashes":        "/" + dir + "/q",
		"nothing":            "",
	} {
		if err := b.CreateDir(context.Background(), p); err == nil {
			t.Errorf("%s: created %q", name, p)
		}
	}
	if es, _ := os.ReadDir(dir); len(es) != 2 {
		t.Errorf("%v", es)
	}
}
