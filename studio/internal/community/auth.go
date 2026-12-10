package community

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	DefaultSupabaseURL            = "https://qyztxpuzteyninwldgps.supabase.co"
	DefaultSupabasePublishableKey = "sb_publishable_MejSflK2ir3KutLfGXVn1g_JW5yUgsy"
	DefaultWebsiteURL             = "https://local-ai.guoxudong.io"
)

// Credentials matches the shared auth.json format read and written by the Python CLI.
type Credentials struct {
	SchemaVersion int    `json:"schema_version"`
	SupabaseURL   string `json:"supabase_url,omitempty"`
	AccessToken   string `json:"access_token"`
	RefreshToken  string `json:"refresh_token"`
	UserID        string `json:"user_id"`
	GitHubLogin   string `json:"github_login"`
	AvatarURL     string `json:"avatar_url,omitempty"`
	UpdatedAt     string `json:"updated_at,omitempty"`
}

// AuthStatus summarizes the current local community session without leaking tokens.
type AuthStatus struct {
	Authenticated bool   `json:"authenticated"`
	UserID        string `json:"user_id,omitempty"`
	GitHubLogin   string `json:"github_login,omitempty"`
	AvatarURL     string `json:"avatar_url,omitempty"`
	WorkspaceURL  string `json:"workspace_url"`
}

func SupabaseURL() string {
	if v := strings.TrimSpace(os.Getenv("INFERYARD_SUPABASE_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return DefaultSupabaseURL
}

func SupabasePublishableKey() string {
	if v := strings.TrimSpace(os.Getenv("INFERYARD_SUPABASE_PUBLISHABLE_KEY")); v != "" {
		return v
	}
	return DefaultSupabasePublishableKey
}

func WebsiteURL() string {
	if v := strings.TrimSpace(os.Getenv("INFERYARD_COMMUNITY_WEBSITE_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	return DefaultWebsiteURL
}

// AuthCredentialsPath returns the cross-platform shared credentials path matching Python CLI.
func AuthCredentialsPath() string {
	if v := strings.TrimSpace(os.Getenv("INFERYARD_AUTH_PATH")); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		base := strings.TrimSpace(os.Getenv("APPDATA"))
		if base == "" && home != "" {
			base = filepath.Join(home, "AppData", "Roaming")
		}
		return filepath.Join(base, "InferYard", "auth.json")
	}
	base := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if base == "" && home != "" {
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "inferyard", "auth.json")
}

func readCredsUnlocked(path string) (*Credentials, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c Credentials
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	if strings.TrimSpace(c.AccessToken) == "" {
		return nil, fmt.Errorf("empty_access_token")
	}
	if strings.TrimRight(strings.TrimSpace(c.SupabaseURL), "/") != SupabaseURL() {
		return nil, fmt.Errorf("credentials_project_mismatch")
	}
	return &c, nil
}

func writeCredsAtomic(path string, c Credentials) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, "auth.*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	_ = tmp.Chmod(0o600)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

func CurrentStatus() AuthStatus {
	out := AuthStatus{WorkspaceURL: WebsiteURL() + "/me"}
	path := AuthCredentialsPath()
	_ = withCredentialsLock(path, func() error {
		c, err := readCredsUnlocked(path)
		if err != nil || c == nil {
			return nil
		}
		out.Authenticated = true
		out.UserID = c.UserID
		out.GitHubLogin = c.GitHubLogin
		out.AvatarURL = c.AvatarURL
		return nil
	})
	return out
}

func Logout() error {
	path := AuthCredentialsPath()
	return withCredentialsLock(path, func() error {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	})
}

func httpJSON(ctx context.Context, client *http.Client, method, endpoint string, headers map[string]string, payload any) (int, []byte, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return 0, nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	return resp.StatusCode, out, err
}

func fetchGitHubUser(ctx context.Context, client *http.Client, accessToken string) (string, string, string, error) {
	status, raw, err := httpJSON(ctx, client, http.MethodGet, SupabaseURL()+"/auth/v1/user", map[string]string{
		"apikey":        SupabasePublishableKey(),
		"Authorization": "Bearer " + accessToken,
	}, nil)
	if err != nil || status != http.StatusOK {
		return "", "", "", fmt.Errorf("supabase_user_fetch_failed: status=%d err=%v", status, err)
	}
	var doc struct {
		ID         string `json:"id"`
		Identities []struct {
			Provider     string         `json:"provider"`
			IdentityData map[string]any `json:"identity_data"`
		} `json:"identities"`
		UserMetadata map[string]any `json:"user_metadata"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || doc.ID == "" {
		return "", "", "", fmt.Errorf("invalid_supabase_user_payload")
	}
	login, avatar := extractGitHubIdentity(doc.Identities, doc.UserMetadata)
	return doc.ID, login, avatar, nil
}

func extractGitHubIdentity(identities []struct {
	Provider     string         `json:"provider"`
	IdentityData map[string]any `json:"identity_data"`
}, meta map[string]any) (string, string) {
	for _, item := range identities {
		if item.Provider == "github" && item.IdentityData != nil {
			login := firstNonEmptyString(item.IdentityData, "user_name", "preferred_username")
			avatar := firstNonEmptyString(item.IdentityData, "avatar_url")
			return login, avatar
		}
	}
	return firstNonEmptyString(meta, "user_name", "preferred_username"), firstNonEmptyString(meta, "avatar_url")
}

func firstNonEmptyString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func pkcePair() (string, string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	verifier := base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:]), nil
}

// PendingGitHubLogin represents an active loopback PKCE listener ready for browser launch.
type PendingGitHubLogin struct {
	AuthURL  string
	verifier string
	srv      *http.Server
	codeCh   chan string
	errCh    chan error
}

// StartGitHubLogin binds a loopback callback server synchronously so callers can open AuthURL on the UI thread.
func StartGitHubLogin() (*PendingGitHubLogin, error) {
	verifier, challenge, err := pkcePair()
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/auth/callback", port)
	authURL := fmt.Sprintf("%s/auth/v1/authorize?provider=github&redirect_to=%s&code_challenge=%s&code_challenge_method=s256",
		SupabaseURL(), url.QueryEscape(redirectURI), url.QueryEscape(challenge))

	codeCh := make(chan string, 1)
	errCh := make(chan error, 1)
	srv := &http.Server{Handler: loopbackCallbackHandler(codeCh, errCh)}
	go func() { _ = srv.Serve(ln) }()
	return &PendingGitHubLogin{
		AuthURL:  authURL,
		verifier: verifier,
		srv:      srv,
		codeCh:   codeCh,
		errCh:    errCh,
	}, nil
}

// Close shuts down the loopback OAuth server.
func (p *PendingGitHubLogin) Close() {
	if p == nil || p.srv == nil {
		return
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.srv.Shutdown(shutCtx)
}

// Wait blocks until the loopback callback completes, exchanges the PKCE code, and persists credentials.
func (p *PendingGitHubLogin) Wait(ctx context.Context, client *http.Client) (AuthStatus, error) {
	defer p.Close()
	var code string
	select {
	case c := <-p.codeCh:
		code = c
	case e := <-p.errCh:
		return AuthStatus{}, e
	case <-ctx.Done():
		return AuthStatus{}, ctx.Err()
	}
	return exchangePKCEAndStore(ctx, client, code, p.verifier)
}

func exchangePKCEAndStore(ctx context.Context, client *http.Client, code, verifier string) (AuthStatus, error) {
	status, raw, err := httpJSON(ctx, client, http.MethodPost, SupabaseURL()+"/auth/v1/token?grant_type=pkce", map[string]string{
		"apikey":       SupabasePublishableKey(),
		"Content-Type": "application/json",
	}, map[string]string{"auth_code": code, "code_verifier": verifier})
	if err != nil || status != http.StatusOK {
		return AuthStatus{}, fmt.Errorf("pkce_exchange_failed: status=%d err=%v", status, err)
	}
	var tr struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.Unmarshal(raw, &tr); err != nil || tr.AccessToken == "" || tr.RefreshToken == "" {
		return AuthStatus{}, fmt.Errorf("invalid_token_response")
	}
	uid, login, avatar, err := fetchGitHubUser(ctx, client, tr.AccessToken)
	if err != nil {
		return AuthStatus{}, err
	}
	creds := Credentials{
		SchemaVersion: 1,
		SupabaseURL:   SupabaseURL(),
		AccessToken:   tr.AccessToken,
		RefreshToken:  tr.RefreshToken,
		UserID:        uid,
		GitHubLogin:   login,
		AvatarURL:     avatar,
		UpdatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
	}
	path := AuthCredentialsPath()
	if err := withCredentialsLock(path, func() error { return writeCredsAtomic(path, creds) }); err != nil {
		return AuthStatus{}, err
	}
	return AuthStatus{
		Authenticated: true, UserID: uid, GitHubLogin: login,
		AvatarURL: avatar, WorkspaceURL: WebsiteURL() + "/me",
	}, nil
}

// LoginWithGitHub runs Loopback PKCE against Supabase Auth and stores shared credentials.
func LoginWithGitHub(ctx context.Context, openBrowser func(string) error, client *http.Client) (AuthStatus, error) {
	pending, err := StartGitHubLogin()
	if err != nil {
		return AuthStatus{}, err
	}
	if openBrowser != nil {
		if err := openBrowser(pending.AuthURL); err != nil {
			pending.Close()
			return AuthStatus{}, err
		}
	}
	return pending.Wait(ctx, client)
}

func loopbackCallbackHandler(codeCh chan<- string, errCh chan<- error) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/callback" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		acceptLang := r.Header.Get("Accept-Language")
		if e := r.URL.Query().Get("error"); e != "" {
			desc := r.URL.Query().Get("error_description")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(renderOAuthCallbackPage(acceptLang, false, "", strings.TrimSpace(e+" "+desc))))
			select {
			case errCh <- fmt.Errorf("oauth_callback_error: %s %s", e, desc):
			default:
			}
			return
		}
		code := r.URL.Query().Get("code")
		if code == "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(renderOAuthCallbackPage(acceptLang, false, "", "missing_oauth_code")))
			select {
			case errCh <- fmt.Errorf("missing_oauth_code"):
			default:
			}
			return
		}
		_, _ = w.Write([]byte(renderOAuthCallbackPage(acceptLang, true, WebsiteURL()+"/me", "")))
		select {
		case codeCh <- code:
		default:
		}
	})
}

// RefreshToken re-reads, refreshes, and atomically persists shared credentials under file lock.
func RefreshToken(ctx context.Context, client *http.Client) (*Credentials, error) {
	path := AuthCredentialsPath()
	var updated *Credentials
	err := withCredentialsLock(path, func() error {
		cur, err := readCredsUnlocked(path)
		if err != nil || cur.RefreshToken == "" {
			return fmt.Errorf("not_authenticated")
		}
		status, raw, err := httpJSON(ctx, client, http.MethodPost, SupabaseURL()+"/auth/v1/token?grant_type=refresh_token", map[string]string{
			"apikey":       SupabasePublishableKey(),
			"Content-Type": "application/json",
		}, map[string]string{"refresh_token": cur.RefreshToken})
		if err != nil || status != http.StatusOK {
			return fmt.Errorf("token_refresh_failed: status=%d err=%v", status, err)
		}
		var tr struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
		}
		if err := json.Unmarshal(raw, &tr); err != nil || tr.AccessToken == "" || tr.RefreshToken == "" {
			return fmt.Errorf("invalid_refresh_response")
		}
		uid, login, avatar, err := fetchGitHubUser(ctx, client, tr.AccessToken)
		if err != nil {
			return err
		}
		next := Credentials{
			SchemaVersion: 1,
			SupabaseURL:   SupabaseURL(),
			AccessToken:   tr.AccessToken,
			RefreshToken:  tr.RefreshToken,
			UserID:        uid,
			GitHubLogin:   login,
			AvatarURL:     avatar,
			UpdatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
		}
		if err := writeCredsAtomic(path, next); err != nil {
			return err
		}
		updated = &next
		return nil
	})
	return updated, err
}

func loadAccessTokenForUser(expectedUserID string) (string, error) {
	path := AuthCredentialsPath()
	var token string
	err := withCredentialsLock(path, func() error {
		cur, err := readCredsUnlocked(path)
		if err != nil {
			return fmt.Errorf("not_authenticated")
		}
		if expectedUserID != "" && cur.UserID != expectedUserID {
			return fmt.Errorf("account_changed_reconfirm")
		}
		token = cur.AccessToken
		return nil
	})
	return token, err
}
