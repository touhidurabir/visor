//go:build server

package admin

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// StandIn plays the administrator in the server build (UI tests), which has
// no other: nothing there can raise the real window. It does to the
// tester's own supervisord and folders what the scripts do to root's.
// VISOR_TEST_PREFIX is the folder that stands for the system: the package
// brings <prefix>/supervisord.conf.
func StandIn(mode string) Runner { return standIn(mode) }

type standIn string

func (s standIn) Run(_ context.Context, o Op, line func(string)) (Result, error) {
	switch s {
	case "allow":
	case "locked":
		if o.name == "setup" {
			return Result{Code: CodeInstall, Output: "E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 4120 (unattended-upgr)"}, nil
		}
	case "dismiss":
		return Result{}, ErrDismissed
	case "deny":
		return Result{}, ErrNotAllowed
	default:
		return Result{}, ErrNoWindow
	}
	time.Sleep(700 * time.Millisecond) // long enough to see it wait
	switch o.name {
	case "takeover":
		pid, _ := strconv.Atoi(o.args[0])
		_ = syscall.Kill(pid, syscall.SIGTERM)
		for range 200 {
			if syscall.Kill(pid, 0) != nil {
				return Result{}, nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		return Result{Code: CodeGone}, nil
	case "restart":
		return Result{}, restartAt(o.args[2])
	case "setup":
		return s.setup(line)
	case "start-unit":
		return started(exec.Command("supervisord", "-c", o.args[1]))
	case "change-conf":
		if err := os.WriteFile(o.args[0], o.files[0], 0o600); err != nil {
			return Result{}, err
		}
		line(MarkStep + "1")
		return Result{}, restartAt(filepath.Join(filepath.Dir(o.args[0]), "s.sock"))
	case "change-files":
		return changeLike(o)
	}
	return Result{}, errors.New("the stand-in doesn't know " + o.name)
}

func started(cmd *exec.Cmd) (Result, error) {
	if out, err := cmd.CombinedOutput(); err != nil {
		return Result{Code: CodeGone, Output: string(out)}, nil
	}
	return Result{}, nil
}

func (standIn) setup(line func(string)) (Result, error) {
	dir := os.Getenv("VISOR_TEST_PREFIX")
	conf := filepath.Join(dir, "supervisord.conf")
	for _, l := range []string{"Reading package lists...", "The following NEW packages will be installed:", "  supervisor", "Setting up supervisor (4.2.5-1ubuntu0.1) ..."} {
		line(l)
		time.Sleep(500 * time.Millisecond)
	}
	packaged, err := os.ReadFile(filepath.Join(dir, "packaged.conf"))
	if err != nil {
		return Result{}, err
	}
	real, err := exec.LookPath("supervisord")
	if err != nil {
		return Result{}, err
	}
	line(MarkStep + "1")
	line(MarkOld + encode(packaged))
	next := strings.Replace(string(packaged), "[unix_http_server]\n", "[unix_http_server]\nchown="+strconv.Itoa(os.Getuid())+"\n", 1)
	if err := errors.Join(os.WriteFile(conf, []byte(next), 0o600), os.MkdirAll(filepath.Join(dir, "bin"), 0o755), os.Symlink(real, filepath.Join(dir, "bin", "supervisord"))); err != nil {
		return Result{}, err
	}
	line(MarkStep + "2")
	return started(exec.Command(real, "-c", conf))
}

// changeLike does what changeFiles does, in a folder the test shut.
func changeLike(o Op) (Result, error) {
	for i, a := 0, o.args[1:]; len(a) >= 4; i, a = i+1, a[4:] {
		kind, path := a[0], a[1]
		mode, _ := strconv.ParseUint(a[3], 8, 32)
		dir := filepath.Dir(path)
		fi, err := os.Stat(dir)
		if err != nil {
			return Result{Code: CodeUnsafe, Output: dir}, nil
		}
		if err := os.Chmod(dir, 0o755); err != nil {
			return Result{}, err
		}
		if kind == "delete" {
			err = os.Remove(path)
		} else {
			_ = os.Chmod(path, 0o644)
			if err = os.WriteFile(path, o.files[i], 0o644); err == nil && kind == "create" {
				err = os.Chmod(path, os.FileMode(mode))
			}
		}
		if err = errors.Join(err, os.Chmod(dir, fi.Mode())); err != nil {
			return Result{Code: CodeWrite, Output: err.Error()}, nil
		}
	}
	return Result{}, nil
}

// restartAt opens the socket the test closed and asks supervisord to restart.
func restartAt(socket string) error {
	if err := os.Chmod(socket, 0o700); err != nil {
		return err
	}
	c := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}}
	res, err := c.Post("http://localhost/RPC2", "text/xml", strings.NewReader(`<?xml version="1.0"?><methodCall><methodName>supervisor.restart</methodName></methodCall>`))
	if err != nil {
		return err
	}
	time.Sleep(3 * time.Second)
	return res.Body.Close()
}
