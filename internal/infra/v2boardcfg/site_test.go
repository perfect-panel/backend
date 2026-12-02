package conf

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSettingsJSONMustBeOneObject(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	for _, raw := range []string{"null", `{"app_url":"https://example.test"} {}`, "{} broken"} {
		if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadSite("", path); err == nil {
			t.Fatalf("accepted %q", raw)
		}
	}
}
