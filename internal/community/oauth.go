package community

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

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
		Authenticated: true,
		UserID:        uid,
		GitHubLogin:   login,
		AvatarURL:     avatar,
		WorkspaceURL:  WebsiteURL() + "/me",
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
