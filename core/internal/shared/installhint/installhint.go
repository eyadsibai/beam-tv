// Package installhint gives users the installation command for their host.
package installhint

import (
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

type system int

const (
	unknown system = iota
	macOS
	omarchy
	arch
	debian
	fedora
	nixos
	enterpriseLinux
)

// Commands holds the installation instructions for one dependency. Omarchy
// uses the Arch instructions unless it has a package of its own.
type Commands struct {
	Mac, Omarchy, Arch, Debian, Fedora, Nix string
	Help                                    string
}

// Hint gives the host's command, or a labeled list if the host is unknown.
func (c Commands) Hint() string {
	return c.forSystem(currentSystem())
}

var releasePaths = []string{"/etc/os-release", "/usr/lib/os-release"}

func currentSystem() system {
	return hostSystem(runtime.GOOS, releasePaths...)
}

func (c Commands) forSystem(host system) string {
	options := [...]struct{ command, name string }{
		macOS:   {c.Mac, "macOS"},
		omarchy: {c.Omarchy, "Omarchy"},
		arch:    {c.Arch, "Arch"},
		debian:  {c.Debian, "Debian, Ubuntu"},
		fedora:  {c.Fedora, "Fedora"},
		nixos:   {c.Nix, "NixOS"},
	}
	if host == omarchy && c.Omarchy == "" {
		host = arch
	}
	if host != unknown && host != enterpriseLinux {
		if command := options[host].command; command != "" {
			return command
		}
		return c.Help
	}
	var hints []string
	for _, option := range options {
		if option.command != "" {
			hints = append(hints, option.command+" ("+option.name+")")
		}
	}
	if c.Help != "" {
		hints = append(hints, c.Help)
	}
	return strings.Join(hints, " | ")
}

func hostSystem(goos string, releasePaths ...string) system {
	switch goos {
	case "darwin":
		return macOS
	case "linux":
		return linuxSystem(readRelease(releasePaths))
	}
	return unknown
}

// readRelease is the first os-release file there is, or nothing.
func readRelease(paths []string) string {
	for _, path := range paths {
		if data, err := os.ReadFile(path); err == nil {
			return string(data)
		}
	}
	return ""
}

func releaseFields(release string) map[string]string {
	fields := map[string]string{}
	for _, line := range strings.Split(release, "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			fields[key] = strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}
	return fields
}

func linuxSystem(release string) system {
	ids := map[string]system{
		"omarchy": omarchy, "arch": arch, "debian": debian, "ubuntu": debian,
		"fedora": fedora, "rhel": enterpriseLinux, "centos": enterpriseLinux, "nixos": nixos,
	}
	fields := releaseFields(release)
	if host := ids[fields["ID"]]; host != unknown {
		return host
	}
	for _, name := range strings.Fields(fields["ID_LIKE"]) {
		if host := ids[name]; host != unknown {
			return host
		}
	}
	return unknown
}

func packages(mac, arch, debian, fedora, nix string) Commands {
	return Commands{
		Mac: "brew install " + mac, Arch: "sudo pacman -S " + arch,
		Debian: "sudo apt install " + debian, Fedora: "sudo dnf install " + fedora,
		Nix: "nix profile install nixpkgs#" + nix,
	}
}

var (
	ADB    = packages("android-platform-tools", "android-tools", "adb", "android-tools", "android-tools")
	CEC    = packages("libcec", "libcec", "cec-utils", "libcec", "libcec")
	MPV    = packages("mpv", "mpv", "mpv", "mpv", "mpv")
	FFmpeg = packages("ffmpeg", "ffmpeg", "ffmpeg", "ffmpeg (enable RPM Fusion first at https://rpmfusion.org/Configuration. If ffmpeg-free is installed, run sudo dnf swap ffmpeg-free ffmpeg --allowerasing)", "ffmpeg")
	YTDLP  = packages("yt-dlp", "yt-dlp", "yt-dlp", "yt-dlp", "yt-dlp")

	sunshine = Commands{
		Mac:     "brew install lizardbyte/homebrew/sunshine",
		Omarchy: "sudo pacman -S sunshine",
		Arch:    "yay -S sunshine",
		Debian:  "download the .deb for your release from https://github.com/LizardByte/Sunshine/releases, then run: sudo apt install ./sunshine-*.deb",
		Fedora:  "sudo dnf copr enable lizardbyte/stable && sudo dnf install Sunshine",
		Nix:     "set services.sunshine.enable = true; in your NixOS configuration",
		Help:    "see https://docs.lizardbyte.dev/projects/sunshine/ for your distribution",
	}
	Hyprland = Commands{
		Arch: "sudo pacman -S hyprland", Fedora: "sudo dnf install hyprland",
		Nix:  "set programs.hyprland.enable = true; in your NixOS configuration",
		Help: "see the Hyprland installation guide for your distribution at https://wiki.hypr.land/Getting-Started/Installation/",
	}
	WebOSDevManager = Commands{
		Help: "Download and open the app from https://github.com/webosbrew/dev-manager-desktop/releases/latest. To launch it with Rimokon, put webos-dev-manager or dev-manager-desktop on your PATH",
	}
)

// SunshineHint uses Homebrew where the distro has no recipe and brew is available.
func SunshineHint() string {
	return sunshineHint(currentSystem(), func() bool {
		_, err := exec.LookPath("brew")
		return err == nil
	})
}

func sunshineHint(host system, hasBrew func() bool) string {
	if host == unknown || host == enterpriseLinux {
		if hasBrew() {
			return sunshine.Mac
		}
		return sunshine.Help
	}
	return sunshine.forSystem(host)
}

// newerThan is whether a release, "26.04" say, is of a later number than major.
func newerThan(version string, major int) bool {
	number, _, _ := strings.Cut(version, ".")
	n, err := strconv.Atoi(number)
	return err == nil && n > major
}

// QuickshellHint says how to get Quickshell, which the remote and caster windows need, with the Qt
// modules and the font for the icons that its package doesn't bring. Not every release of Debian and
// Ubuntu has a package: where there's none, it names the remotes without it.
func QuickshellHint() string {
	return quickshellHint(readRelease(releasePaths))
}

func quickshellHint(release string) string {
	const (
		packageNames = "quickshell qml6-module-qtquick-controls qml6-module-qtquick-layouts"
		guide        = " (the steps, and the font for the icons: https://github.com/eyadsibai/rimokon/blob/main/docs/install.md#ubuntu-debian-fedora)"
	)
	quickshell := packages("quickshell", "quickshell", "", "quickshell cascadia-mono-nf-fonts", "quickshell")
	quickshell.Mac, quickshell.Debian = "", "" // on a Mac, the windows are in the Mac app
	quickshell.Help = "see https://quickshell.org/ for your distribution"
	fields := releaseFields(release)
	version := fields["VERSION_ID"]
	switch id := fields["ID"]; {
	case id == "debian" && version == "13":
		quickshell.Debian = "turn on Debian's backports, then run: sudo apt install -t trixie-backports " + packageNames + guide
	case id == "debian" && (version == "" || newerThan(version, 13)): // testing and unstable have no version
		quickshell.Debian = "sudo apt install " + packageNames + guide
	case id == "ubuntu" && newerThan(version, 25):
		quickshell.Debian = "sudo add-apt-repository ppa:avengemedia/danklinux && sudo apt install " + packageNames + guide
	case id == "debian" || id == "ubuntu":
		name := map[string]string{"debian": "Debian", "ubuntu": "Ubuntu"}[id]
		quickshell.Debian = name + " " + version + " has no package for it. Without it, use: rimokon web (a remote in your browser) or rimokon remote (in this terminal)"
	}
	return quickshell.forSystem(linuxSystem(release))
}
