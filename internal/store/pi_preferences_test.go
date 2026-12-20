package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPiRunSettingsMergeProjectAndModelOverrides(t *testing.T) {
	agentDir := t.TempDir()
	cwd := t.TempDir()
	t.Setenv("PI_CODING_AGENT_DIR", agentDir)
	projectDir := filepath.Join(cwd, ".pi")
	if err := os.Mkdir(projectDir, 0700); err != nil {
		t.Fatal(err)
	}
	global := "{\"compaction\":{\"reserveTokens\":80,\"modelOverrides\":{\"openai/demo\":{\"reserveTokens\":30,\"keepRecentTokens\":40}}},\"retry\":{\"maxRetries\":5,\"baseDelayMs\":12}}"
	project := "{\"compaction\":{\"modelOverrides\":{\"openai/demo\":{\"keepRecentTokens\":0}}},\"retry\":{\"maxAgentDelayMs\":80}}"
	for path, value := range map[string]string{
		filepath.Join(agentDir, "settings.json"):   global,
		filepath.Join(projectDir, "settings.json"): project,
	} {
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	settings := LoadPiRunSettings(cwd)
	if reserve, recent := settings.compactionTokens("openai", "demo", 8192); reserve != 30 || recent != 0 {
		t.Fatalf("model compaction settings = %d/%d", reserve, recent)
	}
	if reserve, recent := settings.compactionTokens("openai", "other", 0); reserve != 80 || recent != piKeepRecent {
		t.Fatalf("compaction settings = %d/%d", reserve, recent)
	}
	policy := settings.RetryPolicy()
	if policy.MaxRetries != 5 || policy.BaseDelay != 12*time.Millisecond || policy.MaxDelay != 80*time.Millisecond {
		t.Fatalf("retry settings = %+v", policy)
	}
}

func TestCompactionWindowDefaults(t *testing.T) {
	var s PiRunSettings
	for _, tc := range []struct{ window, reserve, recent int }{
		{0, 16384, 20000}, {8192, 2730, 2048}, {16384, 5461, 4096}, {32768, 10922, 8192}, {131072, 16384, 20000},
	} {
		if r, k := s.compactionTokens("local", "model", tc.window); r != tc.reserve || k != tc.recent {
			t.Errorf("window %d: got %d/%d", tc.window, r, k)
		}
	}
	big, zero := 12000, 0
	s.Compaction.KeepRecentTokens = &big
	s.Compaction.ReserveTokens = &zero
	if r, k := s.compactionTokens("local", "model", 8192); r != 0 || k != big {
		t.Fatalf("overrides lost: %d/%d", r, k)
	}
}
