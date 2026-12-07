package fix

import (
	"context"
	"os"
	"os/exec"
	"strings"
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

// SystemJob is the launchd job of the whole Mac that runs pid, "" when none
// does: it was started by hand. ok is false when launchd couldn't be asked.
func SystemJob(ctx context.Context, pid int) (label string, ok bool) {
	return jobOf(ctx, "system", pid)
}

// UserJob is the same among this user's own jobs.
func UserJob(ctx context.Context, pid int) (label string, ok bool) {
	return jobOf(ctx, "gui/"+itoa(os.Getuid()), pid)
}

func jobOf(ctx context.Context, domain string, pid int) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/launchctl", "print", domain).Output()
	if err != nil || !strings.Contains(string(out), "services = {") {
		return "", false
	}
	return jobIn(string(out), pid), true
}

// jobIn finds pid in launchctl's list: "  208   -   com.apple.x".
func jobIn(out string, pid int) string {
	for _, l := range strings.Split(out, "\n") {
		if w := strings.Fields(l); len(w) == 3 && w[0] == itoa(pid) {
			return w[2]
		}
	}
	return ""
}
