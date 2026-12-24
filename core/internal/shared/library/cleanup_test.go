package library

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/shared/config"
)

func TestSignOutWithUncertainLibraryReferences(t *testing.T) {
	for _, fault := range []string{"invalid-token", "unreadable-token", "unreadable-settings"} {
		t.Run(fault, func(t *testing.T) {
			url, seen := serve(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) })
			alias := Library{Name: "alias", Kind: "jellyfin", URL: url}
			home(t, alias)
			unlock, err := LockMutation(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer unlock()
			switch fault {
			case "invalid-token":
				if err := os.WriteFile(TokenFile(alias.Name), []byte("incomplete token JSON"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "unreadable-token", "unreadable-settings":
				path := TokenFile(alias.Name)
				if fault == "unreadable-settings" {
					path = config.ConfigFile()
				}
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := (Library{Name: "old", Kind: "jellyfin", URL: url}).With(secret).SignOutIfUnusedHeld(context.Background()); err == nil || len(seen()) != 0 {
				t.Errorf("cleanup did not keep the possibly shared session: error %v, requests %d", err, len(seen()))
			}
		})
	}
}

func TestUnsavedPlainSettingsLogKeepsValuesPrivate(t *testing.T) {
	err := unsaved("couldn't save the library: ", config.NotPlain{
		Path: "fixture-config", Line: 2, Why: "write it as TOKEN=fixture-private-value",
	})
	if got := LogText(err); got != "couldn't save the library: line 2 of the settings isn't a plain value" {
		t.Error("the wrapped settings failure did not preserve its safe log text")
	}
}

// The settings lock pauses a mutation after its token changed but before the config
// write. A filesystem failure at that point makes both the write and its rollback fail.
func TestLibraryMutationReportsTokenRollbackFailure(t *testing.T) {
	for _, action := range []string{"replace", "new", "remove"} {
		t.Run(action, func(t *testing.T) {
			l := Library{Name: "one", Kind: "plex", URL: "http://127.0.0.1:9"}
			home(t, l)
			if action == "new" {
				l.Name = "two"
			}
			unlock, err := LockMutation(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer unlock()
			release, err := config.LockState(context.Background(), "settings.lock")
			if err != nil {
				t.Fatal(err)
			}
			releaseSettings := sync.OnceFunc(release)
			defer releaseSettings()

			var result error
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				if action == "remove" {
					result = l.ForgetHeld()
				} else {
					_, _, result = l.With("replacement-fixture").SaveHeld(false)
				}
			}()
			defer func() {
				releaseSettings()
				<-finished
			}()
			file := TokenFile(l.Name)
			for deadline := time.Now().Add(5 * time.Second); ; {
				data, err := os.ReadFile(file)
				if action == "remove" && os.IsNotExist(err) || action != "remove" && strings.Contains(string(data), "replacement-fixture") {
					break
				}
				select {
				case <-finished:
					t.Fatal("the mutation ended before reaching the held settings lock")
				default:
				}
				if time.Now().After(deadline) {
					t.Fatal("the token was not changed")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			if err := os.Mkdir(file, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(file, "obstruction"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(config.ConfigFile()); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(config.ConfigFile(), 0o700); err != nil {
				t.Fatal(err)
			}
			releaseSettings()
			<-finished
			const message = "couldn't restore the library token"
			if result == nil || !strings.Contains(result.Error(), message) || !strings.Contains(LogText(result), message) {
				t.Error("the failed token rollback was not reported to the user and log")
			}
		})
	}
}
