package adapters

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRuleBookMatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rules.json")
	data := `{
	  "example.com": {"enabled": false, "login_path": "/disabled"},
	  "relay.example.com": {"enabled": true, "login_path": "/custom/login", "adapter": "newapi"},
	  "other.com": {"enabled": true, "login_path": "/other"}
	}`
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	book, err := LoadRules(path)
	if err != nil {
		t.Fatal(err)
	}
	if rule := book.Match("api.relay.example.com"); rule.LoginPath != "/custom/login" {
		t.Fatalf("expected longest suffix match, got %+v", rule)
	}
	if rule := book.Match("example.com"); rule.LoginPath != "" {
		t.Fatalf("disabled rule must not match, got %+v", rule)
	}
	if rule := book.Match("unknown.org"); rule.LoginPath != "" {
		t.Fatalf("unknown domain must not match, got %+v", rule)
	}
}

func TestHelpers(t *testing.T) {
	if asFloat("1.25") != 1.25 {
		t.Fatal("asFloat string")
	}
	if !asBool("true") || asBool("0") {
		t.Fatal("asBool")
	}
	if got := asString(map[string]any{"a": 1}["a"]); got != "1" {
		t.Fatalf("asString number: %q", got)
	}
}
