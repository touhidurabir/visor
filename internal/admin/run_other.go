//go:build !darwin

package admin

import "context"

// System has no way to ask here.
func System() Runner { return none{} }

type none struct{}

func (none) Run(context.Context, Op, func(string)) (Result, error) { return Result{}, ErrNoWindow }
