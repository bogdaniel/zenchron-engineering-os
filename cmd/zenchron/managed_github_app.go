package main

import (
	"bytes"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// managedGitHubAppEnvironmentKeys are every role's App settings, in role order.
var managedGitHubAppEnvironmentKeys = func() []string {
	var keys []string
	for _, role := range gitHubRoles {
		appID, installationID, privateKeyPath := role.environmentKeys()
		keys = append(keys, appID, installationID, privateKeyPath)
	}
	return keys
}()

type managedGitHubAppError struct {
	message string
	cause   error
}

func (err managedGitHubAppError) Error() string { return err.message }

func (err managedGitHubAppError) Unwrap() error { return err.cause }

func valueFreeGitHubAppError(message string, cause error) error {
	return managedGitHubAppError{message: message, cause: cause}
}

// normalizeManagedGitHubAppEnvironment validates every configured role, then copies its key into the managed home. It
// returns only configured roles' settings, and refuses a partial role or two roles sharing an App, installation or key.
func normalizeManagedGitHubAppEnvironment(home string, environment map[string]string) (map[string]string, bool, error) {
	// Refused settings must leave nothing behind, so the roles are checked together before any key is copied.
	if err := validateGitHubAppRoles(func(key string) string { return strings.TrimSpace(environment[key]) }); err != nil {
		return nil, false, err
	}
	normalized := map[string]string{}
	var keys []managedGitHubAppKey
	for _, role := range gitHubRoles {
		appIDKey, installationIDKey, privateKeyPathKey := role.environmentKeys()
		appID := strings.TrimSpace(environment[appIDKey])
		installationID := strings.TrimSpace(environment[installationIDKey])
		keySource := strings.TrimSpace(environment[privateKeyPathKey])
		if appID == "" && installationID == "" && keySource == "" {
			continue
		}
		if appID == "" || installationID == "" || keySource == "" {
			return nil, false, fmt.Errorf("%s GitHub App setup requires the App ID, installation ID, and private-key file", role)
		}
		if !validGitHubID(appID) || !validGitHubID(installationID) {
			return nil, false, fmt.Errorf("%s GitHub App ID and installation ID must be positive integers", role)
		}
		key, err := readManagedGitHubAppKeySource(home, keySource)
		if err != nil {
			return nil, false, err
		}
		keys = append(keys, key)
		normalized[appIDKey], normalized[installationIDKey], normalized[privateKeyPathKey] = appID, installationID, key.path
	}
	if len(normalized) == 0 {
		return nil, false, nil
	}
	if err := validateGitHubAppRoles(func(key string) string { return normalized[key] }); err != nil {
		return nil, false, err
	}
	for _, key := range keys {
		if err := installManagedGitHubAppKey(home, key); err != nil {
			return nil, false, err
		}
	}
	return normalized, true, nil
}

// managedGitHubAppKey is a validated source key and the content-addressed path it is installed at in the managed home.
type managedGitHubAppKey struct {
	path        string
	fingerprint string
	data        []byte
}

// readManagedGitHubAppKeySource reads and validates a source key without writing anything.
func readManagedGitHubAppKeySource(home, sourcePath string) (managedGitHubAppKey, error) {
	source, err := os.OpenFile(sourcePath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return managedGitHubAppKey{}, valueFreeGitHubAppError("source GitHub App private key is unavailable", err)
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		return managedGitHubAppKey{}, valueFreeGitHubAppError("source GitHub App private key is unavailable", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || !managedOAuthPathOwnedByCurrentUser(info) {
		return managedGitHubAppKey{}, errors.New("source GitHub App key must be a private regular file owned by the current user")
	}
	data, err := io.ReadAll(io.LimitReader(source, maxGitHubAppPrivateKeySize+1))
	if err != nil {
		return managedGitHubAppKey{}, valueFreeGitHubAppError("source GitHub App private key is unreadable", err)
	}
	if len(data) > maxGitHubAppPrivateKeySize {
		return managedGitHubAppKey{}, errors.New("source GitHub App key exceeds the size limit")
	}
	key, err := parseGitHubAppPrivateKey(data)
	if err != nil {
		return managedGitHubAppKey{}, err
	}
	fingerprint := publicKeyFingerprint(key)
	path := filepath.Join(home, "github-app-"+fingerprint+".pem")
	return managedGitHubAppKey{path: path, fingerprint: fingerprint, data: data}, nil
}

// installManagedGitHubAppKey writes a validated key into the managed home, or verifies the copy already there.
func installManagedGitHubAppKey(home string, key managedGitHubAppKey) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return valueFreeGitHubAppError("managed GitHub App directory is unavailable", err)
	}
	if err := verifyManagedOAuthDirectory(home); err != nil {
		return valueFreeGitHubAppError("managed GitHub App directory is not private", err)
	}
	existing, err := os.Lstat(key.path)
	if errors.Is(err, os.ErrNotExist) {
		return writeManagedPrivateFile(home, filepath.Base(key.path), key.data)
	}
	if err != nil {
		return valueFreeGitHubAppError("managed GitHub App private key is inaccessible", err)
	}
	if !existing.Mode().IsRegular() || existing.Mode().Perm()&0o077 != 0 || !managedOAuthPathOwnedByCurrentUser(existing) {
		return errors.New("managed GitHub App key is not a private regular file owned by the current user")
	}
	managedKey, err := loadGitHubAppPrivateKey(key.path)
	if err != nil {
		return err
	}
	if publicKeyFingerprint(managedKey) != key.fingerprint {
		return errors.New("managed GitHub App key does not match its content fingerprint")
	}
	return nil
}

func publicKeyFingerprint(key *rsa.PrivateKey) string {
	encoded, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

func writeManagedPrivateFile(directory, name string, contents []byte) (returnErr error) {
	temporary, err := os.CreateTemp(directory, ".github-app-*.tmp")
	if err != nil {
		return valueFreeGitHubAppError("could not create a private GitHub App file", err)
	}
	temporaryPath := temporary.Name()
	defer func() {
		if err := os.Remove(temporaryPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			returnErr = errors.Join(returnErr, valueFreeGitHubAppError("could not remove temporary GitHub App file", err))
		}
	}()
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return valueFreeGitHubAppError("could not secure GitHub App file", err)
	}
	if _, err := io.Copy(temporary, bytes.NewReader(contents)); err != nil {
		temporary.Close()
		return valueFreeGitHubAppError("could not write GitHub App file", err)
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return valueFreeGitHubAppError("could not sync GitHub App file", err)
	}
	if err := temporary.Close(); err != nil {
		return valueFreeGitHubAppError("could not close GitHub App file", err)
	}
	if err := os.Rename(temporaryPath, filepath.Join(directory, name)); err != nil {
		return valueFreeGitHubAppError("could not activate GitHub App file", err)
	}
	dir, err := os.Open(directory)
	if err != nil {
		return valueFreeGitHubAppError("could not open managed GitHub App directory", err)
	}
	defer dir.Close()
	if err := dir.Sync(); err != nil {
		return valueFreeGitHubAppError("could not sync managed GitHub App directory", err)
	}
	return nil
}

func launchAgentGitHubAppEnvironment(contents []byte) (map[string]string, error) {
	environment, err := launchAgentEnvironmentValues(contents)
	if err != nil {
		return nil, err
	}
	settings := make(map[string]string, len(managedGitHubAppEnvironmentKeys))
	for _, key := range managedGitHubAppEnvironmentKeys {
		settings[key] = environment[key]
	}
	return settings, nil
}

func sameGitHubAppEnvironment(left, right map[string]string) bool {
	for _, key := range managedGitHubAppEnvironmentKeys {
		if left[key] != right[key] {
			return false
		}
	}
	return true
}

func valueFreeEnvironmentError(err error) error {
	return valueFreeGitHubAppError("managed GitHub App settings could not be applied", err)
}
