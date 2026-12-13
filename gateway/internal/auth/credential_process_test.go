package auth

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Run with inherited stdio: test subprocesses never print credential values.
func TestCredentialProcessHelper(t *testing.T) {
	if os.Getenv("LOOMGATE_CREDENTIAL_HELPER") != "1" {
		return
	}
	path, ready, result := os.Getenv("LOOMGATE_CREDENTIAL_PATH"), os.Getenv("LOOMGATE_CREDENTIAL_READY"), os.Getenv("LOOMGATE_CREDENTIAL_RESULT")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal("helper failed to read fixture")
	}
	a, err := Parse(raw)
	if err != nil {
		t.Fatal("helper failed to parse fixture")
	}
	a.FilePath = path
	before := a.CredentialRevision()
	if err := os.WriteFile(ready, []byte("ready"), 0600); err != nil {
		t.Fatal(err)
	}
	err = a.CommitTokenUpdate(before, TokenUpdate{AccessToken: rand.Text(), RefreshToken: rand.Text(), ExpiresAt: time.Now().Add(time.Hour).Unix()})
	status := "committed"
	if err != nil {
		if !errors.Is(err, ErrCredentialFileChanged) {
			t.Fatal("helper returned an unexpected commit error")
		}
		status = "conflict"
	} else if persisted, err := a.PersistedRevision(); err != nil || persisted != a.CredentialRevision() {
		t.Fatal("successful subprocess commit returned a different memory/disk generation")
	}
	if err := os.WriteFile(result, []byte(status), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCredentialProcessCASHasOneWinner(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "workbuddy-fixture.json")
	a := &Auth{UID: "synthetic-process", AccessToken: rand.Text(), RefreshToken: rand.Text(), FilePath: path, ExpiresAt: time.Now().Add(time.Minute).Unix()}
	if err := a.SaveAtomic(); err != nil {
		t.Fatal(err)
	}
	unlock, err := LockCredentialFile(path)
	if err != nil {
		t.Fatal(err)
	}
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var commands []*exec.Cmd
	var results []string
	for _, name := range []string{"a", "b"} {
		ready, result := filepath.Join(dir, name+".ready"), filepath.Join(dir, name+".result")
		cmd := exec.Command(exe, "-test.run=^TestCredentialProcessHelper$", "-test.timeout=15s")
		cmd.Env = append(os.Environ(), "LOOMGATE_CREDENTIAL_HELPER=1", "LOOMGATE_CREDENTIAL_PATH="+path,
			"LOOMGATE_CREDENTIAL_READY="+ready, "LOOMGATE_CREDENTIAL_RESULT="+result)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		commands = append(commands, cmd)
		t.Cleanup(func() {
			if cmd.ProcessState == nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
			}
		})
		deadline := time.NewTimer(5 * time.Second)
		ticker := time.NewTicker(5 * time.Millisecond)
		waiting := true
		for waiting {
			if _, err := os.Stat(ready); err == nil {
				break
			}
			select {
			case <-ticker.C:
			case <-deadline.C:
				waiting = false
			}
		}
		ticker.Stop()
		deadline.Stop()
		if !waiting {
			t.Fatal("child did not reach commit")
		}
		if _, err := os.Stat(result); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("cross-process writer passed a held file lock")
		}
		results = append(results, result)
	}
	unlock()
	locked = false
	winners := 0
	for i, cmd := range commands {
		if err := cmd.Wait(); err != nil {
			t.Fatal("child commit failed")
		}
		raw, err := os.ReadFile(results[i])
		if err != nil {
			t.Fatal(err)
		}
		if string(raw) == "committed" {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("cross-process CAS winners=%d, expected one", winners)
	}
	if _, err := a.PersistedRevision(); err != nil {
		t.Fatal(err)
	}
}

func TestCredentialRefreshCommitFailureDoesNotPublish(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workbuddy-fixture.json")
	a := &Auth{UID: "synthetic-failure", AccessToken: rand.Text(), RefreshToken: rand.Text(), FilePath: path, ExpiresAt: time.Now().Add(time.Minute).Unix()}
	if err := a.SaveAtomic(); err != nil {
		t.Fatal(err)
	}
	before := a.CredentialRevision()
	err := a.RefreshOnce(func(*Auth) (TokenUpdate, error) {
		// Corruption is a deterministic filesystem failure with no permission
		// assumptions; it must never be replaced by a refresh response.
		if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
			return TokenUpdate{}, err
		}
		return TokenUpdate{AccessToken: rand.Text(), ExpiresAt: time.Now().Add(time.Hour).Unix()}, nil
	})
	if err == nil || a.CredentialRevision() != before {
		t.Fatal("uncommitted refresh became visible")
	}
	raw, err := os.ReadFile(path)
	if err != nil || json.Valid(raw) {
		t.Fatal("refresh erased evidence of the corrupted file")
	}
}
