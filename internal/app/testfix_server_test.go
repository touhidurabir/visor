//go:build server

package app

import (
	"errors"
	"testing"

	"github.com/touhidurabir/visor/internal/admin"
)

// The build the UI tests use can't raise the real password window.
func TestServerBuildHasNoWindow(t *testing.T) {
	t.Setenv("VISOR_TEST_ADMIN", "")
	h := realFixHost()
	if h.admin != admin.StandIn("") || h.prefix != "/nonexistent" {
		t.Fatalf("%+v", h)
	}
	if _, err := h.admin.Run(t.Context(), admin.Op{}, nil); !errors.Is(err, admin.ErrNoWindow) {
		t.Error(err)
	}
}
