package config

import "testing"

func TestValidation(t *testing.T) {
	t.Setenv("USERNAME", "test")
	t.Setenv("PASSWORD", "test")
	t.Setenv("ROUTER_URL", "http://user:secret@example.com")
	if _, err := Load(); err == nil {
		t.Fatal("URL credentials accepted")
	}
	t.Setenv("ROUTER_URL", "http://example.com")
	t.Setenv("POLL_INTERVAL", "0s")
	if _, err := Load(); err == nil {
		t.Fatal("zero interval accepted")
	}
}
