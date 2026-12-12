package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/sanskarchoudhry/job-radar/internal/config"
)

func TestLoadDotEnv(t *testing.T) {
	t.Run("loads quoted and unquoted variables while ignoring comments", func(t *testing.T) {
		dir := t.TempDir()
		envPath := filepath.Join(dir, ".env")
		content := `
# Gemini credentials
GEMINI_API_KEY="secret-test-key"
export CUSTOM_VAR='hello-world'
UNQUOTED_VAR=42
`
		if err := os.WriteFile(envPath, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		t.Setenv("GEMINI_API_KEY", "")
		os.Unsetenv("GEMINI_API_KEY")
		os.Unsetenv("CUSTOM_VAR")
		os.Unsetenv("UNQUOTED_VAR")

		if err := config.LoadDotEnv(envPath); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		if got := os.Getenv("GEMINI_API_KEY"); got != "secret-test-key" {
			t.Errorf("GEMINI_API_KEY = %q, want secret-test-key", got)
		}
		if got := os.Getenv("CUSTOM_VAR"); got != "hello-world" {
			t.Errorf("CUSTOM_VAR = %q, want hello-world", got)
		}
		if got := os.Getenv("UNQUOTED_VAR"); got != "42" {
			t.Errorf("UNQUOTED_VAR = %q, want 42", got)
		}
	})

	t.Run("does not overwrite existing environment variables", func(t *testing.T) {
		dir := t.TempDir()
		envPath := filepath.Join(dir, ".env")
		_ = os.WriteFile(envPath, []byte(`GEMINI_API_KEY="from-file"`), 0o600)

		t.Setenv("GEMINI_API_KEY", "from-shell")
		if err := config.LoadDotEnv(envPath); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got := os.Getenv("GEMINI_API_KEY"); got != "from-shell" {
			t.Errorf("expected shell env to take precedence, got %q", got)
		}
	})

	t.Run("ignores missing .env file", func(t *testing.T) {
		if err := config.LoadDotEnv(filepath.Join(t.TempDir(), "nonexistent.env")); err != nil {
			t.Fatalf("expected nil error for missing file, got %v", err)
		}
	})
}
