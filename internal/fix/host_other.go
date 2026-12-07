//go:build !darwin

package fix

import (
	"context"
	"errors"
)

// A Mac's facts, on a computer that isn't one.

func AppleSilicon() bool          { return false }
func DevTools() bool              { return false }
func InstallDevTools() error      { return errors.New("only on a Mac") }
func Loaded(context.Context) bool { return false }

// BrewLabels are the names Homebrew gives supervisord's launchd job.
var BrewLabels = []string{"homebrew.mxcl.supervisor", "sh.brew.supervisor"}

// SystemJob is empty: there is no launchd here.
func SystemJob(context.Context, int) string { return "" }
