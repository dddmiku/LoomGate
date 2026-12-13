package auth_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"workbuddy2api/internal/auth"
	"workbuddy2api/internal/upstream"
)

type persistenceTransport func(*http.Request) (*http.Response, error)

func (f persistenceTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func persistenceAccount(t *testing.T) *auth.Auth {
	t.Helper()
	a := &auth.Auth{UID: "synthetic-account", AccessToken: rand.Text(), RefreshToken: rand.Text(),
		ExpiresAt: time.Now().Add(time.Minute).Unix(), FilePath: filepath.Join(t.TempDir(), "workbuddy-fixture.json")}
	if err := a.SaveAtomic(); err != nil {
		t.Fatal(err)
	}
	return a
}

func persistenceResponse(access, refresh string) *http.Response {
	raw, _ := json.Marshal(map[string]any{"code": 0, "data": map[string]any{"accessToken": access, "refreshToken": refresh, "expiresIn": 7200}})
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(raw)))}
}

func assertPersistenceMatches(t *testing.T, a, want *auth.Auth) {
	t.Helper()
	disk, err := a.PersistedRevision()
	if err != nil || disk != want.CredentialRevision() || a.CredentialRevision() != disk {
		t.Fatal("persisted and in-flight credentials differ from the winning generation")
	}
}

func TestRefreshPersistenceClientReloginWinsAndUpdatesInflightIdentity(t *testing.T) {
	a := persistenceAccount(t)
	relogin := a.Snapshot()
	relogin.AccessToken, relogin.RefreshToken = rand.Text(), rand.Text()
	relogin.ExpiresAt = time.Now().Add(time.Hour).Unix()
	client := &upstream.Client{ChatBaseCN: "https://fixture.invalid", HTTP: &http.Client{Transport: persistenceTransport(func(r *http.Request) (*http.Response, error) {
		if !strings.HasSuffix(r.URL.Path, "/token/refresh") {
			return nil, errors.New("unexpected fixture path")
		}
		// Exercise Client.RefreshToken -> Auth.RefreshOnceContext, exactly as
		// the inference route does, while a different writer completes login.
		if err := relogin.SaveAtomic(); err != nil {
			return nil, err
		}
		return persistenceResponse(rand.Text(), rand.Text()), nil
	})}}
	if err := client.RefreshToken(a); err != nil {
		t.Fatal(err)
	}
	assertPersistenceMatches(t, a, relogin)
	// Legacy callers still save after RefreshToken. A login that wins even
	// later must remain intact across that redundant save too.
	later := relogin.Snapshot()
	later.AccessToken, later.RefreshToken = rand.Text(), rand.Text()
	if err := later.SaveAtomic(); err != nil {
		t.Fatal(err)
	}
	if err := a.SaveAtomic(); err != nil {
		t.Fatal(err)
	}
	assertPersistenceMatches(t, a, later)
}

func TestRefreshPersistenceClientSuccessCommitsBeforeReturn(t *testing.T) {
	a := persistenceAccount(t)
	access, refresh := rand.Text(), rand.Text()
	client := &upstream.Client{ChatBaseCN: "https://fixture.invalid", HTTP: &http.Client{Transport: persistenceTransport(func(*http.Request) (*http.Response, error) {
		return persistenceResponse(access, refresh), nil
	})}}
	if err := client.RefreshToken(a); err != nil {
		t.Fatal(err)
	}
	current := a.Snapshot()
	if current.AccessToken != access || current.RefreshToken != refresh {
		t.Fatal("refresh did not publish the accepted token pair")
	}
	assertPersistenceMatches(t, a, current)
}

func TestRefreshPersistenceClientWaiterCancellationKeepsOwner(t *testing.T) {
	a := persistenceAccount(t)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	client := &upstream.Client{ChatBaseCN: "https://fixture.invalid", HTTP: &http.Client{Transport: persistenceTransport(func(*http.Request) (*http.Response, error) {
		close(started)
		<-release
		return persistenceResponse(rand.Text(), rand.Text()), nil
	})}}
	done := make(chan error, 1)
	go func() { done <- client.RefreshToken(a) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("owner did not enter exchange")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := client.RefreshTokenContext(ctx, a); !errors.Is(err, context.Canceled) {
		t.Fatal("waiting client lost independent cancellation")
	}
	unblock()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("owner failed to finish after waiter cancellation")
	}
	assertPersistenceMatches(t, a, a.Snapshot())
}

func TestRefreshPersistenceRemovedAccountIsNotResurrected(t *testing.T) {
	a := persistenceAccount(t)
	before := a.CredentialRevision()
	err := a.RefreshOnce(func(*auth.Auth) (auth.TokenUpdate, error) {
		if err := os.Remove(a.FilePath); err != nil {
			return auth.TokenUpdate{}, err
		}
		return auth.TokenUpdate{AccessToken: rand.Text(), ExpiresAt: time.Now().Add(time.Hour).Unix()}, nil
	})
	if err == nil || a.CredentialRevision() != before {
		t.Fatal("deleted account accepted a refresh or changed in-memory credentials")
	}
	if err := a.SaveAtomic(); err == nil {
		t.Fatal("redundant save recreated a removed account")
	}
	if _, err := os.Stat(a.FilePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("removed account file reappeared")
	}
}

func TestRefreshPersistenceParsedFileDeletedBeforeExchange(t *testing.T) {
	fixture := persistenceAccount(t)
	// Match cmd/signin: ReadFile -> Parse -> assign FilePath, without a prior
	// save on this Auth instance or the private LoadDir bookkeeping.
	raw, err := os.ReadFile(fixture.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	a, err := auth.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	a.FilePath = fixture.FilePath
	before := a.CredentialRevision()
	if err := os.Remove(fixture.FilePath); err != nil {
		t.Fatal(err)
	}
	calls := 0
	client := &upstream.Client{ChatBaseCN: "https://fixture.invalid", HTTP: &http.Client{Transport: persistenceTransport(func(*http.Request) (*http.Response, error) {
		calls++
		return nil, errors.New("fixture exchange must not run for a deleted account")
	})}}
	if err := client.RefreshToken(a); !errors.Is(err, auth.ErrCredentialFileChanged) {
		t.Fatal("deleted parsed account did not report a file conflict")
	}
	if calls != 0 || a.CredentialRevision() != before {
		t.Fatal("deleted account started a refresh or changed in-memory credentials")
	}
	if _, err := os.Stat(fixture.FilePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("pre-refresh initialization recreated a deleted parsed account")
	}
}

func TestRefreshPersistenceForeignIdentityIsNotAdopted(t *testing.T) {
	for _, identity := range []string{"uid", "realm"} {
		t.Run(identity, func(t *testing.T) {
			a := persistenceAccount(t)
			before := a.CredentialRevision()
			foreign := &auth.Auth{UID: a.UID, AccessToken: rand.Text(), RefreshToken: rand.Text(),
				ExpiresAt: time.Now().Add(time.Hour).Unix(), FilePath: a.FilePath}
			if identity == "uid" {
				foreign.UID = "different-account"
			} else {
				foreign.Domain = "www.workbuddy.ai"
				foreign.BackfillRealm()
			}
			err := a.RefreshOnce(func(*auth.Auth) (auth.TokenUpdate, error) {
				if err := foreign.SaveAtomic(); err != nil {
					return auth.TokenUpdate{}, err
				}
				return auth.TokenUpdate{AccessToken: rand.Text(), ExpiresAt: time.Now().Add(time.Hour).Unix()}, nil
			})
			if err == nil || a.CredentialRevision() != before {
				t.Fatal("refresh crossed account identity")
			}
			if err := a.SaveAtomic(); err == nil {
				t.Fatal("redundant save adopted a foreign account identity")
			}
			disk, err := foreign.PersistedRevision()
			if err != nil || disk != foreign.CredentialRevision() {
				t.Fatal("stale refresh overwrote foreign identity")
			}
		})
	}
}

func TestRefreshPersistenceParsedCredentialInitialSave(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"uid": "synthetic-new", "accessToken": rand.Text()})
	a, err := auth.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	a.FilePath = filepath.Join(t.TempDir(), "new-account.json")
	if err := a.SaveAtomic(); err != nil {
		t.Fatal(err)
	}
	assertPersistenceMatches(t, a, a.Snapshot())
}
