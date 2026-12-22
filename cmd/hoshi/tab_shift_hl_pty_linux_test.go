//go:build linux

package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestShiftHLTabSwitchPTY(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { draftPTYReply(w, "response") }))
	defer backend.Close()
	p := newDraftTabPTY(t, backend.URL)
	p.start()
	p.waitText("›")
	p.keys("i")
	p.typeText("firstdraft")
	p.keys("Escape")
	p.waitText("firstdraft")
	p.keys("M-n")
	p.waitText("›")
	p.keys("i")
	p.typeText("HLseconddraft")
	p.waitText("HLseconddraft")
	p.keys("Escape")
	p.keys("H")
	p.waitScreen("first draft", func(s string) bool { return strings.Contains(s, "firstdraft") && !strings.Contains(s, "HLseconddraft") })
	p.keys("L")
	p.waitText("HLseconddraft")
	p.keys("L")
	p.waitText("firstdraft")
	p.keys("M-q")
}
