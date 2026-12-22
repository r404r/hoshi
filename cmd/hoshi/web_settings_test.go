package main

import "testing"

// Web chat is a bundled feature; only conversation history may block it.
func TestSetWebServiceRequiresHistory(t *testing.T) {
	a := &app{}
	if err := a.setWebServiceEnabled(true); err == nil {
		t.Fatal("enabling web chat without history should fail")
	}
}
