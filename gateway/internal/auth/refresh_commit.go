package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strconv"
	"strings"
)

var ErrCredentialRevisionConflict = errors.New("credential_revision_conflict")
var ErrCredentialFileChanged = errors.New("credential_file_changed")

// CredentialRevision is an opaque comparison key; never includes raw tokens
// in task state or logs. It also binds the original file and realm identity.
func (a *Auth) CredentialRevision() string {
	s := a.Snapshot()
	return credentialDigest(s, s.FilePath)
}

func credentialDigest(s *Auth, path string) string {
	h := sha256.New()
	for _, v := range []string{s.UID, s.AccessToken, s.RefreshToken, s.Domain, s.realm, path, s.DeviceToken, strconv.FormatInt(s.ExpiresAt, 10)} {
		h.Write([]byte(v))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// CommitTokenUpdate persists the new credentials before publishing them to
// readers. CAS prevents a slow refresh from overwriting concurrent re-login.
// The short filesystem commit holds the credential lock; network I/O never does.
func (a *Auth) CommitTokenUpdate(expected string, update TokenUpdate) error {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	unlock, err := LockCredentialFile(a.Snapshot().FilePath)
	if err != nil {
		return errors.New("credential_lock_failed")
	}
	defer unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	next := a.snapshotLocked()
	if next.CredentialRevision() != expected {
		return ErrCredentialRevisionConflict
	}
	stored, err := readPersisted(next.FilePath)
	if err != nil || stored.CredentialRevision() != expected {
		return ErrCredentialFileChanged
	}
	if strings.TrimSpace(update.AccessToken) == "" || update.ExpiresAt <= 0 {
		return errors.New("credential_update_invalid")
	}
	next.AccessToken = update.AccessToken
	if update.RefreshToken != "" {
		next.RefreshToken = update.RefreshToken
	}
	if update.Domain != "" {
		next.Domain = update.Domain
	}
	next.ExpiresAt = update.ExpiresAt
	if next.realm == "" {
		next.realm = ResolveRealm("", next.Domain)
	}
	if err := saveSnapshot(next); err != nil {
		return errors.New("credential_save_failed")
	}
	a.publishLocked(next)
	return nil
}

func (a *Auth) publishLocked(next *Auth) {
	a.AccessToken, a.RefreshToken = next.AccessToken, next.RefreshToken
	a.Domain, a.ExpiresAt, a.realm = next.Domain, next.ExpiresAt, next.realm
	a.DeviceToken, a.EnterpriseID, a.Nickname = next.DeviceToken, next.EnterpriseID, next.Nickname
	a.persistedFingerprint = credentialDigest(next, "")
	a.persistedPath = next.FilePath
}

func sameFileIdentity(first, second *Auth) bool {
	return first.FilePath == second.FilePath && first.UID == second.UID &&
		normalizeRealm(ResolveRealm(first.realm, first.Domain)) == normalizeRealm(ResolveRealm(second.realm, second.Domain))
}

// adoptPersisted checks existing credentials before exchange and discards a
// stale response after independent login. Re-read under the writer lock,
// validate identity, and update this Auth without creating or writing a file.
func (a *Auth) adoptPersisted(before *Auth) error {
	a.saveMu.Lock()
	defer a.saveMu.Unlock()
	unlock, err := LockCredentialFile(before.FilePath)
	if err != nil {
		return errors.New("credential_lock_failed")
	}
	defer unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	current := a.snapshotLocked()
	if current.CredentialRevision() != before.CredentialRevision() {
		return nil
	}
	stored, err := readPersisted(before.FilePath)
	if err != nil || !sameFileIdentity(current, stored) {
		return ErrCredentialFileChanged
	}
	a.publishLocked(stored)
	return nil
}

// PersistedRevision checks the actual safe account file, not the in-memory
// expiry alone. Raw bytes are cleared and parse/file errors never escape.
func (a *Auth) PersistedRevision() (string, error) {
	s := a.Snapshot()
	unlock, err := LockCredentialFile(s.FilePath)
	if err != nil {
		return "", errors.New("credential_lock_failed")
	}
	defer unlock()
	parsed, err := readPersisted(s.FilePath)
	if err != nil {
		return "", err
	}
	return parsed.CredentialRevision(), nil
}

// The caller owns the stable sidecar lock, including reads on Windows where an
// open data handle can otherwise prevent a writer's atomic replacement.
func readPersisted(path string) (*Auth, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, os.ErrNotExist
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, errors.New("credential_file_unavailable")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, errors.New("credential_file_unavailable")
	}
	defer func() {
		for i := range raw {
			raw[i] = 0
		}
	}()
	parsed, err := Parse(raw)
	if err != nil {
		return nil, errors.New("credential_file_invalid")
	}
	parsed.FilePath = path
	parsed.persistedPath = path
	return parsed, nil
}
