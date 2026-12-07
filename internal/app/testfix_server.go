//go:build server

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/touhidurabir/visor/internal/admin"
	"github.com/touhidurabir/visor/internal/doctor"
)

// testFixHost: the server build (UI tests) never reaches the real Homebrew
// or launchd. VISOR_TEST_BREW is the folder of a stand-in Homebrew, and
// VISOR_TEST_ARCH=amd64 makes this an Intel Mac.
func testFixHost(h fixHost) fixHost {
	h.prefix = os.Getenv("VISOR_TEST_BREW")
	if h.prefix == "" {
		h.prefix = "/nonexistent"
	}
	h.arm = os.Getenv("VISOR_TEST_ARCH") != "amd64"
	h.devTools = func() bool { return os.Getenv("VISOR_TEST_DEVTOOLS") != "no" }
	h.installDevTools = func() error { return errors.New("not in this build") }
	h.loaded = func(context.Context) bool { return false }
	// VISOR_TEST_ADMIN (allow, dismiss, deny) plays the administrator, whose
	// supervisord is the tester's; VISOR_TEST_JOB is its launchd job.
	h.admin = admin.StandIn(os.Getenv("VISOR_TEST_ADMIN"))
	h.root = os.Getuid()
	h.systemJob = func(context.Context, int) string { return os.Getenv("VISOR_TEST_JOB") }
	return h
}

// testFind is where the server build looks for supervisord: with a
// stand-in Homebrew, only there.
func testFind(real func() (string, string, error)) func() (string, string, error) {
	prefix := os.Getenv("VISOR_TEST_BREW")
	if prefix == "" {
		return real
	}
	return doctor.FindIn(func() []string { return []string{filepath.Join(prefix, "bin")} })
}
