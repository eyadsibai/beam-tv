# Beam settings in TOML

Proposed for [#326](https://github.com/eyadsibai/beam-tv/issues/326), v0.11.0. This document is for maintainer approval before implementation. The migration targets the single native Go program. No implementation changes are part of this design review.

## 1. File and schema

The user settings file becomes `$XDG_CONFIG_HOME/beam/config.toml`, or `~/.config/beam/config.toml` when XDG_CONFIG_HOME is absent. The former `config` remains at its original path as a backup. An example of the new format follows. Replace the illustrative `<ip>` values with the appropriate device addresses when configuring a device.

```toml
default = "living_room"
apps = ["Netflix", "YouTube", "Plex"]
video_dirs = ["/home/you/Videos", "/home/you/Downloads"]

[cast]
hwenc = "auto"
dlna_port = 8765
proxy_dns = false
debug = false

[screen]
layout = "extend"
mode = "3840x2160@60"
scale = 2.0
pos = "auto-right"
audio = "tv"

[tv.living_room]
kind = "lg"
host = "<ip>"
mac = "aa:bb:cc:dd:ee:ff"
speaker = "arc"

[tv.bedroom]
kind = "androidtv"
host = "<ip>"
cast = "01234567-89ab-cdef-0123-456789abcdef"
adb = true
speaker = "den"

[tv.desk]
kind = "cec"
host = "auto"
addr = 0

[speaker.arc]
kind = "sonos"
host = "<ip>"

[speaker.den]
kind = "heos"
host = "<ip>"

[library.movies]
kind = "jellyfin"
url = "https://media.example.invalid"
user = "user-id"
server = "server-id"
```

A missing key continues to use the established default or a learned value. Only fields explicitly present in TOML override learned fields. Named tables use the current lowercase ASCII slug rules (`a-z`, digits, underscores); a quoted TOML key using the same name is accepted. Keep the order of named tables, including the first position of a name from the learned file, for the existing first-TV default, TV/speaker lists and library ordering. A Go map's iteration order must never choose the default TV. Preserve the selection semantics for exact names, unique prefixes, kind aliases, and an already saved selector that no longer names a TV.

### User settings mapping

| Old key | TOML key | Type | Default / behavior |
|---|---|---|---|
| `BEAM_TV` | `default` | string | First known TV if absent; preserve the saved selector |
| `BEAM_TV_<name>` | `[tv.<name>]` | table | See TV fields below |
| `BEAM_SPEAKER_<name>` | `[speaker.<name>]` | table | See speaker fields below |
| `BEAM_SONOS_<name>` | `[speaker.<name>]` | table | `kind = "sonos"`, `host` from the old value |
| `BEAM_LIBRARY_<name>` | `[library.<name>]` | table | See library fields below |
| `BEAM_APPS` | `apps` | array of strings | Netflix, YouTube, Prime Video, Plex when absent; ordered, deduplicated case-insensitively using the existing normalization |
| `BEAM_VIDEO_DIRS` | `video_dirs` | array of strings | The existing Videos, Downloads and Movies directories under HOME when absent |
| `CAST_HWENC` | `cast.hwenc` | string | `auto`, `vaapi`, `nvenc`, `videotoolbox`, `off` |
| `DLNA_PORT` | `cast.dlna_port` | integer | 8765; retain the caster’s accepted range 0–65535, including explicitly requesting a kernel-selected port as covered by #605 |
| `CAST_PROXY_DNS` | `cast.proxy_dns` | boolean | false; the former `1` enables proxy-side DNS with its existing restrictions |
| `CAST_DEBUG` | `cast.debug` | boolean | false; the former `1` enables caster debug logging |
| `TV_SCREEN_LAYOUT` | `screen.layout` | string | `extend` or `mirror` |
| `TV_SCREEN_MODE` | `screen.mode` | string | `3840x2160@60`; mode syntax remains the screen tool's |
| `TV_SCREEN_SCALE` | `screen.scale` | number (integer or finite float) | 2; positive scale; convert to a locale-independent decimal for the existing driver |
| `TV_SCREEN_POS` | `screen.pos` | string | `auto-right`; retain other position forms |
| `TV_SCREEN_AUDIO` | `screen.audio` | string | `tv` or `local` |
| `BEAM_NO_DISCOVERY` | `discovery.disabled` | boolean | false; preserve the environment override and all network guards |
| `BEAM_LOG_DEBUG` | `log.debug` | boolean | false; `beam logs --debug-on/off` changes it |
| `BEAM_LOG_MAX` | `log.max_bytes` | integer | 1048576; positive maximum log size, from `shared/beamlog` |
| `BEAM_WEB_PORT` | `web.port` | integer | 8770; 1–65535; `beam web --port` still wins |
| `http_proxy`, `https_proxy`, `ftp_proxy`, `all_proxy`, `no_proxy` and their exact uppercase forms | `environment.<exact key>` | string | Preserve distinct casing and values, including when both cases are supplied |

A new TOML array is a genuine array. `apps = []` and `video_dirs = []` explicitly select no items; absence selects the established defaults. An empty legacy `BEAM_APPS` or `BEAM_VIDEO_DIRS` selects the former default when migrated. Legacy apps use the current comma parser and legacy directories the current colon parser, including trimming, deduplication and empty entries. The new native accessors consume arrays directly, so paths with colons and app names with commas can be represented in TOML. Values must never be silently truncated by joining then splitting a TOML array. TOML strings are literal data, with standard TOML escaping and no shell expansion; defaults may use HOME internally. Literal `~` in a new path is not expanded by the shell or Beam unless a separately documented path feature is approved.

### Named TV fields

| Old TV word | TOML key under `tv.<name>` | Type | Meaning |
|---|---|---|---|
| first bare word | `kind` | string | Canonical `lg`, `samsung`, `androidtv`, `chromecast`, `dlna`, `cec`; accept existing aliases and preserve unknown kinds for existing unsupported-kind diagnostics |
| second bare word | `host` | string | Hostname, IPv4/IPv6 text, or CEC adapter (`auto`, device path). Keep provider-specific address syntax |
| `mac=` | `mac` | string | MAC as text, normalized by the existing MAC helper when used |
| `speaker=`, `sonos=` | `speaker` | string | A named speaker; the newer spelling wins when both are nonempty |
| `cast=` | `cast` | string | Android TV's Cast ID or `"no"` to select DLNA; preserve existing disabling aliases and warning on non-Android kinds |
| `addr=` | `addr` | integer | CEC logical address 0–14 (default 0) |
| `adb=` | `adb` | boolean | Android TV network debugging flag, from the existing `FlagOn` rule |
| `adbport=` | `adbport` | integer | Android wireless-debugging port, absent for default behavior |
| `api_port=` | `api_port` | integer | Remote API port, default 6466 |
| `pair_port=` | `pair_port` | integer | Pairing port, default 6467 |
| `sdb=` | `sdb` | boolean | Samsung app inventory via Tizen Studio, from the existing `FlagOn` rule |
| any other `word=value` | `extra.<word>` | string | Losslessly preserve other old fields, using quoted keys as needed. Do not give these fields new behavior |

The table name supplies `name`. Reject an ambiguous legacy record that tries to override the table name or contains an unrepresentable field, reporting its source line, rather than choosing a different device. `kind` and `host` can be absent in an individual file when the learned file supplies them, and empty fields that previously behaved as absent must migrate as absent. Explicit `false` must mask a learned `true`; projecting it to a removed field would re-enable the feature. For the new format, an explicit `speaker = ""` clears either learned speaker spelling. Convert legacy empty speaker fields according to the old effective rules, rather than turning them into a new explicit unlink. Keep `beam link none` removing a learned link as it does now. An explicitly specified `adbport`, `api_port`, `pair_port` or speaker port must be 1–65535. The existing device-level validation still owns the address syntax and diagnostics.

### Speakers and library servers

| Old word | TOML key | Type | Meaning |
|---|---|---|---|
| speaker first word (or legacy bare Sonos address) | `speaker.<name>.kind` | string | `sonos`, `heos`, `musiccast`, existing aliases normalized |
| speaker address | `speaker.<name>.host` | string | Host or literal address |
| speaker `zone=` | `speaker.<name>.zone` | string | MusicCast `main` or `zone2`–`zone4`; default main |
| speaker `pid=` | `speaker.<name>.pid` | string | HEOS player identifier, kept as text, including numeric-looking ids |
| speaker `port=` | `speaker.<name>.port` | integer | Per-speaker port when the driver supports it |
| other speaker words | `speaker.<name>.extra.<word>` | string | Preserve unknown words |
| library first word | `library.<name>.kind` | string | `jellyfin` or `plex` |
| library second word | `library.<name>.url` | string | Server URL, applying the existing trim/validation rules |
| library `user=` | `library.<name>.user` | string | User identifier |
| library `server=` | `library.<name>.server` | string | Server identity guard for queued items |
| other library words | `library.<name>.extra.<word>` | string | Preserve the original text, even where the present library reader ignores it |

The configuration never embeds a library token or a TV certificate as a new table field. The existing `keys/` hierarchy (including `keys/library/<name>.token`) stays byte-for-byte unchanged. Keep pairing and key ownership and permission checks. In the old configuration alone, two speaker entries for the same name resolve using `BEAM_SPEAKER_` over `BEAM_SONOS_`. During migration consolidate same-file aliases in that order, preserve their first list position, and convert the chosen record once. Today the learned file's modern speaker alias can beat a configured legacy Sonos alias because `Speakers` enumerates prefixes in two passes. I recommend resolving this cross-file collision according to the documented precedence (explicit user TOML wins the whole named speaker), and testing it as an intentional, reviewable compatibility decision. Regular speaker/library merge remains whole-entry, while TV merging is field by field.

### Environment compatibility and additional keys

The supported process environment remains exactly the existing interface. No renaming, no new environment variables required, and no requirement to edit shell profiles. For legacy files containing plain, permitted uppercase settings that have no dedicated TOML field, retain them in `[environment]` as strings, with the exact old key spelling. This avoids losing extension settings or user-supplied configuration that Beam exports to its tools. Do not translate arbitrary keys into native fields based on a substring. Apply `plainName`, `shellNames` and the existing proxy-case validation to these names too. Reject a duplicate dedicated key and environment alias in the same TOML document as ambiguous; a dedicated value should be edited at its typed path. The old per-name entity prefixes must be represented as named tables, with invalid names reported rather than silently dropped.

| Existing process-only interface | If already in the old config | Meaning |
|---|---|---|
| `LGTV_HOST`, `SAMSUNGTV_HOST`, `ANDROIDTV_HOST`, `CECTV_ADAPTER`, `CAST_HOST` | `environment.<exact key>` string | Directed address/adapter override for one invocation; still discouraged in saved config |
| `BEAM_TV_HOST`, `BEAM_TV_KIND` | `environment.<exact key>` string | Legacy direct tool and dispatch values; selected TV exported by Beam takes precedence as today |
| `BEAM_SPEAKER`, `BEAM_SONOS`, `BEAM_SONOS_HOST`, `BEAM_SONOS_NAME`, `BEAM_SPEAKER_KIND`, `BEAM_SPEAKER_OPTS` | exact string under `environment` | Speaker selection for one invocation and compatibility dispatch variables; named speakers still come from files |
| `LGTV_DEBUG`, `BEAM_DEBUG` | exact string under `environment` | Per-command debugging; `BEAM_DEBUG` retains its priority in the logger |
| `LGTV_DEVMODE_URL`, `LGTV_DEVMODE_TOKEN`, `LGTV_YT_DIAL`, `LGTV_YT_START`, `LGTV_YT_SETTLE`, `BEAM_SONOS_PORT` | exact string under `environment` | Existing Developer Mode/test overrides and timing/transport settings; keep the supplied string and existing validation |
| `MEDIA_*` and earlier `media`, `lgtv`, `samsungtv` layouts | existing `migrate.go` conversion first | Resolve their old selection and paths using #354's migration rules before producing named TOML tables |
| Other keys accepted by `plainName` and permitted by `shellNames`, except reserved test/authorization keys | exact string under `environment` | Preserve plain legacy pass-through, including future tool settings |
| `HOME`, `PATH`, `XDG_*`, `LD_*`, `DYLD_*`, shell state and internal `BEAM_CORE_*`/logging control variables | no TOML setting | Retain the existing refusal of these as file assignments |
| `BEAM_E2E_*`, `BEAM_TEST_*`, `BEAM_CONTRACT_*`, `BEAM_EMU_*`, `BEAM_EMULATOR_DIR`, and internal scene/sleep invocation markers | no TOML setting | Recommend reserving test and authorization values for the process or test harness. An accepted legacy file containing one is reported for relocation, with conversion deferred and no silent loss |

Keep any historically permitted literal secrets under their exact compatibility key only if already saved there; the new config is private, and migration diagnostics, support bundles and logs must never include values. Recommend putting secrets in the environment or existing keys storage. Never expand `$HOME`, arbitrary variable references, command strings or shell escapes during TOML reading or migration. `BEAM_NO_DISCOVERY=1` in the process must continue to constrain that process (and tests). A migrated config containing a discovery-disable setting must be checked before any network action. Preserve the existing equivalent flag interpretation for every legacy setting (`FlagOn` for ADB/SDB versus exact `1` for caster flags versus any nonempty non-`0` value for log debug and discovery). A TOML true/false becomes an explicit `1`/`0` only at the old string compatibility boundary.

## 2. Effective settings and environment order

Use one config-package snapshot for a command, constructed from the selected user file and the machine-written `learned` file, with separate typed settings, legacy environment projection and source identity. Keep the learned file's existing plain format and parser and write protocol. Do not automatically copy learned settings into TOML. Key presence is meaningful, and typed accessors handle arrays and explicit empty values. For compatibility, `Settings`, `TVs`, `Speakers`, `ResolveTV`, `ResolveSpeaker`, `ReadDispatchSettings` and `Setting` keep their current semantics at their boundaries while callers are moved to typed accessors where string projection is lossy. Retain driver kinds and `device.Config`/`SpeakerConfig` interfaces during this change.

1. Read and validate `learned` with the existing plain parser and the active user file with the appropriate parser. Learned entries form the starting snapshot, the user file wins on scalars and whole speaker/library records. Merge a TV's fields independently; its explicit speaker link suppresses either learned alias.
2. Normal `beam` dispatch reads the original process environment, overlays the learned settings, then the user settings when exporting to its native command or external helper. For non-selector settings the configured value wins the environment under `beam`, as currently documented. Preserve the setting value's absence versus explicit empty string semantics. This also preserves proxy forwarding. Build the exported environment from the same validated snapshot as TV selection, instead of rereading a file mid-command.
3. For a standalone compatibility name (`cast`, `dlna`, `tv-screen`), its nonempty environment setting wins, then user TOML, then learned, then the existing default. Preserve one-command directed host overrides and the current driver precedence. The background caster re-reads when it restarts, with the same `beam cast quit` instruction after edits.
4. Explicit `beam -t`, `-s`, a TV positional selector, then the environment `BEAM_TV`, `BEAM_SPEAKER` / `BEAM_SONOS` retain their precedence over the saved default/link for the command and scene steps. Preserve shell completion and list-specific selection behavior (lists themselves are from the files). A named entry supplied only by environment still does not appear in TV, speaker or library lists. Option flags such as `beam web --port` and screen options remain highest priority for their operation.
5. Unchanged files and directories: `learned`, `keys/`, `scenes/`, logs, queue, positions, runtime state. Log debug reads from a lightweight config-package read-only accessor instead of a second regexp scanner. No implicit migration, logging, network, or file writes from that accessor. Log and doctor diagnostics name paths/lines and types but redact values; invalid TOML must not cause a device action.

The compatibility layer may still produce scalar legacy values for native aliases and external helpers. Apps/video directories must use typed accessors for TOML arrays; joining them is only appropriate for representable existing string consumers. For discovery, recommend a deliberate safety exception to normal saved-setting precedence: an explicitly disabled discovery process (`BEAM_NO_DISCOVERY=1` or another currently recognized nonzero value) stays disabled even if `discovery.disabled = false` appears in its config. This closes the existing possibility that dispatch exports a config value over the test guard. Sealed simulation subprocesses still explicitly opt into discovery with `0`. Test the two precedence cases and keep all real-device authorization controls out of settings export.

## 3. Automatic migration and recovery

The existing `cli.settingsReady`, `config.Migrate`, `ReadDispatchSettings`, and the compatibility-alias entry points are the integration points. Separate the existing ancient-layout migration from the one-time TOML conversion, using one settings lock rather than acquiring it recursively. All ordinary commands which need settings, including the first direct compatibility invocation, can migrate. `--help`, `version`, shell completion, diagnostic previews, and read-only export never create files or acquire a migration lock. `beam doctor` reports the active path, pending conversion or invalid input without modifying it.

| State at command start | Proposed behavior |
|---|---|
| `config.toml` exists, with or without `config` | TOML authoritative; do not parse, merge, rewrite or delete the old backup. A malformed, unreadable or dangling TOML path reports its own failure and does not silently fall back to stale settings |
| Both files missing | Continue from learned/defaults. The first Beam-owned setting write creates TOML, while preserving keys and scenes |
| Only a regular writable `config` exists | Validate all lines, complete the previous old-layout migration if needed, and write a complete new TOML document. Leave original `config` exactly where it was |
| Only a symlinked or read-only `config` exists | Continue reading legacy with strict validation and the current learned-file behavior; offer explicit export. See next section |
| Migration interrupted before final publication | Old file still authoritative, clean only Beam's own abandoned temporary files in writable destinations, retry on next eligible command |
| Migration interrupted after final publication | Complete TOML is authoritative; original file is still the backup, no duplicate conversion |

Reuse `plain.go`, `strict.go` (`firstNotPlain`, `NotPlain`) and `migrate.go` (#354) to validate the old bytes, including UTF-8, CRLF, quoting and `export`. Reject shell commands, variable references, substitutions, unsupported escapes and multiple assignments before creating TOML. Existing strict diagnostics identify the original path and line with corrections where safe, preserving the exit 2 behavior. Keep diagnostics redacted in the web/MCP/sleep timer and support logs. For an ancient pre-Beam layout, finish copying its devices, keys and scenes with its established validation and prepared-migration recovery, then convert the resulting plain file. If TOML is already present, do not let an old backup supply settings again. Separate any remaining key/scene migration that is independent of the settings format.

For valid plain input, use the actual legacy parsing semantics and original source order: last real assignment wins while name order remains first occurrence, comments and disabled examples have no effect. Normalize aliases and typed flags explicitly, preserve unknown plain settings and words, and never import ambient environment values into the new user file. Keep helpful source comments on the converted blocks where the mapping is unambiguous (convert inline comments to TOML comments, retain preceding and standalone comments in order where practical). The original, immutable backup preserves every original byte and comment. If an otherwise plain but semantically unrepresentable value is encountered, report its line, defer conversion, keep the old file readable for commands that previously tolerated that value, and preserve the existing command-specific error when that setting is used. Never silently invent a new device, drop a value, or write a partial conversion.

Under `lockSettings()` re-read both logical paths with `Lstat` and the resolved source identity, check all inputs before staging, validate an in-memory candidate, and compare its typed interpretation with the original settings (excluding intentional alias changes approved here). Reuse `change.go`'s validated snapshot, permission-preserving temp staging (`beside`), sync and interrupted-write cleanup from #615. For a newly generated TOML file, create a private `config.toml.<n>` temp within the writable destination directory, flush and close it, and publish it atomically **only if the final path is absent** (for example, a same-filesystem hard link from the complete temp followed by unlinking the temp; use an equivalent no-clobber operation where available). A failed publication leaves legacy in use. Recheck source bytes, modes and symlink target before publication so a concurrent editor does not lose an update. Do not use an overwriting rename to publish over an independently created TOML. Sync the directory after publication. Preserve `0600` on new TOML and the user's existing mode on later changes, and recover only recognized Beam temp names under the same lock. Tests will signal a subprocess immediately before and after publication and prove the active files and old backup contents. Validate that two simultaneous first commands produce one complete file and that an independent editor or retargeted symlink wins safely.

I recommend keeping the legacy reader throughout v0.11.x and beyond that for explicitly managed read-only legacy files until the maintainer agrees to remove it. Regular writable old files migrate once. After migration, subsequent old-file edits are ignored; users should edit TOML. Rollback to an older Beam binary continues to see the original backup and current learned file, but it cannot see new user TOML edits. Document that limitation and never regenerate old config from TOML on each write.

## 4. Managed and read-only configuration

A home-manager link may point into `/nix/store`, while a dotfiles link may point to a writable repository. Automatic format migration must not infer authority from a writable parent alone. I recommend treating **any legacy symlink** (file or managed directory) as externally managed and leaving it in use until the owner installs a TOML file. Do not create a sibling file through the resolved link, scan the resolved store directory, replace the link, chmod it, rename the original, or write a new local TOML that masks a managed old file. A regular old file whose parent or file is unwritable also stays in legacy mode. Detect this before allocating a temp or calling directory enumeration. Handle permission errors at publication as a deferred migration too, leaving the valid old config usable.

Provide `beam settings export-toml` (new command, with `--help`) which validates and prints the proposed conversion of the user config alone to stdout. It uses neither learned values nor the process environment to synthesize saved settings. It reads the old file without modifying anything when that is the active file; when TOML is already active an export can emit its existing validated content. Emit nothing incomplete when validation fails. This is an explicit user-requested export, so an output containing the user's settings is never copied to telemetry or logs. A dotfiles owner can capture the output in a writable file of their choice, inspect it, then manage the new link via home-manager or install the reviewed file at the configured path. Avoid redirection into the old source or managed destination. Example for a private scratch destination:

```sh
umask 077
beam settings export-toml > "$HOME/config.toml.review"
```

On the first config-dependent invocation when conversion is deferred, say once on stderr that Beam still reads the existing file and give the export command and logical TOML path to put in dotfiles/home-manager. A private state marker keyed by that source identity can prevent repeated messages. If the marker cannot be written or the process is a background worker/completion, continue without failing the command; `beam doctor` can always display the status. Do not emit migration notices on JSON/stdout interfaces. A valid read-only legacy configuration must not fail merely because it cannot migrate. Settings changes continue to follow current behavior while legacy is active: learned writes go to `state/beam/learned`, and deliberate changes to user-owned read-only values such as `beam use` or `forget` retain their existing clear edit-the-file refusal. Once a new user TOML link is installed, a writable existing TOML link is edited through its target using the existing link-preserving behavior; an unwritable TOML link is treated as user-owned, with learned writes continuing where appropriate. Refuse write targets aliasing the old backup or learned file. The test suite will use temporary directories, real symlinks, read-only paths and permission-denial fixtures, including a directory which records any attempted scan/write. No actual `/nix/store` or user dotfiles are needed.

## 5. Comment-preserving edits

Maintain a semantic snapshot and the original TOML byte buffer. Do not decode and re-marshal a user's file on each change. Use the parser's expression boundaries and key paths to find the exact owned value or table. Maintain the input's trivia (comments, whitespace, blank lines, newlines, key spelling, table ordering and unknown values). Encode only the changed scalar/array or newly inserted table with the TOML library and splice the relevant byte range. For an unset or forgotten field remove only its assignment, retaining a trailing inline comment as a standalone comment if needed. For forgetting a TV or library remove its owned table's assignments and header (including subordinate `extra` tables), keeping independent comments and every other table. Insertion of new root fields occurs before the first table; a new named table is appended in ordering semantics. A field in a dotted/quoted key or inline table is located by its semantic path, not regex on a guessed line. For inline tables, multiline strings and arrays whose safe splice cannot be established, report a specific edit refusal or perform a validated local rewrite of only the affected owned entry, preserving its comments. Never fall back to a whole-file format pass. The implementation must prove support for all canonical forms plus common valid dotted/quoted/inline and multiline variants before approval; any rare unsupported edit layout must be called out in the implementation PR and leave bytes untouched.

Integrate with `change.go`/`edit.go` operations and `write.go`'s `SetTVFields`, `newTV`, `saveCurrentTV`, setup snapshot and rollback (`setup.go`), library writes, and `SetLogDebug`. Model changes as key-path edits under the same settings lock, using the existing legacy editor for learned and for deferred old configs. `beam setup` updates only its owned host, kind, MAC and capability fields, keeping unrelated fields and comments (changing a device kind follows existing handling for fields invalid for the new kind). `beam use` changes only `default`, link changes the linked speaker fields, `forget` removes only the selected record and updates default if required, `beam logs --debug-on/off` changes `log.debug`, and `beam library add/remove` changes its own record and keys with rollback semantics retained. All operations validate both sources and the proposed output before writing, preserve existing permission and symlink behavior, re-check changed/unchanged inputs, and use the existing atomic staging/rollback of partial two-file changes. Re-decode the spliced result and compare all untouched semantic fields and all unrelated byte ranges. A parser or revalidation failure cannot write file data. If a future setting requires a new TOML edit capability, prove it with a failing regression fixture before expanding the editor.

## 6. TOML dependency and reproducible builds

Recommend the MIT-licensed `github.com/pelletier/go-toml/v2` at a reviewed, pinned stable tag. At the time of this design the [v2.4.3 release](https://github.com/pelletier/go-toml/releases/tag/v2.4.3) is the latest published release and its module declares Go 1.21 with no module requirements. Beam's minimum Go 1.24 is sufficient. The maintained decoder handles real TOML syntax, duplicate-key errors and typed decoding. Its [AST parser](https://pkg.go.dev/github.com/pelletier/go-toml/v2/unstable) exposes expression nodes, comments and source ranges. I recommend using the stable decoder for validation and the pinned AST API in one private source-edit adapter to locate owned spans, protected by explicit byte-preservation and upgrade tests. The AST API is marked unstable by its maintainers, so isolate it and do not depend on a prerelease edit API. A newer source-edit API on the library's development branch is an option when released and proven by those same tests. A custom general-purpose parser would be substantial and easy to get wrong with strings, comments, escape sequences and nesting. [BurntSushi/toml](https://github.com/BurntSushi/toml) also has a mature decoder; its metadata enumerates keys, but the source-range API is the deciding requirement here.

One dependency is an explicit exception to the project's present standard-library-only guidance; the implementation PR must include the maintainer's approval, module pin, `go.sum`, license, dependency update instructions and relevant documentation. To keep sealed and offline builds functioning, I recommend committing Go's generated `core/vendor` for the one dependency, including its license and module manifest, then verifying its correspondence with the pinned module. No fetch in sealed tests, install at runtime, or extra binary. Update `flake.nix`'s vendor configuration/comment and offline Nix checks to use the checked-in vendor tree (confirm the `buildGoModule` behavior for both Linux and Darwin; if Nix requires a vendor hash instead, update it and prove the checkout build uses the same sources). Change AUR's `-mod=readonly` to `-mod=vendor` where required. Keep `scripts/android-tv-emulator`'s sealed standalone helper build offline; any package builds requiring modules must use the vendor tree. Normal Go, source installer, Homebrew and AUR builds, distro smoke checks, Nix, cross-builds and the release binary contracts must work with `GOPROXY=off` and `GOTOOLCHAIN=local` in the sealed phase. Amend CI inventory so it skips vendored testdata as third-party code, preserves first-party discovery guards and checks for offline builds. The dependency is compiled into Beam, with no Python, separate runtime package or additional executable.

TOML is the agreed format. Its explicit string and numeric syntax keeps identifiers such as `"01"`, `"no"`, `"on"` and `"1.10"` as strings when quoted. YAML's implicit type resolution and indentation sensitivity were the reason for the decision in #326.

## 7. Reader and fixture inventory

Use `core/internal/shared/config` as the single owner of the format. No shell, Swift, or QML reader should grow its own TOML parser. The source inventory on main at `3b77fad1` includes the following consumers. Re-run the path/key search on the implementation branch before deleting the last old literal path from production code, and distinguish references to the retained legacy reader, learned file and environment from unintended primary-file readers.

| Consumer | Changes |
|---|---|
| `macos/Sources/Beam/Store.swift`, `Shell.swift`, `RemoteView.swift`, panel | Already obtain setup/state and favorites through Beam JSON; keep command and JSON schemas. Update comments, settings path in displayed diagnostics, and refresh behavior test after saving an app array. No Swift parser |
| `.config/omarchy/plugins/eyad.beam/Service.qml`, `RemoteWindow.qml` | Already query Beam's setup/status, TV/speaker lists and `beam apps --json`; update comments/help, preserve JSON and refresh after changed settings. Test plugin and remote with TOML-only scratch home |
| `core/internal/cli/cli.go`, `settings.go`, `setup.go`, `logs.go`, `library.go`, `favourites.go`, `videos.go`, `web.go`, `mcp.go`, `mpris.go`, `wireless.go`, `firewall.go`, `sleep.go`, `scenes.go`, `status.go`, `doctor.go`, speaker/media routes | Wire config readiness/export/completion to the snapshot. Typed app and directory accessors, new export/help, active-file diagnostics and setup's manual installation text, settings edits. Preserve explicit host/TV/speaker/scene selection and JSON, key paths, help and version early exits |
| `core/internal/doctor/house.go`, `tools.go`, `casting.go` and CLI doctor | Report TOML path, schema/type/line issues, legacy status, managed link and redacted diagnostics. Update old `cast=`/port hints to TOML names. Do not perform migration when checking the file |
| `core/internal/shared/library/{library,jellyfin}.go` | Consume typed records or the checked adapter. Preserve list ordering, stored user/server identity, password/token redaction and setup rollback, remove only the selected record. No token migration |
| `core/internal/shared/beamlog/{beamlog,bundle}.go` | Replace `configDebugRe` and independent direct file read with config's read-only debug accessor. Redact typed TV/speaker/host values and saved proxies/URLs in support bundles, never add the backup, raw TOML or export to logs/bundle. Maintain log/env precedence |
| `core/internal/drivers/samsung/pair.go`, Android TV, LG, CEC, Chromecast, DLNA and speaker drivers; `core/internal/device` | Samsung's direct `ReadSettings(ConfigFile())` and diagnostic path use the active snapshot. Other drivers keep typed host, kind, MAC and compatibility fields/environment; Android ADB, Cast ID, SDB, CEC address and speaker ports remain supported. Update comments/user messages. Device structs remain the boundary |
| `core/internal/caster/{command,convert,guard,player}.go`, `core/internal/dlna` | Preserve selected port, hwenc, proxy DNS, debug, directed host handling and background service restart. Use standalone-compatible settings resolution for `cast`/`dlna` |
| `core/internal/screen`, `core/internal/sleeptimer`, `core/internal/web`, `core/internal/mpris`, MCP | Already receive parsed settings or invoke Beam through CLI; retain child environment and commands, update screen/MPRIS help and any explicit old paths, test delayed/spawned operations read the correct selected file and retain discovery/authorization guards |
| `core/internal/installer`, `install.sh`, packaging/AUR/Nix/Homebrew | Installer currently keeps settings on uninstall; retain both config files, learned and keys, do not perform migration as part of installation. Ship `examples/config.toml` via `packaging/aur/install-files.sh` and `flake.nix`, update smoke tests and package inventory. Vendor/module build adjustments above |
| `core/internal/e2e/guard.go`, `core/internal/e2e/real/{runner,dry_run,...}.go` | Real-runner scratch profile creator and active-file selection/copy, including `CopyRealConfig`/`ReadProfileFiles`, must handle either format without migrating the user's file. Validate and project only the explicitly selected TV/speaker plus authorized keys into a private scratch TOML; do not include backup, unrelated devices or secrets. Retain the exact real-device authorization checks. Test with sealed fakes only |
| `core/internal/contract/{home,seal,desktop}.go` and android emulator fixture | Introduce `Home.ConfigTOML` (or typed builder) that writes private TOML and uses isolated HOME. Explicit `LegacyConfig` for old input. Update `seal.go` to scan and validate addresses/overrides through the TOML parser with the same no-LAN policy, including quoted/multiline/dotted keys, arrays/extra/env values, URLs and literal host restrictions. Keep validation for old configs and learned. Update desktop fake's own parser and SDK setup/reuse scratch persistence |
| `scripts/android-tv-emulator` and `scripts/distro-check` | `config` subcommand emits a TOML snippet with `[tv.emulator]`, loopback and typed port fields; update example/help and external workflow expectations. Distro check writes TOML in a sandbox, no real settings |
| `.local/share/bash-completion/completions/beam` (including aliases), `.local/share/zsh/site-functions/_beam`, `.config/fish/completions/beam.fish` | TV/speaker lists already use `beam --complete`; add `beam --complete libraries` using the validated snapshot (no server request, migration, writes or logs), replace the legacy regex readers of library lines in all three shells. Keep scene path enumeration under the config directory and update completion help. Preserve selections and no output on invalid/unreadable config |
| `examples/config`, `site/index.html`, README, skill and docs | Replace legacy example with typed TOML and document env aliases as env. Keep old examples only in migration docs and explicit fixtures. Update the homepage favorites snippet and configuration example, package smoke tests, link paths and copyable text |

### Test conversion strategy

A repository scan finds 117 contract Go files containing explicit legacy config paths or named TV assignments, and 144 files when including `Home.Config` and the related setup/dispatch words. These counts include readers, helpers, assertions and tests; the implementation should audit the exact changed list rather than treating every match as a writer. Convert all ordinary contract fixtures to TOML as the new primary input. Do not leave the general `Home.Config` API silently writing legacy forever, which would cause all unrelated tests to exercise migration on every command. Provide explicit TOML helpers for native scenarios and a separately named legacy helper. Direct readers and expected byte comparisons must follow the active format.

- Convert the normal tests in `androidtv`, `androidemulator`, `apps`, `appbuttons`, `beam`, `caster`, `castlauncher`, `cec`, `cecvivid`, `chromecast`, `discover`, `dlna`, `e2e`, `emulator`, `emulatorscript`, `infokey`, `lastact`, `lg`, `library`, `logs`, `mcp`, `mpris`, `refusals`, `samsung`, `scenes`, `screen`, `screensetup`, `screentv`, `setup`, `speakers`, `status`, `web`, `websend`, `completions` and desktop helpers to TOML. Convert fixture assertions that inspect `config` after setup, pairing, use, library edits or sleep, preserving expected device data and outputs. Leave examples of standalone **environment** overrides as environment.
- Retain legacy source cases in `contract/config/plain_test.go`, `asbash_test.go`, `golden_test.go`, `samebytes_test.go`, directory/privacy tests where they assert old-reader or migration behavior, and `contract/settings/oldlayout_test.go` plus old-layout cases in `remaining_test.go`. Keep original golden legacy bytes as migration inputs and assert equivalent native typed results plus original backup retention; add TOML counterparts for the current write/privacy behavior. Split migration-specific cases from `settings/use_test.go`, `link_test.go`, `settings_test.go`, `full_disk_linux_test.go`, and log/setup/library tests that intentionally verify old quoting, read-only legacy links or bad legacy lines. The other cases in these files should use TOML and verify native byte-range edits. Keep existing legacy atomic-write tests to cover the still-used learned/deferred editor. Keep at least one legacy test for every normal setting kind and each compatibility alias, and run the same selection and dispatch journey from old and new inputs with equivalent settings.
- Every test that creates or reads settings must use its own temporary HOME, explicit XDG_CONFIG_HOME/STATE_HOME/CACHE_HOME, and `BEAM_NO_DISCOVERY=1` (except explicitly sealed simulation sub-processes that opt into discovery). The default guard from #609 must protect every test package, including newly created config tests. Check a sentinel ambient HOME/XDG fixture cannot influence the parser, export, diagnostics, migration or completion. The contract harness must refuse outside addresses equally for both formats and for the unchanged learned file. Use loopback or documentation placeholders and simulators only, never a real TV/speaker or the LAN.

## 8. Documentation and implementation acceptance

Update `README.md`, `docs/configuration.md` (replace the full setting table and precedence description), `docs/using-beam.md`, `docs/troubleshooting.md`, `docs/go-redesign.md` where a current behavior claim changes, `CONTRIBUTING.md`, `skills/beam/SKILL.md`, site configuration/favorites examples and CLI help. Update `core/cmd/beam-e2e-real/README.md` and `docs/testing-on-a-real-tv.md` for the scratch config format and authorization boundaries, while actual hardware testing stays with the maintainer. Update installed examples, packaging checks, shell completion examples and release notes' **changes needing action**: automatic migration, old-file backup and authoritative-file rules, environment compatibility, and explicit managed-config export steps. Include scope/format of the old reader and the upgrade/rollback implications. Document the one approved Go dependency and offline vendor provenance. No generated artifacts or implementation changes are in this design-only PR.

Before implementation, make a case-by-case migration fixture from every relevant settings example in the docs and packaged example (including legacy Sonos, Android cast/ADB and CEC, library values, flags and proxies). Compare canonical settings, ordered names and command outcomes for legacy and TOML; import the docs examples into scratch testdata with placeholder/simulator addresses. Red tests for duplicate assignments, comment positions, unicode, empty/default fields, CRLF, `export`, quotes/literal backslashes, unclosed quotes, shell commands/interpolation/substitution/escapes, unknown keys, and invalid typed fields. Ensure every refused shell case reports the named line/key and creates no TOML; no shell execution. Test both files present (including invalid backup), invalid active TOML, symlinks and read-only mounts/dirs, failed write/full disk, Ctrl-C before and after publication, simultaneous first runs and editor changes. Test legacy and native CLI override precedence, library token/host isolation, and all Beam-owned edits preserving comments and unaffected bytes. For managed settings, prove normal reads/commands still work, learned fallback and explicit export work, and that no temp or cleanup scan touches the read-only target directory. Test the real-runner's **fake** selected-profile copy and simulator network guard, macOS/Omarchy app list roundtrips, three shells' completion (no writes) and offline packaged binaries. Use Go tests, with red first for each change. Run sealed through `~/.claude/beam-tools/ns.sh`, at low priority on at most four CPUs, with whole-tree formatting, Linux/Darwin vet, touched Go and contract race suites, hosted native macOS/Nix/AUR/installer/emulator and release-artifact tests as applicable. No real hardware or release action in this work. Review all diffs with OCR delegation until clear, then hand the exact PR head to the lead.

## 9. Recommendations for approval

1. Adopt the typed schema above, using `default`, `apps`, `video_dirs`, named `tv`, `speaker`, `library` tables, `cast`, `screen`, `log`, `web`, `discovery` and the exact-name `environment` compatibility table. Use string IDs and explicit boolean/number types. Keep array order and existing selection semantics.
2. Preserve process override semantics and the existing learned/keys format. Use a validated common settings snapshot and typed array access instead of losing data through legacy delimiters. Correct the rare cross-file Sonos/modern-speaker alias conflict to give the user file priority. Make the process discovery-disable flag sticky and keep test authorization variables process-owned.
3. Automatically migrate only regular, writable unmanaged legacy files, with strict old-parser validation, no-clobber publication and the original untouched backup. TOML always wins when present. Preserve existing first-TV ordering and no-device behavior on parse errors.
4. Keep the legacy reader for at least v0.11.x and for managed legacy configs until removal is explicitly approved. For any legacy symlink/read-only file, continue using it and offer `beam settings export-toml`, with a once-only notice and no writes/scans in its target directory. Retain existing read-only learned fallback and explicit edit refusals.
5. Use one pinned `pelletier/go-toml/v2` dependency for decoding and bounded source-span edits. Vendor it for offline builds. Preserve comments and unrelated bytes, validate every candidate before atomic replacement, and fail safely for any unusual edit syntax that cannot be proven safe.
6. Convert normal native fixtures and readers to TOML in the same implementation PR. Keep explicit legacy migration tests, original backup witnesses and old-format learned fixtures. Use CLI JSON/completion queries for desktop and shells, and preserve the sealed real-runner authorization boundary.
7. Publish the complete configuration and release migration documentation, update installed examples and all packaging/build integration, and require sealed local and hosted Go checks before readiness. Implementation starts only after maintainer approval.

Open questions for the maintainer:

- Approve the schema names and explicit-empty-array behavior? Should `apps = []` mean no favorites as proposed, or continue to select the default favorites?
- Approve the exact-name `[environment]` pass-through for legacy plain extension keys (including historically saved direct host overrides), or require explicit relocation of those to process environment before migrating?
- Approve giving user TOML priority over a learned modern-speaker alias when a legacy configured Sonos alias names the same speaker? This makes the documented merge rule consistent but can change the result for a rare old dual-alias configuration.
- Approve the discovery safety precedence exception and reserved process-only test/authorization names in saved settings? Migration will report and defer an old file containing one of the newly reserved names until the value is relocated.
- Approve the externally managed legacy symlink policy even when the target is writable, and continued legacy readability until a later explicitly scheduled removal?
- Approve the one TOML module and vendoring for reproducible sealed builds, including the isolated pinned AST interface? Confirm the safe-refusal policy if a rare TOML representation cannot be edited without losing comments.
- Approve `beam settings export-toml` as a read-only command, with one notice for managed configs and no secret/learned/environment values synthesized into its output?
