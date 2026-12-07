package fix

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/touhidurabir/visor/internal/procs"
	"github.com/touhidurabir/visor/internal/supervisor"
	"github.com/touhidurabir/visor/internal/supervisor/supervisortest"
)

func sh(script string) command { return command{Cmd{Path: "/bin/sh", Args: []string{"-c", script}}} }

func planOf(actions ...action) Plan {
	p := Plan{ID: Setup}
	for i, a := range actions {
		p.add(Step{Title: "step " + strconv.Itoa(i+1)}, a)
	}
	return p.seal()
}

// events collects progress.
type events struct {
	mu  sync.Mutex
	all []Progress
}

func (e *events) add(p Progress) { e.mu.Lock(); e.all = append(e.all, p); e.mu.Unlock() }

func TestRunStepsInOrder(t *testing.T) {
	dir := t.TempDir()
	var e events
	r := Run(context.Background(), planOf(sh("echo one"), sh("echo two >&2; exit 3"), sh("touch "+dir+"/three")), Env{}, e.add)
	if r.Err == nil || r.Step != "step 2" || r.Output != "one\ntwo" {
		t.Errorf("%+v", r)
	}
	if _, err := os.Stat(dir + "/three"); err == nil {
		t.Error("the third step ran after the second failed")
	}
	if last := e.all[len(e.all)-1]; last.State != "failed" || last.Step != 1 || last.Fix != Setup {
		t.Errorf("%+v", last)
	}
}

func TestRunStreamsWithoutFlooding(t *testing.T) {
	var e events
	begin := time.Now()
	r := Run(context.Background(), planOf(sh("i=0; while [ $i -lt 20000 ]; do i=$((i+1)); echo line number $i; done")), Env{}, e.add)
	if r.Err != nil || len(r.Output) > keepOutput || !strings.HasSuffix(r.Output, "line number 20000") {
		t.Fatalf("err %v, %d bytes kept", r.Err, len(r.Output))
	}
	if most := int(time.Since(begin)/emitEvery) + 5; len(e.all) > most {
		t.Errorf("%d events, want at most %d", len(e.all), most)
	}
	shown := ""
	for _, p := range e.all {
		if n := strings.Count(p.Output, "\n") + 1; n > keepLines {
			t.Errorf("an event with %d lines", n)
		}
		if p.Output != "" {
			shown = p.Output
		}
	}
	if !strings.HasSuffix(shown, "line number 20000") {
		t.Errorf("the last line never arrived: %q", shown)
	}
}

func TestCancelReachesChildren(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for range 100 {
			if b, _ := os.ReadFile(dir + "/pid"); len(b) > 1 {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		cancel()
	}()
	begin := time.Now()
	r := Run(ctx, planOf(sh("/bin/sh -c 'echo $$ > "+dir+"/pid; while :; do sleep 0.1; done' & wait")), Env{}, func(Progress) {})
	if !errors.Is(r.Err, context.Canceled) || time.Since(begin) > 5*time.Second {
		t.Fatalf("%v after %s", r.Err, time.Since(begin))
	}
	b, _ := os.ReadFile(dir + "/pid")
	pid, _ := strconv.Atoi(strings.TrimSpace(string(b)))
	for range 50 {
		if _, err := procs.StartTime(context.Background(), pid); err != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("the command's child %d still runs", pid)
}

// supervisord becomes a daemon: its child may hold the output open after
// the command has ended.
func TestRunDoesNotWaitForADaemon(t *testing.T) {
	begin := time.Now()
	r := Run(context.Background(), planOf(sh("(sleep 30 &) ; echo started")), Env{}, func(Progress) {})
	if r.Err != nil || r.Output != "started" || time.Since(begin) > 10*time.Second {
		t.Errorf("%+v after %s", r, time.Since(begin))
	}
}

func TestRunEnvironment(t *testing.T) {
	c := sh(`echo "$HOMEBREW_NO_AUTO_UPDATE$NONINTERACTIVE$HOMEBREW_NO_ASK$HOMEBREW_NO_ENV_HINTS $PATH"; cat; echo end`)
	c.Env = brewEnv
	r := Run(context.Background(), planOf(c), Env{Path: []string{"/usr/bin", "/bin"}}, func(Progress) {})
	if r.Output != "1111 /usr/bin:/bin\nend" {
		t.Errorf("%q", r.Output)
	}
}

func TestRunTimeout(t *testing.T) {
	c := sh("sleep 30")
	c.Timeout = 200 * time.Millisecond
	if r := Run(context.Background(), planOf(c), Env{}, func(Progress) {}); !errors.Is(r.Err, context.DeadlineExceeded) {
		t.Errorf("%+v", r)
	}
}

func TestMoveAside(t *testing.T) {
	log := filepath.Join(t.TempDir(), "supervisord.log")
	day := time.Now().Format("2006-01-02")
	for _, want := range []string{log + ".root-" + day, log + ".root-" + day + "-2"} {
		if err := os.WriteFile(log, []byte(want), 0o400); err != nil {
			t.Fatal(err)
		}
		if r := Run(context.Background(), planOf(moveAside{[]string{log, log + ".gone"}}), Env{}, func(Progress) {}); r.Err != nil {
			t.Fatal(r.Err)
		}
		if b, err := os.ReadFile(want); err != nil || string(b) != want {
			t.Errorf("%s: %q, %v", want, b, err)
		}
	}
}

// writeSlow is a program that needs some seconds to stop, as a queue
// worker does.
func writeSlow(t *testing.T, seconds string) (string, supervisortest.Program) {
	t.Helper()
	dir := t.TempDir()
	script := "#!/bin/sh\ntrap 'sleep " + seconds + "; exit 0' TERM\nwhile :; do sleep 0.2; done\n"
	if err := os.WriteFile(dir+"/slow.sh", []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return dir, supervisortest.Program{Name: "slow", Command: dir + "/slow.sh", Extra: map[string]string{"stopwaitsecs": "60"}}
}

func TestStopOwnWaitsForPrograms(t *testing.T) {
	dir, prog := writeSlow(t, "8")
	i := supervisortest.Start(t, prog)
	i.WaitFor(t, "slow", supervisor.StateRunning)
	if err := os.Remove(i.Socket()); err != nil { // as a cleanup of /tmp does
		t.Fatal(err)
	}
	ps, _ := procs.List(context.Background())
	alive := procs.Using(ps, i.ConfigPath(), procs.Cwd)
	if len(alive) != 1 {
		t.Fatalf("%+v", alive)
	}
	started, err := procs.StartTime(context.Background(), alive[0].PID)
	if err != nil {
		t.Fatal(err)
	}
	// Somebody else has its number by now: no signal.
	if r := Run(context.Background(), planOf(stopOwn{alive[0].PID, "another time"}), Env{}, func(Progress) {}); r.Err != nil {
		t.Fatal(r.Err)
	}
	if _, err := procs.StartTime(context.Background(), alive[0].PID); err != nil {
		t.Fatal("it was stopped although it isn't the process that was shown")
	}
	// A start beside it is refused.
	if r := Run(context.Background(), planOf(startOnce{Conf: i.ConfigPath(), Cmd: Cmd{Path: "/usr/bin/touch", Args: []string{dir + "/started"}}}), Env{}, func(Progress) {}); !errors.Is(r.Err, ErrAlive) {
		t.Fatalf("%+v", r)
	}
	if r := Run(context.Background(), planOf(stopOwn{alive[0].PID, started}), Env{}, func(Progress) {}); r.Err != nil {
		t.Fatal(r.Err)
	}
	ps, _ = procs.List(context.Background())
	for _, p := range ps {
		if strings.Contains(p.Command, dir) {
			t.Errorf("left running: %+v", p)
		}
	}
	if _, err := os.Stat(dir + "/started"); err == nil {
		t.Error("a second one was started")
	}
}
