package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCompactForcePTY(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		switch s := string(body); {
		case strings.Contains(s, "context summarization assistant"):
			draftPTYReply(w, "saved checkpoint")
		case strings.Contains(s, "saved checkpoint") && strings.Contains(s, "after summary"):
			draftPTYReply(w, "continued with checkpoint")
		default:
			draftPTYReply(w, "fixture answer")
		}
	}))
	defer backend.Close()
	p := newDraftTabPTY(t, backend.URL)
	p.start()
	p.waitText("Ask a question")
	p.keys("i")
	p.typeText("first question")
	p.keys("Enter")
	p.waitText("fixture answer")
	p.keys("Escape")
	time.Sleep(150 * time.Millisecond) // Keep Escape separate from the command.
	p.typeText(":compact")
	p.keys("Enter")
	p.waitText(":compact force")
	p.typeText(":compact force")
	p.keys("Enter")
	p.waitText("Context compacted.")
	p.keys("i")
	p.typeText("after summary")
	p.keys("Enter")
	p.waitText("continued with checkpoint")
}
