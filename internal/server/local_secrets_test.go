package server

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalSecretRoundTripCreatesLocalKey(t *testing.T) {
	app := newTestApp(t)
	defer app.Close()

	cipherText, nonce, err := app.encryptLocalSecret("ghp_example_secret_token")
	if err != nil {
		t.Fatalf("encryptLocalSecret: %v", err)
	}
	if _, err := os.Stat(app.localSecretKeyPath()); err != nil {
		t.Fatalf("expected local.key to be created: %v", err)
	}
	got, err := app.decryptLocalSecret(cipherText, nonce)
	if err != nil {
		t.Fatalf("decryptLocalSecret: %v", err)
	}
	if got != "ghp_example_secret_token" {
		t.Fatalf("got %q, want %q", got, "ghp_example_secret_token")
	}
}

func TestLocalSecretFallsBackToLegacyAssistantKey(t *testing.T) {
	app := newTestApp(t)
	defer app.Close()

	legacyPath := app.legacySecretKeyPath()
	if err := os.MkdirAll(filepath.Dir(legacyPath), 0700); err != nil {
		t.Fatalf("mkdir secrets: %v", err)
	}
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		t.Fatalf("rand key: %v", err)
	}
	if err := os.WriteFile(legacyPath, key, 0600); err != nil {
		t.Fatalf("write legacy key: %v", err)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("aes cipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("gcm: %v", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		t.Fatalf("rand nonce: %v", err)
	}
	cipherText := gcm.Seal(nil, nonce, []byte("ghp_legacy_encrypted_token"), nil)

	got, err := app.decryptLocalSecret(cipherText, nonce)
	if err != nil {
		t.Fatalf("decryptLocalSecret with legacy key: %v", err)
	}
	if got != "ghp_legacy_encrypted_token" {
		t.Fatalf("got %q, want %q", got, "ghp_legacy_encrypted_token")
	}
}

func TestAssistantRoutesRemovedWhileAPITokensWork(t *testing.T) {
	app := newTestApp(t)
	adminJWT := tokenForRole(t, app, "admin")

	if res := requestJSON(t, app, http.MethodGet, "/api/v1/assistant/status", adminJWT, nil); res.Code != http.StatusNotFound {
		t.Fatalf("expected /api/v1/assistant/status to return 404, got %d body=%s", res.Code, res.Body.String())
	}

	apiToken := createAPITokenForTest(t, app, adminJWT, map[string]any{"name": "ci-client", "scope": "read"})
	if res := requestJSON(t, app, http.MethodGet, "/api/v1/services", apiToken, nil); res.Code != http.StatusOK {
		t.Fatalf("expected API token to call /api/v1/services, got %d body=%s", res.Code, res.Body.String())
	}
}
