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
	release := filepath.Join(t.TempDir(), "os-release")
	if err := os.WriteFile(release, []byte("ID=ubuntu"), 0o600); err != nil {
		t.Fatal(err)
	}
	if host := hostSystem("linux", missing, release); host != debian {
		t.Errorf("fallback os-release: got %v, want Debian", host)
	}
	for _, release := range []string{"ID=other", "ID=rhel\nID_LIKE=fedora", "ID=centos", "ID=rocky\nID_LIKE=\"rhel centos fedora\""} {
		if hint := ADB.forSystem(linuxSystem(release)); hint != got {
			t.Errorf("%q: got %q, want the labeled list %q", release, hint, got)
		}
	}
	for _, host := range []system{macOS, arch, debian, fedora, nixos} {
		if want := ADB.forSystem(host); !strings.Contains(got, want) {
			t.Errorf("fallback %q is missing %q", got, want)
		}
	}
}

func TestMacHintsNeverSuggestPacman(t *testing.T) {
	for _, commands := range []Commands{ADB, CEC, MPV, FFmpeg, YTDLP, sunshine, Hyprland, WebOSDevManager} {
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
		if got := sunshine.forSystem(host); !strings.Contains(got, want) {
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

func TestSunshineOnOtherLinux(t *testing.T) {
	if got := sunshineHint(unknown, func() bool { return true }); got != sunshine.Mac {
		t.Errorf("with Homebrew: got %q, want %q", got, sunshine.Mac)
	}
	if got := sunshineHint(unknown, func() bool { return false }); got != sunshine.Help {
		t.Errorf("without Homebrew: got %q, want %q", got, sunshine.Help)
	}
}

func TestFedoraFFmpegNeedsRPMFusion(t *testing.T) {
	if got := FFmpeg.forSystem(fedora); !strings.Contains(got, "RPM Fusion") || !strings.Contains(got, "sudo dnf install ffmpeg") {
		t.Errorf("Fedora ffmpeg hint: %q", got)
	}
}

func TestUnknownHostHyprlandKeepsTheGuide(t *testing.T) {
	got := Hyprland.forSystem(unknown)
	if !strings.Contains(got, " | ") || !strings.Contains(got, Hyprland.Help) {
		t.Errorf("Hyprland fallback: %q", got)
	}
}

// Each command here opened the windows in a clean container of that system (#773).
func TestQuickshellHintGoesByTheRelease(t *testing.T) {
	const noPackage = "has no package for it"
	// Quickshell's package there doesn't bring them, and without them no window opens
	const modules = "qml6-module-qtquick-controls qml6-module-qtquick-layouts"
	for _, tc := range []struct{ name, release, want string }{
		{"Arch", "ID=arch\n", "sudo pacman -S quickshell"},
		{"Fedora", "ID=fedora\nVERSION_ID=45\n", "sudo dnf install quickshell cascadia-mono-nf-fonts"},
		{"Debian stable", "ID=debian\nVERSION_ID=\"13\"\n", "sudo apt install -t trixie-backports quickshell " + modules},
		{"Debian testing", "ID=debian\nVERSION_CODENAME=forky\n", "sudo apt install quickshell " + modules + " ("},
		{"an older Debian", "ID=debian\nVERSION_ID=\"12\"\n", "Debian 12 " + noPackage},
		{"a Debian of one digit", "ID=debian\nVERSION_ID=\"9\"\n", "Debian 9 " + noPackage},
		{"the Debian after it", "ID=debian\nVERSION_ID=\"14\"\n", "sudo apt install quickshell " + modules + " ("},
		{"Ubuntu 25.10", "ID=ubuntu\nID_LIKE=debian\nVERSION_ID=\"25.10\"\n", "Ubuntu 25.10 " + noPackage},
		{"Ubuntu 24.04", "ID=ubuntu\nID_LIKE=debian\nVERSION_ID=\"24.04\"\n", "Ubuntu 24.04 " + noPackage},
		{"Ubuntu 26.04", "ID=ubuntu\nID_LIKE=debian\nVERSION_ID=\"26.04\"\n", "ppa:avengemedia/danklinux && sudo apt install quickshell " + modules},
		{"Mint", "ID=linuxmint\nID_LIKE=\"ubuntu debian\"\nVERSION_ID=\"22.3\"\n", "https://quickshell.org/"},
		{"NixOS", "ID=nixos\n", "nix profile install nixpkgs#quickshell"},
		{"another system", "ID=other\n", "https://quickshell.org/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := quickshellHint(tc.release)
			if !strings.Contains(got, tc.want) || strings.Contains(got, "\n") {
				t.Errorf("got %q, want %q in it", got, tc.want)
			}
			// No package there has every icon (fonts-nerd-symbols lacks Netflix, YouTube and Plex): the
			// guide says where the font is
			if strings.Contains(tc.want, modules) && !strings.Contains(got, "docs/install.md#ubuntu-debian-fedora") {
				t.Errorf("%q doesn't point to the guide", got)
			}
			// Without a package, there's still a remote
			if strings.Contains(tc.want, noPackage) && !strings.Contains(got, "rimokon web") {
				t.Errorf("%q doesn't name another remote", got)
			}
		})
	}
}
