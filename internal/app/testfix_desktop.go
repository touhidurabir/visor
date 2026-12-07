//go:build !server

package app

// testFixHost: the desktop app asks the real computer.
func testFixHost(h fixHost) fixHost { return h }

// testFind: the desktop app looks on the login PATH.
func testFind(real func() (string, string, error)) func() (string, string, error) { return real }
