package kkp

import "testing"

func TestWindowsProbeEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name, wt, program string
		want              bool
	}{
		{"Tern", "", "tern", true},
		{"WT", "session", "", true},
		{"WT with other program", "session", "other", true},
		{"both", "session", "tern", true},
		{"unknown", "", "", false},
		{"other", "", "other", false},
		{"prefix", "", "tern-dev", false},
		{"case", "", "Tern", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("WT_SESSION", tc.wt)
			t.Setenv("TERM_PROGRAM", tc.program)
			t.Setenv("TERM_PROGRAM_VERSION", "1.0.2")
			blocked := map[string]string{"HOSHI_TAB_CHILD": "1", "TERM": "dumb", "SSH_CONNECTION": "remote", "TMUX": "mux"}
			for key := range blocked {
				t.Setenv(key, "")
			}
			if got := probeEnvironment(); got != tc.want {
				t.Fatalf("probeEnvironment() = %v, want %v", got, tc.want)
			}
			if tc.want {
				for key, value := range blocked {
					t.Run(key, func(t *testing.T) {
						t.Setenv(key, value)
						if probeEnvironment() {
							t.Error("unexpected probe")
						}
					})
				}
			}
		})
	}
}
