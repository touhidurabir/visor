package remote

import (
	"context"
	"encoding/json"
)

// UnitState is how supervisord's service is after StartUnit. Unit is ""
// when systemd has none (or there is no systemd), and State is then
// "running" when a supervisord with the config runs all the same. Journal
// is what the service said lately.
type UnitState struct {
	Unit    string   `json:"unit"`
	State   string   `json:"state"` // systemctl is-active: active, failed, …
	Journal []string `json:"journal"`
}

// StartUnit starts supervisord's service on the server, unless one with the
// config at conf runs already. The helper picks the service, supervisor or
// supervisord, by asking systemd: nothing here names a command.
func (b *Bridge) StartUnit(ctx context.Context, conf string) (UnitState, error) {
	req, err := json.Marshal(map[string]string{"conf": conf})
	if err != nil {
		return UnitState{}, err
	}
	f, err := b.request(ctx, 'Y', req)
	if err != nil {
		return UnitState{}, err
	}
	var s UnitState
	return s, json.Unmarshal(f.payload, &s)
}

// CreateDir creates one folder with mode 0755. The folder above it must
// exist, no part of the path may be a symlink, and nothing may be there.
func (b *Bridge) CreateDir(ctx context.Context, path string) error {
	_, err := b.request(ctx, 'K', []byte(path))
	return err
}
