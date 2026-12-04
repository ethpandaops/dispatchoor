package github

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/require"
)

const (
	testAppID          = 12345
	testInstallationID = 67890
)

// fakeGitHub records requests made to a fake GitHub API.
type fakeGitHub struct {
	t        *testing.T
	key      *rsa.PrivateKey
	tokenTTL time.Duration

	mu            sync.Mutex
	tokensMinted  int
	tokenBodies   []string
	dispatchAuths []string
	rateAuths     []string
}

func newFakeGitHub(t *testing.T, key *rsa.PrivateKey, tokenTTL time.Duration) (*fakeGitHub, *httptest.Server) {
	t.Helper()

	f := &fakeGitHub{t: t, key: key, tokenTTL: tokenTTL}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /app/installations/{id}/access_tokens", f.handleAccessToken)
	mux.HandleFunc("GET /rate_limit", f.handleRateLimit)
	mux.HandleFunc("POST /repos/{owner}/{repo}/actions/workflows/{workflow}/dispatches", f.handleDispatch)

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	return f, srv
}

func (f *fakeGitHub) handleAccessToken(w http.ResponseWriter, r *http.Request) {
	if r.PathValue("id") != fmt.Sprint(testInstallationID) {
		http.Error(w, "unknown installation", http.StatusNotFound)

		return
	}

	// The App JWT must be signed by the App's private key.
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		http.Error(w, "missing bearer JWT", http.StatusUnauthorized)

		return
	}

	claims := &jwt.RegisteredClaims{}

	_, err := jwt.ParseWithClaims(raw, claims, func(tok *jwt.Token) (any, error) {
		if _, ok := tok.Method.(*jwt.SigningMethodRSA); !ok {
			return nil, fmt.Errorf("unexpected signing method %v", tok.Header["alg"])
		}

		return &f.key.PublicKey, nil
	})
	if err != nil || claims.Issuer != fmt.Sprint(testAppID) {
		http.Error(w, "invalid JWT", http.StatusUnauthorized)

		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)

		return
	}

	f.mu.Lock()
	f.tokensMinted++
	n := f.tokensMinted
	f.tokenBodies = append(f.tokenBodies, string(body))
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)

	_ = json.NewEncoder(w).Encode(map[string]any{
		"token":      fmt.Sprintf("ghs_installation_token_%d", n),
		"expires_at": time.Now().Add(f.tokenTTL).UTC().Format(time.RFC3339),
	})
}

func (f *fakeGitHub) handleRateLimit(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.rateAuths = append(f.rateAuths, r.Header.Get("Authorization"))
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")

	_ = json.NewEncoder(w).Encode(map[string]any{
		"resources": map[string]any{
			"core": map[string]any{
				"limit":     5000,
				"remaining": 4999,
				"reset":     time.Now().Add(time.Hour).Unix(),
			},
		},
	})
}

func (f *fakeGitHub) handleDispatch(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.dispatchAuths = append(f.dispatchAuths, r.Header.Get("Authorization"))
	f.mu.Unlock()

	w.WriteHeader(http.StatusNoContent)
}

func generateKey(t *testing.T) (*rsa.PrivateKey, []byte) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	keyPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(key),
	})

	return key, keyPEM
}

func newTestAppClient(t *testing.T, keyPEM []byte, baseURL string) *client {
	t.Helper()

	c, err := NewAppClient(logrus.New(), testAppID, testInstallationID, keyPEM)
	require.NoError(t, err)

	ghc, ok := c.(*client)
	require.True(t, ok)

	ghc.baseURL = baseURL + "/"

	return ghc
}

func TestAppClientUsesInstallationToken(t *testing.T) {
	key, keyPEM := generateKey(t)
	fake, srv := newFakeGitHub(t, key, time.Hour)

	c := newTestAppClient(t, keyPEM, srv.URL)
	ctx := t.Context()

	require.NoError(t, c.Start(ctx))
	require.True(t, c.IsConnected(), c.ConnectionError())
	require.Equal(t, 4999, c.RateLimitRemaining())

	require.NoError(t, c.TriggerWorkflowDispatch(ctx, "org", "repo", "test.yml", "main", nil))

	fake.mu.Lock()
	defer fake.mu.Unlock()

	// One token serves both calls and is scoped to actions:write only.
	require.Equal(t, 1, fake.tokensMinted)
	require.JSONEq(t, `{"permissions":{"actions":"write"}}`, fake.tokenBodies[0])
	require.Equal(t, []string{"token ghs_installation_token_1"}, fake.rateAuths)
	require.Equal(t, []string{"token ghs_installation_token_1"}, fake.dispatchAuths)
}

func TestAppClientRefreshesTokenBeforeExpiry(t *testing.T) {
	key, keyPEM := generateKey(t)

	// Tokens that expire within a minute are refreshed on the next request.
	fake, srv := newFakeGitHub(t, key, 30*time.Second)

	c := newTestAppClient(t, keyPEM, srv.URL)
	ctx := t.Context()

	require.NoError(t, c.Start(ctx))
	require.True(t, c.IsConnected(), c.ConnectionError())
	require.NoError(t, c.TriggerWorkflowDispatch(ctx, "org", "repo", "test.yml", "main", nil))

	fake.mu.Lock()
	defer fake.mu.Unlock()

	require.Equal(t, 2, fake.tokensMinted)
	require.Equal(t, []string{"token ghs_installation_token_2"}, fake.dispatchAuths)
}

func TestAppClientRejectsInvalidKey(t *testing.T) {
	_, err := NewAppClient(logrus.New(), testAppID, testInstallationID, []byte("not a key"))
	require.Error(t, err)
}

func TestTokenClientUsesPAT(t *testing.T) {
	key, _ := generateKey(t)
	fake, srv := newFakeGitHub(t, key, time.Hour)

	c, ok := NewClient(logrus.New(), "pat_test_token").(*client)
	require.True(t, ok)

	c.baseURL = srv.URL + "/"
	ctx := t.Context()

	require.NoError(t, c.Start(ctx))
	require.True(t, c.IsConnected(), c.ConnectionError())
	require.NoError(t, c.TriggerWorkflowDispatch(ctx, "org", "repo", "test.yml", "main", nil))

	fake.mu.Lock()
	defer fake.mu.Unlock()

	require.Zero(t, fake.tokensMinted)
	require.Equal(t, []string{"Bearer pat_test_token"}, fake.rateAuths)
	require.Equal(t, []string{"Bearer pat_test_token"}, fake.dispatchAuths)
}
