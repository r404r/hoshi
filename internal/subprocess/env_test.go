package subprocess

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestEnvironment(t *testing.T) {
	keep := []string{"PATH=/bin", "HOME=/tmp", "GOPATH=/go", "CUSTOM=a=b", "HOSHI_TAB_ID_SUFFIX=keep", "HOSHI_TRUST_PROJECT_MCP=1", "=C:=C:\\work", "EMPTY="}
	base := slices.Clone(keep)
	for _, key := range []string{"HOSHI_TAB_CHILD", "HOSHI_TAB_ENDPOINT", "HOSHI_TAB_TOKEN", "HOSHI_TAB_ID", "HOSHI_TAB_LEAF", "HOSHI_TAB_TASK", "HOSHI_TAB_DRAFT", "HOSHI_STARTUP_LOG_RUN"} {
		base = append(base, key+"=private", key+"=")
		if !internalKey(strings.ToLower(key), true) || internalKey(strings.ToLower(key), false) {
			t.Errorf("incorrect case handling for %s", key)
		}
	}
	got := Environment(base)
	if !slices.Equal(got, keep) {
		t.Fatalf("unexpected retained entries %q", got)
	}
	got[0] = "changed"
	if base[0] != keep[0] {
		t.Fatal("modified caller environment")
	}
	for _, input := range [][]string{nil, {"HOSHI_TAB_TOKEN=fixture"}} {
		if got := Environment(input); got == nil || len(got) != 0 {
			t.Fatal("empty environment must be explicit")
		}
	}
}

func TestIsolatePreservesCommandEnvironment(t *testing.T) {
	cmd := &exec.Cmd{Env: []string{"MY_VAR=value", "HOSHI_TAB_TOKEN=fixture"}}
	Isolate(cmd)
	if !slices.Contains(cmd.Env, "MY_VAR=value") || slices.Contains(cmd.Env, "HOSHI_TAB_TOKEN=fixture") {
		t.Error("unexpected override handling")
	}
}

func TestExpandEnv(t *testing.T) {
	t.Setenv("HOSHI_TAB_TOKEN", "private")
	t.Setenv("HOSHI_NORMAL", "user")
	if got := ExpandEnv("prefix:$HOSHI_TAB_TOKEN/${HOSHI_NORMAL}"); got != "prefix:/user" {
		t.Error("unexpected expansion")
	}
}
