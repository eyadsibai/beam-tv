# Security policy

Beam controls TVs and speakers on your home network, keeps pairing keys and tokens on your computer, and can serve a remote to phones on your Wi-Fi. If you find a way to misuse any of that, please tell us privately first.

## Reporting a vulnerability

**Don't open a public issue.** Report it through GitHub's private vulnerability reporting: on the repository's **Security** tab, choose **Report a vulnerability**. Only the maintainer sees the report, and the fix can be discussed there before anything is public.

Please include what you found, the Beam version (`beam version`) and system, and how to reproduce it. Redact your own network addresses, MAC addresses, tokens and keys.

The maintainer aims to acknowledge a report within 7 days, and to agree a disclosure date with you once a fix is ready. You'll be credited in the release notes unless you'd rather not be.

## What's in scope

- `beam web` (the phone and tablet remote): its key, cookie and what it lets a request run
- `beam mcp`, and the commands it lets an AI app run
- The caster's HTTP server: what it shares, to whom, and for how long
- Pairing keys, tokens and certificates in `~/.config/beam/keys/`, and saved Jellyfin and Plex tokens
- Anything that leaks a link's token, a file path or typed text into a command line, a log or another device
- The browser extension and bookmarklet
- The installers and packages (AUR, Homebrew, Nix, `install.sh` and the release assets)

Out of scope: weaknesses in the TVs' or speakers' own software, and attacks that need someone who already controls your user account. Beam's [security notes](docs/configuration.md#security-notes) describe what it trusts and why. Beam has no cloud service, so there's no server of ours to test.

## Supported versions

Fixes go into the latest release. Please check a report against it, or against `main`.
