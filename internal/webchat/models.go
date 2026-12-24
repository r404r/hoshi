package webchat

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/iamcheyan/hoshi/internal/chat"
)

// ModelEntry describes one selectable model in the WebChat model catalog,
// aligned with the Hoshi CLI /model picker (provider, context, max output,
// shared favorites, and local server auto-start readiness).
type ModelEntry struct {
	Key           string `json:"key"`
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	Provider      string `json:"provider"`
	Endpoint      string `json:"endpoint,omitempty"`
	ContextWindow int    `json:"context_window,omitempty"`
	MaxTokens     int    `json:"max_tokens,omitempty"`
	FavoriteKey   string `json:"favorite_key"`
	Favorite      bool   `json:"favorite"`
	Current       bool   `json:"current,omitempty"`
	Local         bool   `json:"local,omitempty"`
	Running       *bool  `json:"running,omitempty"`
	CanAutoStart  bool   `json:"can_auto_start,omitempty"`
}

// ResolvedModel binds a selected WebChat model key/ID to its live backend.
type ResolvedModel struct {
	Key           string
	Model         string
	Provider      string
	API           string
	Backend       chat.Backend
	ContextWindow int
	Local         bool
	Running       bool
	CanAutoStart  bool
}

func (s *Server) toggleModelFavorite(w http.ResponseWriter, r *http.Request) {
	if s.ToggleFavoriteModel == nil {
		writeError(w, http.StatusServiceUnavailable, "Model favorites are unavailable")
		return
	}
	var req struct {
		FavoriteKey string `json:"favorite_key"`
		Favorite    bool   `json:"favorite"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil || strings.TrimSpace(req.FavoriteKey) == "" {
		writeError(w, http.StatusBadRequest, "Invalid favorite model request")
		return
	}
	if err := s.ToggleFavoriteModel(strings.TrimSpace(req.FavoriteKey), req.Favorite); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, map[string]any{"favorite_key": strings.TrimSpace(req.FavoriteKey), "favorite": req.Favorite})
}

func (s *Server) startLocalModel(w http.ResponseWriter, r *http.Request) {
	if s.EnsureLocalModel == nil {
		writeError(w, http.StatusServiceUnavailable, "Local model auto-start is unavailable")
		return
	}
	var req struct {
		Model string `json:"model"`
		Key   string `json:"key"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil || (strings.TrimSpace(req.Model) == "" && strings.TrimSpace(req.Key) == "") {
		writeError(w, http.StatusBadRequest, "Invalid model start request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	started, detail, err := s.EnsureLocalModel(ctx, strings.TrimSpace(req.Model), strings.TrimSpace(req.Key))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ready": true, "started": started, "detail": detail})
}
