// Package installhint gives users the installation command for their host.
package installhint

import (
	"os"
	"runtime"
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
)

// Commands holds the installation instructions for one dependency. Omarchy
// uses the Arch instructions unless it has a package of its own.
type Commands struct {
	Mac, Omarchy, Arch, Debian, Fedora, Nix string
	Help                                    string
}

// Hint gives the host's command, or a labeled list if the host is unknown.
func (c Commands) Hint() string {
	return c.forSystem(hostSystem(runtime.GOOS, "/etc/os-release", "/usr/lib/os-release"))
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
	if host != unknown {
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
	if len(hints) == 0 {
		return c.Help
	}
	return strings.Join(hints, "; ")
}

func hostSystem(goos string, releasePaths ...string) system {
	switch goos {
	case "darwin":
		return macOS
	case "linux":
		for _, path := range releasePaths {
			if data, err := os.ReadFile(path); err == nil {
				return linuxSystem(string(data))
			}
		}
	}
	return unknown
}

func linuxSystem(release string) system {
	ids := map[string]system{
		"omarchy": omarchy, "arch": arch, "debian": debian, "ubuntu": debian,
		"fedora": fedora, "rhel": fedora, "centos": fedora, "nixos": nixos,
	}
	var id, like string
	for _, line := range strings.Split(release, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch key {
		case "ID":
			id = value
		case "ID_LIKE":
			like = value
		}
	}
	if host := ids[id]; host != unknown {
		return host
	}
	for _, name := range strings.Fields(like) {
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
	JQ     = packages("jq", "jq", "jq", "jq", "jq")
	FFmpeg = packages("ffmpeg", "ffmpeg", "ffmpeg", "ffmpeg", "ffmpeg")
	YTDLP  = packages("yt-dlp", "yt-dlp", "yt-dlp", "yt-dlp", "yt-dlp")
	Python = packages("python", "python", "python3", "python3", "python3")

	Sunshine = Commands{
		Mac:     "brew install lizardbyte/homebrew/sunshine",
		Omarchy: "sudo pacman -S sunshine",
		Arch:    "yay -S sunshine",
		Debian:  "download the .deb for your release from https://github.com/LizardByte/Sunshine/releases, then run: sudo apt install ./sunshine-*.deb",
		Fedora:  "sudo dnf copr enable lizardbyte/stable && sudo dnf install Sunshine",
		Nix:     "set services.sunshine.enable = true; in your NixOS configuration",
	}
	Hyprland = Commands{
		Arch: "sudo pacman -S hyprland", Fedora: "sudo dnf install hyprland",
		Nix:  "set programs.hyprland.enable = true; in your NixOS configuration",
		Help: "see the Hyprland installation guide for your distribution at https://wiki.hypr.land/Getting-Started/Installation/",
	}
	WebOSDevManager = Commands{
		Help: "Download and open the installer for your system from https://github.com/webosbrew/dev-manager-desktop/releases/latest",
	}
)
