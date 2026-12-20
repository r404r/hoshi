package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/gofrs/flock"
	"github.com/iamcheyan/hoshi/internal/fsutil"
	"github.com/iamcheyan/hoshi/internal/subprocess"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

type mcpOAuthSession struct {
	Config oauth2.Config `json:"config"`
	Token  *oauth2.Token `json:"token"`
}

func mcpOAuthPath(endpoint string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(endpoint))
	return filepath.Join(dir, "hoshi", "mcp-oauth", hex.EncodeToString(sum[:])+".json"), nil
}

// saveMCPOAuthLogin replaces the session under the same lock as refresh. A
// successful login is the explicit recovery path for an interrupted refresh.
func saveMCPOAuthLogin(path string, s mcpOAuthSession) error {
	if err := fsutil.MkdirPrivate(filepath.Dir(path)); err != nil {
		return err
	}
	lock := flock.New(path + ".lock")
	if err := lock.Lock(); err != nil {
		return err
	}
	defer lock.Unlock()
	if err := saveMCPOAuth(path, s); err != nil {
		return err
	}
	if err := syncMCPOAuthDir(filepath.Dir(path)); err != nil {
		return err
	}
	if err := os.Remove(path + ".refreshing"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncMCPOAuthDir(filepath.Dir(path))
}

func saveMCPOAuth(path string, s mcpOAuthSession) error {
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if err = fsutil.MkdirPrivate(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := fsutil.PrivateTemp(filepath.Dir(path), ".oauth-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return fsutil.Replace(f.Name(), path)
}

type mcpOAuthSource struct {
	mu      sync.Mutex
	path    string
	config  oauth2.Config
	token   *oauth2.Token
	dirty   bool
	marker  string
	client  *http.Client
	syncDir func(string) error
}

// mcpOAuthTrackingTransport records whether the refresh could have reached a server.
type mcpOAuthTrackingTransport struct {
	base   http.RoundTripper
	called bool
}

func (t *mcpOAuthTrackingTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	t.called = true
	return t.base.RoundTrip(r)
}

func (s *mcpOAuthSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.path), 0700); err != nil {
		return nil, err
	}
	lock := flock.New(s.path + ".lock")
	if err := lock.Lock(); err != nil {
		return nil, err
	}
	defer lock.Unlock()
	markerPath := s.path + ".refreshing"
	syncDir := s.syncDir
	if syncDir == nil {
		syncDir = syncMCPOAuthDir
	}
	marker, markerErr := os.ReadFile(markerPath)
	if markerErr != nil && !errors.Is(markerErr, os.ErrNotExist) {
		return nil, markerErr
	}
	if markerErr == nil && (!s.dirty || string(marker) != s.marker) {
		return nil, errors.New("OAuth refresh interrupted; log in again to recover")
	}
	if s.dirty && errors.Is(markerErr, os.ErrNotExist) {
		// The marker may already have been removed before its directory sync
		// failed. Only finish that sync if the saved session is still ours.
		data, err := os.ReadFile(s.path)
		var saved mcpOAuthSession
		if err != nil || json.Unmarshal(data, &saved) != nil {
			return nil, errors.New("OAuth session changed; reload it")
		}
		want, wantErr := json.Marshal(mcpOAuthSession{s.config, s.token})
		got, gotErr := json.Marshal(saved)
		if wantErr != nil || gotErr != nil || string(want) != string(got) {
			return nil, errors.New("OAuth session changed; reload it")
		}
		if err := syncDir(filepath.Dir(s.path)); err != nil {
			return nil, err
		}
		s.dirty = false
		s.marker = ""
	}
	if s.dirty && markerErr == nil {
		// Complete the previous rotation before a short-lived token can trigger
		// another refresh, which would otherwise overwrite the recovery marker.
		if err := saveMCPOAuth(s.path, mcpOAuthSession{s.config, s.token}); err != nil {
			return nil, err
		}
		if err := syncDir(filepath.Dir(s.path)); err != nil {
			return nil, err
		}
		if err := os.Remove(markerPath); err != nil {
			return nil, err
		}
		if err := syncDir(filepath.Dir(s.path)); err != nil {
			return nil, err
		}
		s.dirty = false
		s.marker = ""
	}
	if !s.dirty {
		data, err := os.ReadFile(s.path)
		if err != nil {
			return nil, err
		}
		var saved mcpOAuthSession
		if json.Unmarshal(data, &saved) != nil || saved.Token == nil || saved.Config.ClientID == "" || saved.Token.AccessToken == "" {
			return nil, errors.New("invalid OAuth session")
		}
		s.config, s.token = saved.Config, saved.Token
	}
	client := s.client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second, CheckRedirect: mcpNoRedirect}
	}
	if !s.dirty && !s.token.Valid() {
		var nonce [32]byte
		if _, err := rand.Read(nonce[:]); err != nil {
			return nil, err
		}
		s.marker = hex.EncodeToString(nonce[:])
		f, err := os.OpenFile(markerPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, err
		}
		_, err = f.WriteString(s.marker)
		if err == nil {
			err = f.Sync()
		}
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			return nil, errors.Join(err, s.removeUnsentMarker(markerPath, syncDir))
		}
		if err = syncDir(filepath.Dir(s.path)); err != nil {
			return nil, errors.Join(err, s.removeUnsentMarker(markerPath, syncDir))
		}
	}
	trackedClient := *client
	base := trackedClient.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	tracker := &mcpOAuthTrackingTransport{base: base}
	trackedClient.Transport = tracker
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &trackedClient)
	t, err := s.config.TokenSource(ctx, s.token).Token()
	if err != nil {
		if s.marker != "" && !s.dirty && !tracker.called {
			err = errors.Join(err, s.removeUnsentMarker(markerPath, syncDir))
		}
		return nil, err
	}
	if !reflect.DeepEqual(t, s.token) || s.dirty || s.marker != "" {
		s.token = t
		s.dirty = true
		if err := saveMCPOAuth(s.path, mcpOAuthSession{s.config, t}); err != nil {
			return nil, err
		}
		if err := syncDir(filepath.Dir(s.path)); err != nil {
			return nil, err
		}
		if err := os.Remove(markerPath); err != nil {
			return nil, err
		}
		if err := syncDir(filepath.Dir(s.path)); err != nil {
			return nil, err
		}
		s.dirty = false
		s.marker = ""
	}
	return t, nil
}
func (s *mcpOAuthSource) removeUnsentMarker(path string, syncDir func(string) error) error {
	if err := os.Remove(path); err != nil {
		return err
	}
	s.marker = ""
	return syncDir(filepath.Dir(s.path))
}

func mcpOAuthClient(endpoint string, base http.RoundTripper) (*http.Client, error) {
	path, err := mcpOAuthPath(endpoint)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &http.Client{Transport: base, CheckRedirect: mcpNoRedirect}, nil
	}
	if err != nil {
		return nil, err
	}
	var s mcpOAuthSession
	if json.Unmarshal(data, &s) != nil || s.Token == nil || s.Token.AccessToken == "" || s.Config.ClientID == "" {
		return nil, errors.New("invalid OAuth session")
	}
	source := &mcpOAuthSource{path: path, config: s.Config, token: s.Token, client: mcpOAuthHTTPClient(endpoint)}
	return &http.Client{Transport: &oauth2.Transport{Source: source, Base: base}, CheckRedirect: mcpNoRedirect}, nil
}
func mcpNoRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func mcpLogin(path, name string, out, stderr io.Writer) int {
	cwd, _ := os.Getwd()
	var problems []error
	cfg := readMCPConfig(path, cwd, func(e error) { problems = append(problems, e) })
	raw, ok := cfg.Servers[name]
	var c mcpServerConfig
	if len(problems) > 0 || !ok || json.Unmarshal(raw, &c) != nil || c.URL == "" || c.Command != "" {
		fmt.Fprintln(stderr, "MCP: login requires a configured HTTP server")
		return 1
	}
	u, parseErr := url.Parse(c.URL)
	if parseErr != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || (net.ParseIP(u.Hostname()) != nil && net.ParseIP(u.Hostname()).IsLoopback())))) {
		fmt.Fprintln(stderr, "MCP: OAuth requires HTTPS or loopback HTTP")
		return 1
	}
	for key := range c.Headers {
		if strings.EqualFold(key, "Authorization") {
			fmt.Fprintln(stderr, "MCP: OAuth conflicts with Authorization header")
			return 1
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(stderr, "MCP: cannot start callback")
		return 1
	}
	defer listener.Close()
	redirect := "http://" + listener.Addr().String() + "/callback"
	result := make(chan *auth.AuthorizationResult, 1)
	var stateMu sync.RWMutex
	var expectedState string
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "invalid request", 405)
			return
		}
		q := r.URL.Query()
		stateMu.RLock()
		validState := expectedState != "" && q.Get("state") == expectedState
		stateMu.RUnlock()
		if !validState {
			http.Error(w, "Invalid state", http.StatusBadRequest)
			return
		}
		if q.Get("error") != "" {
			http.Error(w, "Authorization denied; return to Hoshi.", 400)
			select {
			case result <- &auth.AuthorizationResult{State: q.Get("state")}:
			default:
			}
			return
		}
		if q.Get("code") == "" || q.Get("state") == "" {
			http.Error(w, "Invalid callback", 400)
			return
		}
		select {
		case result <- &auth.AuthorizationResult{Code: q.Get("code"), State: q.Get("state"), Iss: q.Get("iss")}:
			fmt.Fprint(w, "Callback received. You may close this window.")
		default:
			http.Error(w, "Already received", 400)
		}
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go server.Serve(listener)
	defer server.Close()
	sessionPath, err := mcpOAuthPath(c.URL)
	if err != nil {
		fmt.Fprintln(stderr, "MCP: cannot locate OAuth storage")
		return 1
	}
	issued := false
	handler, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		Client:      mcpOAuthHTTPClient(c.URL),
		RedirectURL: redirect, RequestRefreshToken: true,
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{ClientName: "Hoshi", RedirectURIs: []string{redirect}, GrantTypes: []string{"authorization_code", "refresh_token"}, TokenEndpointAuthMethod: "none"}},
		AuthorizationCodeFetcher: func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			u, err := url.Parse(args.URL)
			if err != nil || u.Query().Get("state") == "" {
				return nil, errors.New("missing OAuth state")
			}
			stateMu.Lock()
			expectedState = u.Query().Get("state")
			stateMu.Unlock()
			fmt.Fprintf(out, "Open this URL to authorize MCP: %s\n", args.URL)
			for {
				select {
				case r := <-result:
					if r.State == u.Query().Get("state") {
						return r, nil
					}
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			}
		},
		NewTokenSource: func(ctx context.Context, config *oauth2.Config, token *oauth2.Token) (oauth2.TokenSource, error) {
			if err := saveMCPOAuthLogin(sessionPath, mcpOAuthSession{*config, token}); err != nil {
				return nil, err
			}
			issued = true
			return &mcpOAuthSource{path: sessionPath, config: *config, token: token, client: mcpOAuthHTTPClient(c.URL)}, nil
		},
	})
	if err != nil {
		fmt.Fprintln(stderr, "MCP: cannot initialize OAuth")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	headers := http.Header{}
	for k, v := range c.Headers {
		headers.Set(k, subprocess.ExpandEnv(v))
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "hoshi", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: c.URL, OAuthHandler: handler, HTTPClient: &http.Client{Transport: mcpHeaders{headers: headers, base: http.DefaultTransport}, CheckRedirect: mcpNoRedirect}, MaxRetries: -1}, nil)
	if err != nil {
		fmt.Fprintln(stderr, "MCP: OAuth login failed")
		return 1
	}
	defer session.Close()
	if !issued {
		fmt.Fprintln(stderr, "MCP: server did not request OAuth authorization")
		return 1
	}
	fmt.Fprintln(out, "MCP: login successful")
	return 0
}
