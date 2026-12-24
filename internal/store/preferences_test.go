package store

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/iamcheyan/hoshi/internal/testutil"
)

func TestRuntimePreferencesMissingPartialAndPermissions(t *testing.T) {
	st := Store{Root: filepath.Join(t.TempDir(), "state"), Enabled: true}
	got, err := st.RuntimePreferences()
	if err != nil || !reflect.DeepEqual(got, RuntimePreferences{}) {
		t.Fatalf("missing preferences = %#v, %v", got, err)
	}
	flag := true
	toolsOff := false
	ecoOn := true
	if err := st.UpdateRuntimePreferences(func(p *RuntimePreferences) error {
		p.Provider = "openai"
		p.SaveImages = &flag
		p.Tools = &toolsOff
		p.Style = "brief"
		p.Eco = &ecoOn
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateRuntimePreferences(func(p *RuntimePreferences) error {
		p.MaxInput = 4096
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	got, err = st.RuntimePreferences()
	if err != nil || got.Provider != "openai" || got.MaxInput != 4096 || got.SaveImages == nil || !*got.SaveImages || got.Tools == nil || *got.Tools || got.Style != "brief" || got.Eco == nil || !*got.Eco {
		t.Fatalf("merged preferences = %#v, %v", got, err)
	}
	testutil.RequirePrivate(t, filepath.Join(st.Root, preferencesName), false)
	testutil.RequirePrivate(t, filepath.Join(st.Root, ".preferences.lock"), false)
}

func TestRuntimePreferencesDisabledDoesNotTouchDisk(t *testing.T) {
	root := filepath.Join(t.TempDir(), "missing")
	st := Store{Root: root, Enabled: false}
	called := false
	got, err := st.RuntimePreferences()
	if err != nil || !reflect.DeepEqual(got, RuntimePreferences{}) {
		t.Fatalf("read disabled store = %#v, %v", got, err)
	}
	if err := st.UpdateRuntimePreferences(func(*RuntimePreferences) error { called = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if called {
		t.Fatal("disabled update callback ran")
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("disabled store touched disk: %v", err)
	}
}

func TestRuntimePreferencesRejectCorruptionUnknownFieldsAndSecrets(t *testing.T) {
	for name, data := range map[string]string{
		"malformed":     `{`,
		"unknown":       `{"provider":"bedrock","model":"secret-model"}`,
		"invalid-value": `{"provider":"secret-provider"}`,
		"oversized":     `{"profile":"` + strings.Repeat("x", maxPreferencesBytes) + `"}`,
	} {
		t.Run(name, func(t *testing.T) {
			st := Store{Root: filepath.Join(t.TempDir(), "state"), Enabled: true}
			if err := os.MkdirAll(st.Root, 0700); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(st.Root, preferencesName), data)
			if _, err := st.RuntimePreferences(); err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "model") {
				t.Fatalf("unsafe error: %v", err)
			}
		})
	}
}

func TestRuntimePreferencesRejectSymlinkAndNonRegularFile(t *testing.T) {
	for _, kind := range []string{"symlink", "directory"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			st := Store{Root: filepath.Join(root, "state"), Enabled: true}
			if err := os.Mkdir(st.Root, 0700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(st.Root, preferencesName)
			if kind == "symlink" {
				target := filepath.Join(root, "outside")
				writeTestFile(t, target, `{"provider":"openai"}`)
				testutil.CheckSymlink(t, os.Symlink(target, path))
			} else if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := st.RuntimePreferences(); err == nil {
				t.Fatal("accepted unsafe preference file")
			}
			if err := st.UpdateRuntimePreferences(func(p *RuntimePreferences) error { p.Provider = "openai"; return nil }); err == nil {
				t.Fatal("replaced unsafe preference file")
			}
		})
	}
}

func TestRuntimePreferencesConcurrentUpdatesDoNotLoseFields(t *testing.T) {
	st := Store{Root: filepath.Join(t.TempDir(), "state"), Enabled: true}
	const n = 8
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		i := i
		wg.Go(func() {
			key := ""
			switch i {
			case 0:
				key = "provider"
			case 1:
				key = "endpoint"
			case 2:
				key = "region"
			case 3:
				key = "profile"
			case 4:
				key = "thinking"
			case 5:
				key = "timeout"
			case 6:
				key = "input"
			case 7:
				key = "output"
			}
			if err := st.UpdateRuntimePreferences(func(p *RuntimePreferences) error {
				switch key {
				case "provider":
					p.Provider = "bedrock"
				case "endpoint":
					p.Endpoint = "https://example.com/v1/chat/completions"
				case "region":
					p.Region = "us-east-1"
				case "profile":
					p.Profile = "work"
				case "thinking":
					p.Thinking = "auto"
				case "timeout":
					p.ResponseTimeout = "5m"
				case "input":
					p.MaxInput = 4096
				case "output":
					limit := 512
					p.MaxOutput = &limit
				}
				return nil
			}); err != nil {
				t.Errorf("update %s: %v", key, err)
			}
		})
	}
	wg.Wait()
	got, err := st.RuntimePreferences()
	if err != nil || got.Provider != "bedrock" || got.Endpoint == "" || got.Region == "" || got.Profile == "" || got.Thinking == "" || got.ResponseTimeout == "" || got.MaxInput == 0 || got.MaxOutput == nil {
		t.Fatalf("concurrent updates lost data: %#v, %v", got, err)
	}
}

func TestRuntimePreferencesAcceptsAndClearsLegacyIndexEnabled(t *testing.T) {
	st := Store{Root: filepath.Join(t.TempDir(), "state"), Enabled: true}
	if err := os.MkdirAll(st.Root, 0700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(st.Root, preferencesName), `{"provider":"openai","index_enabled":true}`)
	got, err := st.RuntimePreferences()
	if err != nil || got.Provider != "openai" {
		t.Fatalf("legacy index_enabled failed to load: %#v, %v", got, err)
	}
	if err := st.UpdateRuntimePreferences(func(p *RuntimePreferences) error {
		p.Style = "brief"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(st.Root, preferencesName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "index_enabled") {
		t.Fatalf("legacy index_enabled was not cleared: %s", data)
	}
}

func TestRuntimePreferencesAcceptsAndClearsLegacyShowToolCalls(t *testing.T) {
	st := Store{Root: filepath.Join(t.TempDir(), "state"), Enabled: true}
	if err := os.MkdirAll(st.Root, 0700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(st.Root, preferencesName), `{"provider":"openai","web_show_tool_calls":true}`)
	got, err := st.RuntimePreferences()
	if err != nil || got.Provider != "openai" {
		t.Fatalf("legacy web_show_tool_calls failed to load: %#v, %v", got, err)
	}
	if err := st.UpdateRuntimePreferences(func(p *RuntimePreferences) error {
		p.Style = "brief"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(st.Root, preferencesName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "web_show_tool_calls") {
		t.Fatalf("legacy web_show_tool_calls was not cleared: %s", data)
	}
}
