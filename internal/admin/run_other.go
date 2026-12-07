//go:build !darwin && !linux

package admin

import "context"

// System has no way to ask here.
func System() Runner { return none{} }

type none struct{}

func (none) Run(context.Context, Op, func(string)) (Result, error) { return Result{}, ErrNoWindow }

// CanAsk reports whether configs can be saved as the administrator: only on
// Linux. On a Mac Visor's root scripts write no files.
func CanAsk() bool { return false }
