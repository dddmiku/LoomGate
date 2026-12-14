package taskproviders

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
	"workbuddy2api/internal/accountvault"
	"workbuddy2api/internal/auth"
	"workbuddy2api/internal/pool"
	"workbuddy2api/internal/taskengine"
)

func TestRefreshAttemptCrashHelper(t *testing.T) {
	root := os.Getenv("LOOMGATE_REFRESH_CRASH_ROOT")
	if root == "" {
		t.Skip("isolated subprocess helper")
	}
	p := pool.New("")
	defer p.Close()
	a := keepaliveAccount(t, root, "synthetic-crash", "cn")
	p.Add(a)
	v, err := accountvault.Open(filepath.Join(root, "secure"))
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	var calls atomic.Int32
	adapter, err := NewAccounts(p, nil, "workbuddy", time.Hour, AccountsOptions{RefreshVault: v, Refresh: func(ctx context.Context, s *auth.Auth) (auth.TokenUpdate, error) {
		if calls.Add(1) == 1 {
			return auth.TokenUpdate{AccessToken: s.AccessToken, RefreshToken: s.RefreshToken, ExpiresAt: s.ExpiresAt}, nil
		}
		if err := os.WriteFile(filepath.Join(root, "entered"), []byte("second-attempt-entered"), 0600); err != nil {
			return auth.TokenUpdate{}, err
		}
		<-ctx.Done()
		return auth.TokenUpdate{}, ctx.Err()
	}})
	if err != nil {
		t.Fatal(err)
	}
	e := keepaliveEngine(t, filepath.Join(root, "engine.json"), "workbuddy", adapter)
	defer e.Close()
	if runKeepalive(t, e, "workbuddy", a.UID).Status != taskengine.StatusSucceeded {
		t.Fatal("control failed")
	}
	if _, err = e.Submit(taskengine.Request{ProviderID: "workbuddy", TaskKey: "keepalive", AccountIDs: []string{a.UID}}); err != nil {
		t.Fatal(err)
	}
	<-time.After(time.Minute)
}
