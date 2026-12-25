package mqtt

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Files that aren't what the bridge left there are refused, and nothing is written through a link.
func TestDamagedOrLinkedFilesAreRefused(t *testing.T) {
	x, _, _, exports, _ := setup(t)
	p := Profile{Broker: x.manifest.Broker, Export: exports}
	dir := t.TempDir()
	conn := &changingFailure{}
	if err := Run(t.Context(), conn, dir, p, x.targets, "review", nil); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "discovery.json")
	whole, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "other")
	for name, damage := range map[string]func() error{
		"half": func() error { return os.WriteFile(path, whole[:len(whole)/2], 0600) },
		"none": func() error { return os.WriteFile(path, nil, 0600) },
		"open": func() error { return os.Chmod(path, 0640) },
		"link": func() error {
			if err := os.WriteFile(other, whole, 0600); err != nil {
				return err
			}
			if err := os.Remove(path); err != nil {
				return err
			}
			return os.Symlink(other, path)
		},
	} {
		if err := os.WriteFile(path, whole, 0600); err != nil {
			t.Fatal(err)
		}
		if err := damage(); err != nil {
			t.Fatal(err)
		}
		for _, mode := range []string{"serve", "withdraw", "review"} {
			err := Run(t.Context(), conn, dir, p, x.targets, mode, nil)
			if err == nil || conn.attempt != 0 {
				t.Fatalf("%s: %s went on with it: %v", name, mode, err)
			}
			if !strings.Contains(err.Error(), "discovery.json") {
				t.Errorf("%s: %s doesn't say which file: %v", name, mode, err)
			}
		}
		if name == "link" {
			if now, err := os.ReadFile(other); err != nil || string(now) != string(whole) {
				t.Fatal("wrote through the link")
			}
			os.Remove(path)
		}
		os.Remove(path)
	}
}

func TestSecondServiceIsRefused(t *testing.T) {
	x, b, d, exports, _ := setup(t)
	p := Profile{Broker: x.manifest.Broker, Export: exports}
	dir := t.TempDir()
	if err := Run(t.Context(), nil, dir, p, x.targets, "review", nil); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	first := &loopDialer{b: &loopBroker{localBus: b, d: d}}
	online := make(chan struct{})
	first.cancel = func() { close(online) }
	done := make(chan error, 1)
	go func() { done <- Run(ctx, first, dir, p, x.targets, "serve", nil) }()
	<-online
	second := &changingFailure{}
	for _, mode := range []string{"serve", "withdraw", "review"} {
		if err := Run(t.Context(), second, dir, p, x.targets, mode, nil); err == nil || second.attempt != 0 {
			t.Errorf("%s beside a running service: %v", mode, err)
		}
	}
	stop()
	<-done
}

// The unit is the user's as soon as it differs, or is a link.
func TestUnitThatIsALinkStays(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux user unit")
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "rimokon")
	if err := Install(dir, exe); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "systemd/user", unitName)
	own := filepath.Join(dir, "own.service")
	if err := os.Rename(path, own); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(own, path); err != nil {
		t.Fatal(err)
	}
	if Install(dir, exe) == nil || Remove(dir, exe) == nil {
		t.Error("took a link for its own unit")
	}
	if to, err := os.Readlink(path); err != nil || to != own {
		t.Error("the link is gone:", err)
	}
	left, err := filepath.Glob(filepath.Join(dir, "systemd/user/.*"))
	if err != nil || len(left) != 0 {
		t.Error("left behind:", left, err)
	}
}
