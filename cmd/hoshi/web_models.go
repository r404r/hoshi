package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
	"github.com/iamcheyan/hoshi/internal/store"
	"github.com/iamcheyan/hoshi/internal/subprocess"
	"github.com/iamcheyan/hoshi/internal/webchat"
)

type webModelManager struct {
	cfg            store.Settings
	prefs          store.Store
	defaultBackend chat.Backend
	defaultModel   string
	localOllama    *chat.OpenAI

	codexMu      sync.Mutex
	codexFetched time.Time
	codexModels  []string

	startMu sync.Mutex
}

func newWebModelManager(cfg store.Settings, prefs store.Store, defaultBackend chat.Backend, defaultModel string, localOllama *chat.OpenAI) *webModelManager {
	return &webModelManager{
		cfg:            cfg,
		prefs:          prefs,
		defaultBackend: defaultBackend,
		defaultModel:   defaultModel,
		localOllama:    localOllama,
	}
}

func webFavoriteKey(scope, id string) string {
	sum := sha256.Sum256([]byte(scope + "\x00" + id))
	return hex.EncodeToString(sum[:])
}

func defaultFavoriteScope(cfg store.Settings) string {
	return cfg.Provider + "\x00" + cfg.Endpoint + "\x00" + cfg.Region + "\x00" + cfg.Profile
}

func isLoopbackEndpoint(raw string) (host, port string, ok bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", "", false
	}
	h := u.Hostname()
	if !strings.EqualFold(h, "localhost") {
		ip := net.ParseIP(h)
		if ip == nil || !ip.IsLoopback() {
			return "", "", false
		}
	}
	p := u.Port()
	if p == "" {
		if strings.EqualFold(u.Scheme, "https") {
			p = "443"
		} else {
			p = "80"
		}
	}
	return h, p, true
}

func probeLoopbackEndpoint(ctx context.Context, raw string) bool {
	h, p, ok := isLoopbackEndpoint(raw)
	if !ok {
		return false
	}
	d := net.Dialer{Timeout: 350 * time.Millisecond}
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort(h, p))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func probeLoopbackHTTPReady(ctx context.Context, raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	if _, _, ok := isLoopbackEndpoint(raw); !ok {
		return false
	}
	base := u.Scheme + "://" + u.Host
	client := &http.Client{Timeout: 800 * time.Millisecond}
	for _, path := range []string{"/v1/models", "/health", "/"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			continue
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 500 {
				return true
			}
		}
	}
	return false
}

func (m *webModelManager) loadFavorites() map[string]bool {
	out := make(map[string]bool)
	prefs, err := m.prefs.RuntimePreferences()
	if err != nil {
		return out
	}
	for _, k := range prefs.FavoriteModels {
		if k != "" {
			out[k] = true
		}
	}
	return out
}

func (m *webModelManager) ToggleFavorite(favoriteKey string, favorite bool) error {
	if favoriteKey == "" {
		return errors.New("invalid favorite model")
	}
	return m.prefs.UpdateRuntimePreferences(func(p *store.RuntimePreferences) error {
		p.FavoriteModels = slices.DeleteFunc(p.FavoriteModels, func(existing string) bool { return existing == favoriteKey })
		if favorite {
			p.FavoriteModels = append(p.FavoriteModels, favoriteKey)
		}
		return nil
	})
}

func (m *webModelManager) cachedCodexModels(ctx context.Context) []string {
	if m.cfg.StateDir == "" {
		return nil
	}
	logged, _, _ := chat.CodexTokenStatus(m.cfg.StateDir)
	if !logged {
		return nil
	}
	m.codexMu.Lock()
	if time.Since(m.codexFetched) < 60*time.Second && len(m.codexModels) > 0 {
		out := append([]string(nil), m.codexModels...)
		m.codexMu.Unlock()
		return out
	}
	m.codexMu.Unlock()

	listCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	models, err := chat.CodexModels(listCtx, m.cfg.StateDir, nil)
	if err != nil || len(models) == 0 {
		fallback := chat.DefaultCodexModel
		if m.cfg.Provider == chat.CodexProvider && m.cfg.Model != "" {
			fallback = m.cfg.Model
		}
		models = []string{fallback}
	}
	m.codexMu.Lock()
	m.codexModels = append([]string(nil), models...)
	m.codexFetched = time.Now()
	m.codexMu.Unlock()
	return models
}

// findBestPiModel resolves a Pi model by explicit provider or, when provider is
// empty, prefers an endpoint match, a local loopback provider (e.g. splash-local),
// or a direct ID match so sessions never accidentally hit a stale OpenAI endpoint.
func findBestPiModel(models []chat.PiModel, preferredProvider, preferredEndpoint, modelID string) (chat.PiModel, bool) {
	if modelID == "" {
		return chat.PiModel{}, false
	}
	// Support provider/id qualified syntax as well.
	if prov, id, ok := strings.Cut(modelID, "/"); ok && prov != "" && id != "" {
		for _, pm := range models {
			if pm.Provider == prov && pm.ID == id {
				return pm, true
			}
		}
	}
	if preferredProvider != "" {
		for _, pm := range models {
			if pm.Provider == preferredProvider && pm.ID == modelID {
				return pm, true
			}
		}
	}
	var matches []chat.PiModel
	for _, pm := range models {
		if pm.ID == modelID && (pm.API == "openai-completions" || pm.API == "anthropic-messages") {
			matches = append(matches, pm)
		}
	}
	if len(matches) == 0 {
		return chat.PiModel{}, false
	}
	if preferredEndpoint != "" {
		for _, pm := range matches {
			if strings.EqualFold(strings.TrimRight(pm.Endpoint, "/"), strings.TrimRight(preferredEndpoint, "/")) {
				return pm, true
			}
		}
	}
	for _, pm := range matches {
		if _, _, local := isLoopbackEndpoint(pm.Endpoint); local {
			return pm, true
		}
	}
	return matches[0], true
}

func (m *webModelManager) ListCatalog(ctx context.Context) ([]webchat.ModelEntry, error) {
	favorites := m.loadFavorites()
	var entries []webchat.ModelEntry
	seenKey := make(map[string]bool)

	piModels, _ := chat.LoadPiModels()
	matchedDefaultPi, hasDefaultPi := findBestPiModel(piModels, m.cfg.PiProvider, m.cfg.Endpoint, m.defaultModel)

	// Probe unique loopback endpoints once in parallel.
	loopbackStatus := make(map[string]bool)
	loopbackURLs := make(map[string]struct{})
	for _, pm := range piModels {
		if _, _, ok := isLoopbackEndpoint(pm.Endpoint); ok {
			loopbackURLs[pm.Endpoint] = struct{}{}
		}
	}
	if _, _, ok := isLoopbackEndpoint(localOllamaEndpoint); ok {
		loopbackURLs[localOllamaEndpoint] = struct{}{}
	}
	var probeMu sync.Mutex
	var probeWG sync.WaitGroup
	for rawURL := range loopbackURLs {
		probeWG.Add(1)
		go func(u string) {
			defer probeWG.Done()
			up := probeLoopbackEndpoint(ctx, u)
			probeMu.Lock()
			loopbackStatus[u] = up
			probeMu.Unlock()
		}(rawURL)
	}
	probeWG.Wait()

	addEntry := func(e webchat.ModelEntry) {
		if e.Key == "" || seenKey[e.Key] {
			return
		}
		seenKey[e.Key] = true
		e.Favorite = favorites[e.FavoriteKey]
		entries = append(entries, e)
	}

	// 1. All Pi registry models (same full set as CLI /model: splash-local, magpie, etc.)
	for _, pm := range piModels {
		if pm.API != "openai-completions" && pm.API != "anthropic-messages" {
			continue
		}
		key := "pi:" + pm.Provider + ":" + pm.ID
		favKey := webFavoriteKey("pi\x00"+pm.Provider, pm.ID)
		isCurrent := hasDefaultPi && pm.Provider == matchedDefaultPi.Provider && pm.ID == matchedDefaultPi.ID
		_, port, isLocal := isLoopbackEndpoint(pm.Endpoint)
		var running *bool
		canAuto := false
		if isLocal {
			r := loopbackStatus[pm.Endpoint]
			running = &r
			canAuto = canAutoStartLocalServer(pm.Provider, port, pm.ID)
		}
		safeEndpoint := ""
		if isLocal {
			safeEndpoint = "127.0.0.1:" + port
		}
		addEntry(webchat.ModelEntry{
			Key:           key,
			ID:            pm.ID,
			Name:          pm.Name,
			Provider:      pm.Provider,
			Endpoint:      safeEndpoint,
			ContextWindow: pm.ContextWindow,
			MaxTokens:     pm.MaxTokens,
			FavoriteKey:   favKey,
			Current:       isCurrent,
			Local:         isLocal,
			Running:       running,
			CanAutoStart:  canAuto,
		})
	}

	// 2. Codex subscription models (if logged in)
	for _, id := range m.cachedCodexModels(ctx) {
		addEntry(webchat.ModelEntry{
			Key:         "codex:" + id,
			ID:          id,
			Provider:    "Codex · ChatGPT",
			FavoriteKey: webFavoriteKey("subscription\x00"+chat.CodexProvider, id),
			Current:     m.cfg.Provider == chat.CodexProvider && id == m.defaultModel,
		})
	}

	// 3. xAI Grok subscription (if logged in)
	if m.cfg.StateDir != "" {
		if logged, _, _ := chat.XAITokenStatus(m.cfg.StateDir); logged {
			id := chat.DefaultXAIModel
			if m.cfg.Provider == chat.XAIProvider && m.cfg.Model != "" {
				id = m.cfg.Model
			}
			addEntry(webchat.ModelEntry{
				Key:         "xai:" + id,
				ID:          id,
				Provider:    "xAI · Grok",
				FavoriteKey: webFavoriteKey("subscription\x00"+chat.XAIProvider, id),
				Current:     m.cfg.Provider == chat.XAIProvider && id == m.defaultModel,
			})
		}
	}

	// 4. Local Ollama models (when running)
	if m.localOllama != nil && loopbackStatus[localOllamaEndpoint] {
		oCtx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
		ollamaIDs, err := m.localOllama.ListModels(oCtx)
		cancel()
		if err == nil {
			sort.Strings(ollamaIDs)
			up := true
			for _, id := range ollamaIDs {
				addEntry(webchat.ModelEntry{
					Key:          "ollama:" + id,
					ID:           id,
					Provider:     "Ollama",
					Endpoint:     "localhost:11434",
					FavoriteKey:  webFavoriteKey("endpoint\x00"+localOllamaEndpoint, id),
					Local:        true,
					Running:      &up,
					CanAutoStart: true,
				})
			}
		}
	}

	// 5. Configured Hoshi models & current default model (if not already represented by a Pi entry)
	defaultScope := defaultFavoriteScope(m.cfg)
	defaultProvider := m.cfg.Provider
	if p, ok := chat.ProviderForEndpoint(m.cfg.Endpoint); ok {
		defaultProvider = p.Name
	}
	if defaultProvider == "" {
		defaultProvider = "OpenAI"
	}
	for alias, cm := range m.cfg.Models {
		if cm.ID == "" {
			continue
		}
		addEntry(webchat.ModelEntry{
			Key:           "default:" + cm.ID,
			ID:            cm.ID,
			Name:          alias,
			Provider:      defaultProvider,
			ContextWindow: configuredContextWindow(m.cfg, cm.ID),
			FavoriteKey:   webFavoriteKey(defaultScope, cm.ID),
			Current:       !hasDefaultPi && cm.ID == m.defaultModel,
		})
	}
	if m.defaultModel != "" && !hasDefaultPi {
		_, port, isLocal := isLoopbackEndpoint(m.cfg.Endpoint)
		var running *bool
		canAuto := false
		if isLocal {
			r := probeLoopbackEndpoint(ctx, m.cfg.Endpoint)
			running = &r
			canAuto = canAutoStartLocalServer(defaultProvider, port, m.defaultModel)
		}
		addEntry(webchat.ModelEntry{
			Key:           "default:" + m.defaultModel,
			ID:            m.defaultModel,
			Provider:      defaultProvider,
			ContextWindow: configuredContextWindow(m.cfg, m.defaultModel),
			FavoriteKey:   webFavoriteKey(defaultScope, m.defaultModel),
			Current:       true,
			Local:         isLocal,
			Running:       running,
			CanAutoStart:  canAuto,
		})
	}

	// Sort: current first, then favorites, then local models, then provider + id.
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.Current != b.Current {
			return a.Current
		}
		if a.Favorite != b.Favorite {
			return a.Favorite
		}
		if a.Local != b.Local {
			return a.Local
		}
		if a.Provider != b.Provider {
			return strings.ToLower(a.Provider) < strings.ToLower(b.Provider)
		}
		return strings.ToLower(a.ID) < strings.ToLower(b.ID)
	})
	return entries, nil
}

func (m *webModelManager) ResolveModel(ctx context.Context, modelID, key string) (webchat.ResolvedModel, error) {
	piModels, _ := chat.LoadPiModels()

	resolvePi := func(pm chat.PiModel) (webchat.ResolvedModel, error) {
		backend, err := chat.NewPiModelBackend(pm, m.cfg.Stream, m.cfg.ResponseTimeout)
		if err != nil {
			return webchat.ResolvedModel{}, err
		}
		_, port, isLocal := isLoopbackEndpoint(pm.Endpoint)
		running := !isLocal
		canAuto := false
		if isLocal {
			running = probeLoopbackEndpoint(ctx, pm.Endpoint)
			canAuto = canAutoStartLocalServer(pm.Provider, port, pm.ID)
		}
		return webchat.ResolvedModel{
			Key:           "pi:" + pm.Provider + ":" + pm.ID,
			Model:         pm.ID,
			Provider:      pm.Provider,
			API:           pm.API,
			Backend:       backend,
			ContextWindow: pm.ContextWindow,
			Local:         isLocal,
			Running:       running,
			CanAutoStart:  canAuto,
		}, nil
	}

	// 1. Explicit key takes priority (exact provider binding).
	if key != "" {
		switch {
		case strings.HasPrefix(key, "pi:"):
			rest := strings.TrimPrefix(key, "pi:")
			prov, id, ok := strings.Cut(rest, ":")
			if ok {
				for _, pm := range piModels {
					if pm.Provider == prov && pm.ID == id {
						return resolvePi(pm)
					}
				}
			}
			return webchat.ResolvedModel{}, fmt.Errorf("configured model %q was not found", key)
		case strings.HasPrefix(key, "codex:"):
			id := strings.TrimPrefix(key, "codex:")
			return webchat.ResolvedModel{
				Key:      key,
				Model:    id,
				Provider: chat.CodexProvider,
				API:      "openai-responses",
				Backend:  chat.NewStoredCodex(m.cfg.StateDir, m.cfg.ResponseTimeout),
			}, nil
		case strings.HasPrefix(key, "xai:"):
			id := strings.TrimPrefix(key, "xai:")
			return webchat.ResolvedModel{
				Key:      key,
				Model:    id,
				Provider: chat.XAIProvider,
				API:      "openai-responses",
				Backend:  chat.NewStoredXAI(m.cfg.StateDir, m.cfg.ResponseTimeout),
			}, nil
		case strings.HasPrefix(key, "ollama:"):
			id := strings.TrimPrefix(key, "ollama:")
			running := probeLoopbackEndpoint(ctx, localOllamaEndpoint)
			return webchat.ResolvedModel{
				Key:          key,
				Model:        id,
				Provider:     "openai",
				API:          "openai-completions",
				Backend:      m.localOllama,
				Local:        true,
				Running:      running,
				CanAutoStart: true,
			}, nil
		case strings.HasPrefix(key, "default:"):
			id := strings.TrimPrefix(key, "default:")
			if pm, ok := findBestPiModel(piModels, m.cfg.PiProvider, m.cfg.Endpoint, id); ok {
				return resolvePi(pm)
			}
			return webchat.ResolvedModel{
				Key:           key,
				Model:         id,
				Provider:      piProviderForSettings(m.cfg),
				API:           piProviderAPI(piProviderForSettings(m.cfg)),
				Backend:       m.defaultBackend,
				ContextWindow: configuredContextWindow(m.cfg, id),
			}, nil
		}
	}

	// 2. Bare model ID (existing sessions, draft model, or legacy clients).
	if pm, ok := findBestPiModel(piModels, m.cfg.PiProvider, m.cfg.Endpoint, modelID); ok {
		return resolvePi(pm)
	}
	if m.localOllama != nil && probeLoopbackEndpoint(ctx, localOllamaEndpoint) {
		oCtx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
		ollamaIDs, err := m.localOllama.ListModels(oCtx)
		cancel()
		if err == nil && slices.Contains(ollamaIDs, modelID) {
			return webchat.ResolvedModel{
				Key:          "ollama:" + modelID,
				Model:        modelID,
				Provider:     "openai",
				API:          "openai-completions",
				Backend:      m.localOllama,
				Local:        true,
				Running:      true,
				CanAutoStart: true,
			}, nil
		}
	}
	if modelID == m.defaultModel || m.cfg.Models != nil {
		return webchat.ResolvedModel{
			Key:           "default:" + modelID,
			Model:         modelID,
			Provider:      piProviderForSettings(m.cfg),
			API:           piProviderAPI(piProviderForSettings(m.cfg)),
			Backend:       m.defaultBackend,
			ContextWindow: configuredContextWindow(m.cfg, modelID),
		}, nil
	}
	return webchat.ResolvedModel{}, fmt.Errorf("model %q is not available", modelID)
}

// --- Local loopback model auto-start (LaunchAgent / Splash / Ollama) ---

var plistLabelRE = regexp.MustCompile(`<key>Label</key>\s*<string>([^<]+)</string>`)

func findMatchingLaunchAgent(port, modelID string) (label, plistPath string, ok bool) {
	if runtime.GOOS != "darwin" {
		return "", "", false
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", "", false
	}
	entries, err := os.ReadDir(filepath.Join(home, "Library", "LaunchAgents"))
	if err != nil {
		return "", "", false
	}
	type candidate struct {
		score     int
		label     string
		plistPath string
	}
	var best candidate
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".plist") || strings.Contains(name, ".backup") || strings.Contains(name, ".bak") {
			continue
		}
		full := filepath.Join(home, "Library", "LaunchAgents", name)
		data, err := os.ReadFile(full)
		if err != nil || len(data) > 128*1024 {
			continue
		}
		text := string(data)
		m := plistLabelRE.FindStringSubmatch(text)
		if len(m) != 2 {
			continue
		}
		score := 0
		if port != "" && strings.Contains(text, "<string>"+port+"</string>") {
			score += 2
		}
		if modelID != "" && strings.Contains(text, modelID) {
			score += 3
		}
		if score > best.score {
			best = candidate{score: score, label: strings.TrimSpace(m[1]), plistPath: full}
		}
	}
	if best.score >= 2 {
		return best.label, best.plistPath, true
	}
	return "", "", false
}

func findSplashBinary() (string, bool) {
	for _, name := range []string{"splash-m1", "splash"} {
		if path, err := exec.LookPath(name); err == nil {
			return path, true
		}
	}
	for _, path := range []string{"/opt/homebrew/bin/splash-m1", "/opt/homebrew/bin/splash", "/usr/local/bin/splash-m1"} {
		if info, err := os.Stat(path); err == nil && !info.IsDir() && info.Mode()&0111 != 0 {
			return path, true
		}
	}
	return "", false
}

func isLocalModelLauncherMatch(provider, modelID string) bool {
	p := strings.ToLower(provider)
	id := strings.ToLower(modelID)
	if strings.Contains(p, "splash") || strings.Contains(p, "mlx") {
		return true
	}
	if strings.HasPrefix(id, "mlx-community/") {
		return true
	}
	return false
}

func canAutoStartLocalServer(provider, port, modelID string) bool {
	if port == "11434" {
		_, err := exec.LookPath("ollama")
		return err == nil
	}
	if _, _, ok := findMatchingLaunchAgent(port, modelID); ok {
		return true
	}
	if _, ok := findSplashBinary(); ok && port != "" && isLocalModelLauncherMatch(provider, modelID) {
		return true
	}
	return false
}

func (m *webModelManager) EnsureLocalModel(ctx context.Context, modelID, key string) (bool, string, error) {
	piModels, _ := chat.LoadPiModels()
	endpoint := ""
	resolvedID := modelID

	if strings.HasPrefix(key, "pi:") {
		prov, id, ok := strings.Cut(strings.TrimPrefix(key, "pi:"), ":")
		if ok {
			for _, pm := range piModels {
				if pm.Provider == prov && pm.ID == id {
					endpoint = pm.Endpoint
					resolvedID = pm.ID
					break
				}
			}
		}
	} else if strings.HasPrefix(key, "ollama:") {
		endpoint = localOllamaEndpoint
		resolvedID = strings.TrimPrefix(key, "ollama:")
	} else if pm, ok := findBestPiModel(piModels, m.cfg.PiProvider, m.cfg.Endpoint, modelID); ok {
		endpoint = pm.Endpoint
		resolvedID = pm.ID
	} else if m.cfg.Endpoint != "" {
		endpoint = m.cfg.Endpoint
	}

	_, port, isLocal := isLoopbackEndpoint(endpoint)
	if !isLocal {
		return false, "remote model", nil
	}
	if probeLoopbackHTTPReady(ctx, endpoint) {
		return false, "already running", nil
	}

	m.startMu.Lock()
	defer m.startMu.Unlock()
	if probeLoopbackHTTPReady(ctx, endpoint) {
		return false, "already running", nil
	}

	method := ""
	if label, plistPath, ok := findMatchingLaunchAgent(port, resolvedID); ok {
		uid := fmt.Sprintf("gui/%d", os.Getuid())
		bootstrap := exec.CommandContext(ctx, "launchctl", "bootstrap", uid, plistPath)
		subprocess.Isolate(bootstrap)
		_ = bootstrap.Run()
		kickstart := exec.CommandContext(ctx, "launchctl", "kickstart", "-k", uid+"/"+label)
		subprocess.Isolate(kickstart)
		if err := kickstart.Run(); err != nil {
			load := exec.CommandContext(ctx, "launchctl", "load", "-w", plistPath)
			subprocess.Isolate(load)
			_ = load.Run()
		}
		method = "LaunchAgent (" + label + ")"
	} else if port == "11434" {
		if bin, err := exec.LookPath("ollama"); err == nil {
			cmd := exec.Command(bin, "serve")
			detachWebServiceProcess(cmd)
			subprocess.Isolate(cmd)
			if err := cmd.Start(); err != nil {
				return false, "", fmt.Errorf("failed to start ollama: %w", err)
			}
			go cmd.Wait()
			method = "ollama serve"
		}
	} else if bin, ok := findSplashBinary(); ok && resolvedID != "" {
		cmd := exec.Command(bin, "serve", "--model", resolvedID, "--host", "127.0.0.1", "--port", port)
		detachWebServiceProcess(cmd)
		subprocess.Isolate(cmd)
		if err := cmd.Start(); err != nil {
			return false, "", fmt.Errorf("failed to start local model server: %w", err)
		}
		go cmd.Wait()
		method = filepath.Base(bin) + " serve"
	} else {
		return false, "", fmt.Errorf("local endpoint 127.0.0.1:%s is not running and no local launcher was found", port)
	}

	deadline := time.Now().Add(45 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return false, "", ctx.Err()
		}
		if probeLoopbackHTTPReady(ctx, endpoint) {
			return true, "started via " + method, nil
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false, "", fmt.Errorf("timed out waiting for local model on 127.0.0.1:%s (%s)", port, method)
}
