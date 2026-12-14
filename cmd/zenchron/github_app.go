package main

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxGitHubAppPrivateKeySize = 64 << 10

type gitHubAppAuth struct {
	// ponytail: one installation per control plane; select an installation per repository for multi-org support.
	appID          string
	installationID string
	privateKeyPath string

	mu         sync.Mutex
	privateKey *rsa.PrivateKey
	token      string
	expiresAt  time.Time
	// installationInfo is the installation's reported permissions, read at installationRead (#720).
	installationInfo    gitHubInstallation
	installationRead    time.Time
	installationFailure error
	installationFailed  time.Time

	// identityMu guards the App identity and reachable repositories, read at identityRead (cached like the
	// installation). It is taken before mu, never while mu is held.
	identityMu      sync.Mutex
	identityInfo    gitHubAppIdentity
	identityRead    time.Time
	identityFailure error
	identityFailed  time.Time
}

// gitHubRole is one purpose-specific control-plane GitHub identity. Each configured role is its own GitHub App with
// its own gitHubAppAuth, so token caches, refresh and installation reads never cross roles.
type gitHubRole string

const (
	gitHubRoleEngineering gitHubRole = "engineering"
	gitHubRoleReview      gitHubRole = "review"
	gitHubRoleIntegration gitHubRole = "integration"
)

var gitHubRoles = []gitHubRole{gitHubRoleEngineering, gitHubRoleReview, gitHubRoleIntegration}

// environmentKeys names the role's App ID, installation ID and private-key path settings. Engineering keeps the
// unprefixed names existing installations use.
func (role gitHubRole) environmentKeys() (appID, installationID, privateKeyPath string) {
	prefix := "ZENCHRON_GITHUB_"
	if role != gitHubRoleEngineering {
		prefix += strings.ToUpper(string(role)) + "_"
	}
	return prefix + "APP_ID", prefix + "INSTALLATION_ID", prefix + "APP_PRIVATE_KEY_PATH"
}

func newGitHubAppAuthFromEnv() *gitHubAppAuth {
	return gitHubAppAuthFor(gitHubRoleEngineering, os.Getenv)
}

func gitHubAppAuthFor(role gitHubRole, lookup func(string) string) *gitHubAppAuth {
	appIDKey, installationIDKey, privateKeyPathKey := role.environmentKeys()
	appID := strings.TrimSpace(lookup(appIDKey))
	installationID := strings.TrimSpace(lookup(installationIDKey))
	privateKeyPath := strings.TrimSpace(lookup(privateKeyPathKey))
	if appID == "" && installationID == "" && privateKeyPath == "" {
		return nil
	}
	return &gitHubAppAuth{appID: appID, installationID: installationID, privateKeyPath: privateKeyPath}
}

// validateGitHubAppRoles refuses a partially configured role, and two roles sharing an App ID, an installation or a
// private key, since either would let one identity act as another. Messages name roles, never configured values.
func validateGitHubAppRoles(lookup func(string) string) error {
	owners := map[string]gitHubRole{}
	for _, role := range gitHubRoles {
		auth := gitHubAppAuthFor(role, lookup)
		if auth == nil {
			continue
		}
		if !auth.configured() {
			return fmt.Errorf("the %s GitHub App needs its App ID, installation ID and private-key path together", role)
		}
		// An unreadable key fails when the role is used; here it is compared by path.
		keyIdentity := "path:" + filepath.Clean(auth.privateKeyPath)
		if key, err := loadGitHubAppPrivateKey(auth.privateKeyPath); err == nil {
			keyIdentity = "key:" + publicKeyFingerprint(key)
		}
		for _, shared := range []struct{ kind, value string }{
			{"App ID", "app:" + canonicalGitHubID(auth.appID)}, {"installation", "installation:" + canonicalGitHubID(auth.installationID)},
			{"private key", keyIdentity},
		} {
			if other, taken := owners[shared.value]; taken {
				return fmt.Errorf("the %s and %s GitHub identities share one %s; each role needs its own GitHub App", other, role, shared.kind)
			}
			owners[shared.value] = role
		}
	}
	return nil
}

func (auth *gitHubAppAuth) configured() bool {
	return auth.appID != "" && auth.installationID != "" && auth.privateKeyPath != ""
}

func (auth *gitHubAppAuth) configurationFingerprint() string {
	if !auth.configured() {
		return ""
	}
	key, err := loadGitHubAppPrivateKey(auth.privateKeyPath)
	if err != nil {
		return ""
	}
	digest := sha256.Sum256([]byte(auth.appID + "\x00" + auth.installationID + "\x00" + publicKeyFingerprint(key)))
	return hex.EncodeToString(digest[:])
}

// forgetToken drops a cached installation token GitHub refused, and the installation report read alongside it, so the
// next request re-mints instead of reusing a revoked token until it expires. A token minted since is kept.
func (auth *gitHubAppAuth) forgetToken(token string) {
	auth.mu.Lock()
	defer auth.mu.Unlock()
	if token == "" || auth.token != token {
		return
	}
	auth.token, auth.expiresAt, auth.installationRead = "", time.Time{}, time.Time{}
}

func (auth *gitHubAppAuth) accessToken(ctx context.Context, client gitHubClient) (string, error) {
	auth.mu.Lock()
	defer auth.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !auth.configured() {
		return "", fmt.Errorf("GitHub App authentication needs app ID, installation ID, and private-key path")
	}
	if time.Now().Before(auth.expiresAt) {
		return auth.token, nil
	}
	if !validGitHubID(auth.appID) || !validGitHubID(auth.installationID) {
		return "", fmt.Errorf("GitHub App ID and installation ID must be positive integers")
	}
	jwt, err := auth.signedJWT()
	if err != nil {
		return "", err
	}
	path := "/app/installations/" + auth.installationID + "/access_tokens"
	body, err := client.requestBytesWithToken(ctx, http.MethodPost, path, "application/vnd.github+json", nil,
		[]byte("{}"), jwt)
	if err != nil {
		var response gitHubHTTPError
		if errors.As(err, &response) && response.statusCode == http.StatusNotFound {
			return "", fmt.Errorf("GitHub App installation not found: %w", err)
		}
		return "", fmt.Errorf("create GitHub installation token: %w", err)
	}
	var response struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return "", fmt.Errorf("decode GitHub installation token: %w", err)
	}
	if response.Token == "" || len(response.Token) > 4096 || strings.ContainsAny(response.Token, "\r\n") ||
		!response.ExpiresAt.After(time.Now().Add(time.Minute)) {
		return "", fmt.Errorf("GitHub returned an invalid or near-expired installation token")
	}
	auth.token = response.Token
	auth.expiresAt = response.ExpiresAt.Add(-time.Minute)
	return auth.token, nil
}

// actorLogin names the GitHub account this client writes as: the personal token's owner, which takes precedence as in
// requestBytes, or else the App's bot account.
func (client gitHubClient) actorLogin(ctx context.Context) (string, error) {
	if client.token == "" && client.appAuth != nil {
		return client.appAuth.botLogin(ctx, client)
	}
	body, err := client.requestBytes(ctx, http.MethodGet, "/user", "application/vnd.github+json", nil, nil)
	if err != nil {
		return "", fmt.Errorf("read the GitHub token owner: %w", err)
	}
	var user struct {
		Login string `json:"login"`
	}
	if err := json.Unmarshal(body, &user); err != nil || user.Login == "" {
		return "", fmt.Errorf("GitHub returned an unreadable token owner")
	}
	return user.Login, nil
}

// authoredBy reports whether this client's own account opened pull; an unknown account counts as someone else.
func (client gitHubClient) authoredBy(ctx context.Context, pull gitHubPullRequest) bool {
	login, err := client.actorLogin(ctx)
	return err == nil && strings.EqualFold(login, pull.User.Login)
}

// botLogin reads the App's slug with its JWT; GitHub attributes installation-token writes to "<slug>[bot]".
func (auth *gitHubAppAuth) botLogin(ctx context.Context, client gitHubClient) (string, error) {
	auth.mu.Lock()
	defer auth.mu.Unlock()
	if !auth.configured() || !validGitHubID(auth.appID) {
		return "", fmt.Errorf("the GitHub App is not fully configured")
	}
	jwt, err := auth.signedJWT()
	if err != nil {
		return "", err
	}
	body, err := client.requestBytesWithToken(ctx, http.MethodGet, "/app", "application/vnd.github+json", nil, nil, jwt)
	if err != nil {
		return "", fmt.Errorf("read the GitHub App: %w", err)
	}
	var app struct {
		Slug string `json:"slug"`
	}
	if err := json.Unmarshal(body, &app); err != nil || app.Slug == "" {
		return "", fmt.Errorf("GitHub returned an unreadable App")
	}
	return app.Slug + "[bot]", nil
}

// signedJWT loads the private key once and signs a fresh App JWT; the caller holds auth.mu.
func (auth *gitHubAppAuth) signedJWT() (string, error) {
	if auth.privateKey == nil {
		key, err := loadGitHubAppPrivateKey(auth.privateKeyPath)
		if err != nil {
			return "", err
		}
		auth.privateKey = key
	}
	return auth.jwt(time.Now())
}

func (auth *gitHubAppAuth) jwt(now time.Time) (string, error) {
	encode := base64.RawURLEncoding.EncodeToString
	header := encode([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(struct {
		IssuedAt int64  `json:"iat"`
		Expires  int64  `json:"exp"`
		Issuer   string `json:"iss"`
	}{IssuedAt: now.Add(-time.Minute).Unix(), Expires: now.Add(9 * time.Minute).Unix(), Issuer: auth.appID})
	if err != nil {
		return "", err
	}
	unsigned := header + "." + encode(claims)
	digest := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, auth.privateKey, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign GitHub App JWT: %w", err)
	}
	return unsigned + "." + encode(signature), nil
}

func loadGitHubAppPrivateKey(path string) (*rsa.PrivateKey, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, valueFreeGitHubAppError("GitHub App private key is unreadable", err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, valueFreeGitHubAppError("GitHub App private key is unreadable", err)
	}
	if !info.Mode().IsRegular() || info.Size() > maxGitHubAppPrivateKeySize {
		return nil, fmt.Errorf("GitHub App private key must be a regular file no larger than %d bytes", maxGitHubAppPrivateKeySize)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("GitHub App private key must not be readable or writable by group or other users")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxGitHubAppPrivateKeySize+1))
	if err != nil {
		return nil, valueFreeGitHubAppError("GitHub App private key is unreadable", err)
	}
	if len(data) > maxGitHubAppPrivateKeySize {
		return nil, fmt.Errorf("GitHub App private key must be a regular file no larger than %d bytes", maxGitHubAppPrivateKeySize)
	}
	return parseGitHubAppPrivateKey(data)
}

func parseGitHubAppPrivateKey(data []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("GitHub App private key is not PEM encoded")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		if key.N.BitLen() < 2048 {
			return nil, fmt.Errorf("GitHub App RSA private key must be at least 2048 bits")
		}
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse GitHub App private key: %w", err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("GitHub App private key must use RSA")
	}
	if key.N.BitLen() < 2048 {
		return nil, fmt.Errorf("GitHub App RSA private key must be at least 2048 bits")
	}
	return key, nil
}

// canonicalGitHubID writes a numeric ID without leading zeros, so "0123" and "123" compare as the same App or
// installation; anything else is compared as written.
func canonicalGitHubID(value string) string {
	parsed, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return value
	}
	return strconv.FormatUint(parsed, 10)
}

func validGitHubID(value string) bool {
	parsed, err := strconv.ParseUint(value, 10, 64)
	return err == nil && parsed > 0
}
