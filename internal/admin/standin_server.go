//go:build server

package admin

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// StandIn plays the administrator in the server build (UI tests), which has
// no other: nothing there can raise the real window. It does to the
// tester's own supervisord what the scripts do to root's.
func StandIn(mode string) Runner { return standIn(mode) }

type standIn string

func (s standIn) Run(_ context.Context, o Op, _ func(string)) (Result, error) {
	switch s {
	case "allow":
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
		return Result{}, s.restart(o.args[2])
	}
	return Result{}, errors.New("the stand-in doesn't know " + o.name)
}

// restart opens the socket the test closed and asks supervisord to restart.
func (standIn) restart(socket string) error {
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
