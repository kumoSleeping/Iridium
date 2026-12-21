package dsh

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAPIKey(t *testing.T) {
	home := t.TempDir()
	env := []string{"DSH_HOME=" + home, "DEEPSEEK_API_KEY=from-env"}
	if k := APIKey(env); k != "from-env" {
		t.Fatalf("env: %q", k)
	}
	if err := os.WriteFile(filepath.Join(home, ".env"), []byte("export DEEPSEEK_API_KEY='from-dotenv'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if k := APIKey(env[:1]); k != "from-dotenv" {
		t.Fatalf(".env: %q", k)
	}
	stored := "version: 1\nrecords:\n  a/b:\n    kind: x\n    payload:\n      DEEPSEEK_API_KEY: wrong\nrefs:\n  OTHER: o\n  DEEPSEEK_API_KEY: \"from-file\"\n"
	if err := os.WriteFile(filepath.Join(home, ".credentials.yaml"), []byte(stored), 0o600); err != nil {
		t.Fatal(err)
	}
	if k := APIKey(env); k != "from-file" {
		t.Fatalf("stored file first: %q", k)
	}
}

func TestOfficialBaseURL(t *testing.T) {
	for _, tc := range []struct {
		base string
		want bool
	}{
		{"https://api.deepseek.com", true},
		{"https://api.deepseek.com/v1", true},
		{"https://api.deepseek.com:443/v1", true},
		{"https://api.deepseek.com.example.com", false},
		{"https://api.deepseek.com:8443", false},
		{"http://api.deepseek.com", false},
		{"https://relay.example.com", false},
	} {
		if got := officialBaseURL(tc.base); got != tc.want {
			t.Errorf("officialBaseURL(%q) = %v, want %v", tc.base, got, tc.want)
		}
	}
}
