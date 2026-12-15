package installhint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostHint(t *testing.T) {
	for _, tc := range []struct{ name, goos, release, want string }{
		{"Mac", "darwin", "ID=arch\n", "brew install android-platform-tools"},
		{"Arch", "linux", "ID=arch\n", "sudo pacman -S android-tools"},
		{"Omarchy", "linux", "ID=omarchy\nID_LIKE=arch\n", "sudo pacman -S android-tools"},
		{"Debian", "linux", "ID=debian\n", "sudo apt install adb"},
		{"Mint", "linux", "ID=linuxmint\nID_LIKE='ubuntu debian'\n", "sudo apt install adb"},
		{"Fedora", "linux", `ID="fedora"`, "sudo dnf install android-tools"},
		{"Rocky", "linux", `ID=rocky
ID_LIKE="rhel centos fedora"`, "sudo dnf install android-tools"},
		{"NixOS", "linux", "ID=nixos\nID_LIKE=debian\n", "nix profile install nixpkgs#android-tools"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release := filepath.Join(t.TempDir(), "os-release")
			if err := os.WriteFile(release, []byte(tc.release), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := ADB.forSystem(hostSystem(tc.goos, release)); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestUnknownHostHint(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "os-release")
	got := ADB.forSystem(hostSystem("linux", missing))
	for _, host := range []system{macOS, arch, debian, fedora, nixos} {
		if want := ADB.forSystem(host); !strings.Contains(got, want) {
			t.Errorf("fallback %q is missing %q", got, want)
		}
	}
}

func TestMacHintsNeverSuggestPacman(t *testing.T) {
	for _, commands := range []Commands{ADB, CEC, MPV, JQ, FFmpeg, YTDLP, Python, Sunshine, Hyprland, WebOSDevManager} {
		if got := commands.forSystem(macOS); got == "" || strings.Contains(got, "pacman") {
			t.Errorf("macOS hint: %q", got)
		}
	}
}

func TestSunshineTracksHowTheSystemShipsIt(t *testing.T) {
	for host, want := range map[system]string{
		omarchy: "sudo pacman -S sunshine", arch: "yay -S sunshine", nixos: "services.sunshine.enable",
		debian: "sudo apt install ./sunshine-*.deb", fedora: "sudo dnf install Sunshine",
	} {
		if got := Sunshine.forSystem(host); !strings.Contains(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestUbuntuHyprlandHintNamesTheInstallationGuide(t *testing.T) {
	host := linuxSystem("ID=ubuntu\nID_LIKE=debian\n")
	got := Hyprland.forSystem(host)
	if !strings.Contains(got, "Hyprland") || !strings.Contains(got, "https://wiki.hypr.land/Getting-Started/Installation/") {
		t.Errorf("Ubuntu hint should name the Hyprland installation guide, got %q", got)
	}
}
