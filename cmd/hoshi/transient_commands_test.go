package main

import "testing"

func TestTransientUICommand(t *testing.T) {
	for _, input := range []string{
		"/model", "/settings", "/model@", "/resume", "/style normal", "/lang ja", "/help", "/config",
	} {
		if !transientUICommand(input) {
			t.Errorf("transientUICommand(%q) = false", input)
		}
	}
	for _, input := range []string{
		"/name project review", "/style custom note", "hello /model",
	} {
		if transientUICommand(input) {
			t.Errorf("transientUICommand(%q) = true", input)
		}
	}
}
