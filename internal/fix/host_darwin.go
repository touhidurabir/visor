package fix

import (
	"context"
	"os"
	"os/exec"
	"time"

	"golang.org/x/sys/unix"
)

// AppleSilicon reports this Mac's chip. The Intel build of Visor can run on
// Apple Silicon too, so it asks the system and not runtime.GOARCH.
func AppleSilicon() bool {
	v, err := unix.SysctlUint32("hw.optional.arm64")
	return err == nil && v == 1
}

// DevTools reports whether Apple's developer tools are installed.
func DevTools() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "/usr/bin/xcode-select", "-p").Run() == nil
}

// InstallDevTools opens Apple's own installer for them.
func InstallDevTools() error {
	return exec.Command("/usr/bin/xcode-select", "--install").Run()
}

// BrewLabels are the names Homebrew gives supervisord's launchd job.
var BrewLabels = []string{"homebrew.mxcl.supervisor", "sh.brew.supervisor"}

// Loaded reports whether launchd has Homebrew's supervisord for this user.
func Loaded(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for _, l := range BrewLabels {
		if exec.CommandContext(ctx, "/bin/launchctl", "print", "gui/"+itoa(os.Getuid())+"/"+l).Run() == nil {
			return true
		}
	}
	return false
}
