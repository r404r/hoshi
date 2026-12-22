package chat

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	pisession "github.com/iamcheyan/hoshi/internal/session"
)

// PiModel identifies a model by provider and ID; secrets are never displayed.
type PiModel struct {
	Provider, ID, Name, API, Endpoint string
	ContextWindow, MaxTokens          int
	Key                               string
	AuthHeader                        bool
	Headers                           map[string]string
	Compat                            map[string]json.RawMessage
}

type piModelDefinition struct {
	ID            string                     `json:"id"`
	Name          string                     `json:"name"`
	API           string                     `json:"api"`
	BaseURL       string                     `json:"baseUrl"`
	ContextWindow int                        `json:"contextWindow"`
	MaxTokens     int                        `json:"maxTokens"`
	Headers       map[string]string          `json:"headers"`
	Compat        map[string]json.RawMessage `json:"compat"`
}
type piProviderDefinition struct {
	API        string                     `json:"api"`
	BaseURL    string                     `json:"baseUrl"`
	APIKey     string                     `json:"apiKey"`
	AuthHeader bool                       `json:"authHeader"`
	Headers    map[string]string          `json:"headers"`
	Compat     map[string]json.RawMessage `json:"compat"`
	Models     []piModelDefinition        `json:"models"`
}

type HoshiModelDefaults struct {
	Provider string `json:"defaultProvider"`
	Model    string `json:"defaultModel"`
}

func LoadHoshiModelDefaults() (HoshiModelDefaults, error) {
	f, err := os.Open(pisession.ModelsConfigPath())
	if os.IsNotExist(err) {
		return HoshiModelDefaults{}, nil
	}
	if err != nil {
		return HoshiModelDefaults{}, errors.New("cannot read Hoshi models configuration")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4<<20+1))
	if err != nil || len(data) > 4<<20 {
		return HoshiModelDefaults{}, errors.New("cannot read Hoshi models configuration")
	}
	var cfg struct {
		Hoshi HoshiModelDefaults `json:"hoshi"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return HoshiModelDefaults{}, errors.New("invalid Hoshi models configuration")
	}
	return cfg.Hoshi, nil
}

func PiProviderEndpointFromRegistry(provider string) (string, bool) {
	models, err := LoadPiModels()
	if err != nil {
		return "", false
	}
	for _, model := range models {
		if model.Provider == provider {
			return model.Endpoint, model.Endpoint != ""
		}
	}
	return "", false
}

func LoadPiModels() ([]PiModel, error) {
	f, err := os.Open(pisession.ModelsConfigPath())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.New("cannot read Hoshi models configuration")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 4<<20+1))
	if err != nil || len(data) > 4<<20 {
		return nil, errors.New("cannot read Hoshi models configuration")
	}
	var cfg struct {
		Providers map[string]piProviderDefinition `json:"providers"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return nil, errors.New("invalid Hoshi models configuration")
	}
	var result []PiModel
	for provider, p := range cfg.Providers {
		for _, m := range p.Models {
			if m.ID == "" {
				continue
			}
			api := m.API
			if api == "" {
				api = p.API
			}
			base := m.BaseURL
			if base == "" {
				base = p.BaseURL
			}
			if base == "" {
				if builtIn, ok := PiProviderEndpoint(provider); ok {
					base = builtIn
				}
			}
			if api == "" && base != "" {
				if strings.EqualFold(provider, "anthropic") {
					api = "anthropic-messages"
				} else {
					api = "openai-completions"
				}
			}
			base = strings.TrimRight(base, "/")
			if base != "" && !strings.HasSuffix(base, "/chat/completions") {
				base += "/chat/completions"
			}
			headers := map[string]string{}
			for k, v := range p.Headers {
				headers[k] = v
			}
			for k, v := range m.Headers {
				headers[k] = v
			}
			if len(headers) == 0 {
				headers = nil
			}
			compat := map[string]json.RawMessage{}
			for k, v := range p.Compat {
				compat[k] = v
			}
			for k, v := range m.Compat {
				compat[k] = v
			}
			result = append(result, PiModel{Provider: provider, ID: m.ID, Name: m.Name, API: api, Endpoint: base, ContextWindow: m.ContextWindow, MaxTokens: m.MaxTokens, Key: p.APIKey, AuthHeader: p.AuthHeader, Headers: headers, Compat: compat})
		}
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Provider == result[j].Provider {
			return result[i].ID < result[j].ID
		}
		return result[i].Provider < result[j].Provider
	})
	return result, nil
}

func resolvePiSecret(value string) (string, error) {
	if strings.HasPrefix(value, "!") {
		return "", errors.New("Pi credential commands are not supported")
	}
	if value == "" {
		return "", nil
	}
	// Pi also accepts an environment variable name without a dollar sign.
	if v, ok := os.LookupEnv(value); ok {
		return v, nil
	}
	missing := false
	resolved := os.Expand(value, func(name string) string {
		v, ok := os.LookupEnv(name)
		if !ok {
			missing = true
		}
		return v
	})
	if missing {
		return "", errors.New("Pi credential environment variable is not set")
	}
	return resolved, nil
}

func piCompatBool(compat map[string]json.RawMessage, key string) bool {
	var value bool
	return compat != nil && json.Unmarshal(compat[key], &value) == nil && value
}

func piCompatString(compat map[string]json.RawMessage, key string) string {
	var value string
	if compat == nil || json.Unmarshal(compat[key], &value) != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(value))
}

// NewPiModelBackend binds credentials to the exact validated model endpoint.
func NewPiModelBackend(m PiModel, stream bool, timeout time.Duration) (*OpenAI, error) {
	if m.API != "openai-completions" && m.API != "anthropic-messages" {
		return nil, fmt.Errorf("Pi model API %q is not supported", m.API)
	}
	if parseEndpoint(m.Endpoint) == nil {
		return nil, errors.New("Pi model endpoint is not permitted")
	}
	key, err := resolvePiSecret(m.Key)
	if err != nil {
		return nil, err
	}
	b := NewOpenAIWithReadTimeout(m.Endpoint, stream, timeout)
	if key != "" {
		b.apiKey = key
	}
	b.anthropic = m.API == "anthropic-messages"
	b.piMaxTokens = m.MaxTokens
	b.piSessionAffinity = piCompatBool(m.Compat, "sendSessionAffinityHeaders")
	b.piSessionAffinityForm = piCompatString(m.Compat, "sessionAffinityFormat")
	if b.piSessionAffinityForm == "" {
		b.piSessionAffinityForm = "openai"
	}
	b.piHeaders = make(map[string]string, len(m.Headers)+1)
	hasAuthHeader := false
	for k, v := range m.Headers {
		v, err = resolvePiSecret(v)
		if err != nil {
			return nil, err
		}
		if strings.ContainsAny(k+v, "\r\n") {
			return nil, errors.New("invalid Pi provider header")
		}
		if strings.EqualFold(k, "Authorization") {
			hasAuthHeader = true
		}
		b.piHeaders[k] = v
	}
	if m.AuthHeader && b.apiKey != "" && !hasAuthHeader {
		b.piHeaders["Authorization"] = "Bearer " + b.apiKey
	}
	return b, nil
}
