package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/eyadsibai/beam-tv/core/internal/shared/apps"
)

func TestAppCacheUsesPrivateTemporaryFiles(t *testing.T) {
	home := sandbox(t, "")
	cache := appsCache{name: "living", kind: "lg", host: "127.0.0.1"}
	if err := os.MkdirAll(filepath.Dir(cache.file()), 0o700); err != nil {
		t.Fatal(err)
	}
	protected := filepath.Join(home, "protected")
	if err := os.WriteFile(protected, []byte("leave me alone\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(protected, cache.file()+".tmp"); err != nil {
		t.Fatal(err)
	}
	want := []apps.Listed{{ID: "a", Name: "A"}}
	cache.write(want)
	if got, err := os.ReadFile(protected); err != nil || string(got) != "leave me alone\n" {
		t.Errorf("a refresh changed the linked file: %q (%v)", got, err)
	}
	if info, err := os.Lstat(cache.file()); err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Errorf("the cache is not a private regular file: %v (%v)", info, err)
	}
	if got, ok := cache.read(0); !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("read after refresh: %v, %v", got, ok)
	}
}

// A saved list that isn't a JSON object is no list, at any age.
func TestAppCacheThatIsntAnObject(t *testing.T) {
	sandbox(t, "")
	cache := appsCache{name: "living", kind: "lg", host: "127.0.0.1"}
	if err := os.MkdirAll(filepath.Dir(cache.file()), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{`[]`, `[{"kind": "lg", "host": "127.0.0.1"}]`, `"x"`, `3`, `null`, `true`} {
		if err := os.WriteFile(cache.file(), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, age := range []time.Duration{0, appsCacheFor} {
			if got, ok := cache.read(age); ok || got != nil {
				t.Errorf("%s (max age %v): %v, %v", text, age, got, ok)
			}
		}
	}
}
