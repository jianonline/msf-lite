package server

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func (a *App) localSecretKeyPath() string {
	return filepath.Join(a.DataDir, "data", "secrets", "local.key")
}

func (a *App) legacySecretKeyPath() string {
	return filepath.Join(a.DataDir, "data", "secrets", "assistant.key")
}

func (a *App) localSecretKey() ([]byte, error) {
	readKey := func(path string) ([]byte, error) {
		key, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if len(key) != 32 {
			return nil, fmt.Errorf("local secret key has invalid length")
		}
		return key, nil
	}

	path := a.localSecretKeyPath()
	if key, err := readKey(path); err == nil {
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	// Preserve decryption compatibility for deployments that already encrypted
	// secrets (e.g. GitHub PAT) using the legacy key file.
	if key, err := readKey(a.legacySecretKeyPath()); err == nil {
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".local-key-*")
	if err != nil {
		return nil, err
	}
	temporaryPath := file.Name()
	defer func() { _ = os.Remove(temporaryPath) }()
	if err := file.Chmod(0600); err != nil {
		_ = file.Close()
		return nil, err
	}
	if _, err := file.Write(key); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	if err := os.Link(temporaryPath, path); err == nil {
		return key, nil
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	return readKey(path)
}

func (a *App) encryptLocalSecret(value string) ([]byte, []byte, error) {
	key, err := a.localSecretKey()
	if err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, err
	}
	return gcm.Seal(nil, nonce, []byte(value), nil), nonce, nil
}

func (a *App) decryptLocalSecret(cipherText, nonce []byte) (string, error) {
	key, err := a.localSecretKey()
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	plain, err := gcm.Open(nil, nonce, cipherText, nil)
	return string(plain), err
}
