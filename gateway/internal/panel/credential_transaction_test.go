package panel

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func pauseCredentialRead(t *testing.T, s *Server, at int32) (<-chan struct{}, func()) {
	t.Helper()
	paused, resume := make(chan struct{}), make(chan struct{})
	var loads atomic.Int32
	var once sync.Once
	release := func() { once.Do(func() { close(resume) }) }
	t.Cleanup(release)
	s.credsLoadHook = func() (Credentials, error) {
		doc, err := s.creds.Load()
		if loads.Add(1) == at {
			close(paused)
			<-resume
		}
		return doc, err
	}
	return paused, release
}

func awaitCredentialRead(t *testing.T, paused <-chan struct{}) {
	t.Helper()
	select {
	case <-paused:
	case <-time.After(3 * time.Second):
		t.Fatal("credential request did not reach the expected unlocked read seam")
	}
}

func awaitCredentialResponse(t *testing.T, done <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case result := <-done:
		return result
	case <-time.After(3 * time.Second):
		t.Fatal("credential request did not finish; possible transaction deadlock")
		return nil
	}
}

func credentialWriteHeaders(token string) map[string]string {
	return map[string]string{"Cookie": CookieName + "=" + token, "X-Admin-Request": "1"}
}

func TestCredentialTransactionLogoutPreservesCompletedPasswordRotation(t *testing.T) {
	h := newHarness(t)
	doc := h.writeCredentials()
	logoutToken, otherToken := h.token(doc), h.token(doc)
	paused, release := pauseCredentialRead(t, h.server, 2)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- h.do(http.MethodPost, "/api/auth/logout", `{}`, credentialWriteHeaders(logoutToken)) }()
	awaitCredentialRead(t, paused)
	newPassword := rand.Text()
	body, _ := json.Marshal(map[string]any{"current": "secret-password", "username": "wbadmin", "password": newPassword, "confirm": newPassword})
	changed := h.do(http.MethodPost, "/api/auth/password", string(body), credentialWriteHeaders(otherToken))
	afterChange, err := h.server.creds.Load()
	if err != nil || changed.Code != 200 || ReadSessionAt(afterChange, otherToken, h.clock.Now()) != nil {
		t.Fatal("fixture failed to complete a password rotation before the delayed logout")
	}
	release()
	if response := awaitCredentialResponse(t, done); response.Code != 200 {
		t.Fatal("delayed logout failed")
	}
	final, err := h.server.creds.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(newPassword, final.Password()) || VerifyPassword("secret-password", final.Password()) ||
		ReadSessionAt(final, otherToken, h.clock.Now()) != nil || ReadSessionAt(final, logoutToken, h.clock.Now()) != nil {
		t.Fatal("delayed logout restored an old password or management session")
	}
}

func TestCredentialTransactionIndependentServersMergeLogoutNonces(t *testing.T) {
	first, second := newHarness(t), newHarness(t)
	doc := first.writeCredentials()
	second.server.creds = &CredentialStore{Path: first.server.creds.Path}
	firstToken, secondToken := first.token(doc), first.token(doc)
	paused, release := pauseCredentialRead(t, first.server, 2)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- first.do(http.MethodPost, "/api/auth/logout", `{}`, credentialWriteHeaders(firstToken))
	}()
	awaitCredentialRead(t, paused)
	if response := second.do(http.MethodPost, "/api/auth/logout", `{}`, credentialWriteHeaders(secondToken)); response.Code != 200 {
		t.Fatal("second server logout failed")
	}
	release()
	if response := awaitCredentialResponse(t, done); response.Code != 200 {
		t.Fatal("first server logout failed")
	}
	final, err := second.server.creds.Load()
	if err != nil {
		t.Fatal(err)
	}
	if ReadSessionAt(final, firstToken, first.clock.Now()) != nil || ReadSessionAt(final, secondToken, first.clock.Now()) != nil {
		t.Fatal("concurrent logout lost a persisted revocation")
	}
}

func TestCredentialTransactionConcurrentPasswordChangeHasOneWinner(t *testing.T) {
	first, second := newHarness(t), newHarness(t)
	doc := first.writeCredentials()
	second.server.creds = &CredentialStore{Path: first.server.creds.Path}
	token := first.token(doc)
	firstPassword, winnerPassword := rand.Text(), rand.Text()
	encode := func(password string) string {
		raw, _ := json.Marshal(map[string]any{"current": "secret-password", "username": "wbadmin", "password": password, "confirm": password})
		return string(raw)
	}
	paused, release := pauseCredentialRead(t, first.server, 3)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- first.do(http.MethodPost, "/api/auth/password", encode(firstPassword), credentialWriteHeaders(token))
	}()
	awaitCredentialRead(t, paused)
	if response := second.do(http.MethodPost, "/api/auth/password", encode(winnerPassword), credentialWriteHeaders(token)); response.Code != 200 {
		t.Fatal("winning password change failed")
	}
	release()
	if response := awaitCredentialResponse(t, done); response.Code != http.StatusUnauthorized {
		t.Fatal("stale password mutation did not report its compare-and-swap conflict")
	}
	final, err := first.server.creds.Load()
	if err != nil || !VerifyPassword(winnerPassword, final.Password()) || ReadSessionAt(final, token, first.clock.Now()) != nil {
		t.Fatal("stale password mutation replaced the winning credentials")
	}
}
