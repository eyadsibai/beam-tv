# DLNA media libraries (#680)

Status: proposed, awaiting maintainer approval. This design adds no product code.

[Issue #680](https://github.com/eyadsibai/beam-tv/issues/680) asks for videos on a NAS or other UPnP media server to be selectable in Beam Cast in the same way as Jellyfin and Plex. A media server supplies content. A TV is still a separate playback destination. This distinction follows the [Cast design](remote-controls.md#what-goes-where): browsing or selecting a source does not change the destination or wake a TV.

## Current implementation and scope

[`core/internal/shared/library`](../../core/internal/shared/library) supports Jellyfin and Plex. The `Server` adapter in `server.go` reads metadata, searches, resolves playback and produces the shared JSON row. `Library.Open`, `SaveHeld` and `ForgetHeld` currently expect a credential file. `library.ParseSrc` accepts the `library:NAME:ID` form but restricts the raw ID to short alphanumeric identifiers. The two GUIs request `beam library recent` for an empty query and `beam library search --stdin` when typing. [`caster/shared_library.go`](../../core/internal/caster/shared_library.go) adapts the library to the queue, and `ready.go:fromLibrary` checks the saved server identity, chooses direct playback when the target supports it, or uses the relay and converter. [`discover/ssdp.go`](../../core/internal/shared/discover/ssdp.go) searches for renderers and other TV/speaker services, not UPnP media servers.

Add a third library kind, `dlna`, with a read-only ContentDirectory adapter. Keep the existing Jellyfin/Plex CLI and row contracts. The first version handles selectable video items, container browsing, search, queue playback, existing resume behavior and sidecar subtitles where exposed. Audio-only content, publishing files, server-side playback reporting and media-server management are outside this issue. Compatibility depends on the service and resources the server actually exposes.

For the protocol, use the [ContentDirectory:1 service specification](https://upnp.org/specs/av/UPnP-av-ContentDirectory-v1-Service.pdf). `Browse` is mandatory and `Search` is optional. The service returns DIDL-Lite metadata and pagination information. Support that baseline, plus compatible higher service versions, without claiming all vendor extensions.

## Discover and configure

Proposed commands (the address below is a documentation example):

```sh
beam library discover dlna
beam library add dlna http://192.0.2.20:8200/description.xml --name nas
beam library browse --library nas
beam library search --library nas arrival
beam cast --library nas:<item-id>
```

`discover dlna` is an explicit, bounded SSDP search for MediaServer/ContentDirectory services using the existing interface selection and reply handling. It lists candidates, including a cleaned display name and a verified description address. It does not save anything, probe TV wake, or run as a background discovery job. A chosen candidate is passed to `add`, which verifies its current description before saving it. Discovery must honor `BEAM_NO_DISCOVERY`; sealed tests never require access beyond loopback. No changes to the ordinary TV discovery target list are needed.

`add dlna` takes an explicit description URL and uses the same naming and configuration editing rules as the other library kinds. The description must advertise a usable ContentDirectory service on the selected device. No username or token prompt, credential file, external account or sign-out request is needed. Use the existing serialized library mutation path. Replacing a signed-in library with DLNA under the same name forgets its token and cleans up any unshared password session only after a successful settings commit. On failure, retain the old record and token. `list` can show the library and kind even when its server is offline. Retain the meaning of `signed_in` for Jellyfin/Plex; for DLNA, a new optional `authentication_required: false` field lets clients distinguish an unauthenticated library from a missing credential. A server that requires authentication is reported as unsupported in this first version; never send any other library's credentials.

A proposed saved record (the ID is illustrative):

```toml
[library.nas]
kind = "dlna"
url = "http://192.0.2.20:8200/description.xml"
server = "uuid:media-server-id"
```

Use the device's UDN as `server`. Validate the advertised service against that device, and require the UDN to match whenever resolving a queued item to a current resource. A manually managed config can provide the description URL and UDN; for a URL-only record, browsing can establish the ID, but before queueing require the user to save the verified identity with `beam library add dlna` or in TOML. This avoids an automatic settings edit and fits managed read-only configs. On a replaced library identity, forget old per-library positions and refuse to resolve previously queued items against the new device. An address move must be explicitly approved via reconfiguration; automatic following is a separate design (#187). An advertised UDN is an identity continuity check; it is not cryptographic authentication.

## URL trust and local network boundaries

Media servers are a new untrusted source of URLs. Their descriptions, DIDL-Lite fields, redirects and subtitle resources cannot grant themselves permission to reach another service. In particular, `fromLibrary` currently visits the returned media URL with `theUsersOwn`, the special trust flag for a user-supplied origin. A DLNA `res` URL is server-supplied, so it must not get that trust unconditionally.

Proposed first-release policy:

- Accept HTTP(S) descriptions only, without userinfo, fragment or query. For discovery, bind the description fetch to the responding peer and match its UDN to the reply as in `shared/discover/describe.go` and `twoaddresses.go`. Use the existing bounded network helpers without proxy, redirects or ambient credentials.
- For a configured description host, resolve and pin a selected allowed device address for the operation, revalidate addresses on connection and reject a changed destination. Never permit public, multicast, link-local metadata, unspecified, or another host's address through a server answer. Retain loopback support in the sealed simulator path. HTTPS uses normal certificate verification, including the correct name. HTTP devices are unauthenticated and intended only for a trusted home network.
- Resolve relative control and resource URLs against the selected description. Reject URLBase, control, thumbnail, subtitle and media destinations outside the explicitly selected origin (scheme, address, port), including a redirect outside it. No cookies, referer, authentication headers or userinfo from arbitrary server data. Use strict same-origin checks and per-connection address verification even when the hostname resolves differently later. A supplied URL alone never expands the allowed ports or hosts.
- Some real servers advertise media on a different port from ContentDirectory. For initial support, reject it with an actionable message. An optional explicit `media_origin` pin would allow a user-approved additional origin on the same device, with its own address and port verification; this is an approval question below. Do not automatically authorize an entire subnet or all ports on the NAS.
- Parse the selected device and DIDL-Lite XML with bounded sizes, depth and time. Do not expand external entities, fetch the service schema/URLs out of curiosity, subscribe to events, or perform write actions. Escape the XML body and search operand independently. Treat titles as plain text. Errors sent to logs use fixed explanations, not server-provided fault strings, object IDs, paths, URLs or query strings.
- Resource approval happens before probing a stream, passing it to a renderer or fetching a subtitle/thumbnail. Do not bypass the existing link relay guard for an already-validated library URL. Use a DLNA-specific, exact approved endpoint carried through preparation, and enforce it during probing and all relay requests, including redirect, HLS and DASH references. General web media and existing authenticated library rules stay as they are.

For eligible direct playback, a renderer receives the approved plain HTTP URL on the device's pinned numeric LAN address. DNS-name-only, HTTPS, loopback, authorization-requiring, or unknown-format sources go through Beam's guarded media route. A request observed on this computer cannot guarantee how an independent TV resolves a name or follows subsequent redirects. Direct mode consequently trusts the user-selected server to serve its approved media URL to the TV. Never claim to enforce the TV's outbound requests. Provide a relay-only preference if the user wants Beam to control every request, using the existing explicit conversion option initially. The first version can limit direct playback to known safe, non-playlist HTTP resources with no query (or a separately approved query policy); other resources stay in the relay.

## Browsing, IDs and result contract

Use ContentDirectory `Browse` on object `0` for the initial container, with a nonzero bounded page size (proposal 50, max 200). `BrowseDirectChildren` walks a selected container; `BrowseMetadata` resolves a selected item when it is cast. Keep raw object IDs opaque; use a bounded reversible base64url encoding (prefix `u_`) for DLNA IDs within the existing `library:NAME:ID` namespace. Extend ID checking only for the DLNA kind, with explicit byte and encoded-length limits (proposal 512 raw bytes). IDs may contain path separators, colons and other XML content. Never concatenate a raw ID into a URL or interpret it as a file path. The encoded ID is for display and queue transport, not a privacy boundary.

New `beam library browse --library NAME [--container ID] [--offset N] [--limit N] [--json]` returns immediate child containers and playable videos. Define its own JSON response with `items`, `next_offset` (or null), and current container ID; it does not change the existing search/recent array output. A container row has a container ID and type, but never a playable `src`. Filter `object.item.videoItem` descendants with an admissible video resource; ignore unsupported content such as photos or music. Continue pages by the actual valid `NumberReturned`, not the requested count, and treat zero returned as end. Validate response counts, repeated IDs/pages and progress; tolerate unknown total counts without unbounded scanning. If the update ID changes mid-walk, retry once or report that the library changed and ask for a new browse. Keep cancellation effective when the UI switches sources or queries.

`GetSearchCapabilities` informs `Search`: use a title match when supported, with the query escaped as data. Some servers implement Browse but no Search. Fall back to a bounded depth-first Browse scan over containers, with a visited-ID set, page/object/request limits and one total deadline (initial proposal 20 seconds, 2,000 objects or 80 requests, depth 16). Search case-insensitive titles using the row's plain-text metadata. If the budget is exhausted, say that the server cannot complete that search and suggest browsing a folder or using a smaller query; never claim an empty complete result for a partial scan. Server-specified faults and invalid pages also get specific clean errors. No persistent index or background crawler in this issue.

DLNA has no guaranteed recently-added timestamp. In the Cast GUI's DLNA source, empty search opens the root browser (breadcrumbs, next page, non-playable folder rows); selecting a folder browses it and selecting a video uses the same Cast action as the other libraries. A search uses the existing asynchronous `library search --json --library NAME --stdin` path, with the same stale-result guards. Existing sources keep Recent. `beam library recent` for a DLNA-only selection should explain that `browse` is available; mixed-library recent results keep other servers' rows and report the DLNA limitation. Do not misuse a media date as its arrival timestamp.

Video rows keep all existing fields (`id`, `src`, `library`, `server`, title, optional show/year/episode, duration, position, subtitles, thumb, added) with optional numeric metadata absent or unknown as now. `server` identifies the kind (`dlna`) in rows, while the saved UDN is the library identity. Return `stream` as empty for DLNA so an upstream URL or opaque signed query never reaches row JSON or the UI. Thumbnails can be left blank initially; if included, fetch only validated small image resources and cache privately using the same origin checks. No direct browser-side fetch of server-supplied URLs. Resume positions reuse `library:NAME:ID` under the verified identity, and are never sent back to the server. Folder/season queue expansion is limited to immediate playable siblings in the selected item's verified parent, in native order, beginning with the chosen video; reject containers as play sources, and bound expansion using the same page limits. No invented season metadata.

## Resource selection and playback

DIDL-Lite can supply several `res` values for a video. Select only valid HTTP(S) resources with a supported video MIME and suitable protocol information, using deterministic preference: a verified original that the selected destination can play, then a compatible alternate, then one eligible for conversion. Evaluate using the existing target checks. Protocol information and duration are hints, not proof of codecs, DRM, seekability or content; don't synthesize codec/pixel-format data from a MIME string to force direct mode. Obtain any extra media facts with the existing bounded probe through the approved relay; never pass an upstream URL to ffprobe on argv. Unknown media facts mean use the guarded conversion path or a clear unsupported-media error. Use a bounded number of candidates and one preparation deadline, no full download at browse time. No yt-dlp extraction of a confirmed media resource.

Resolve `BrowseMetadata` again at playback, recheck UDN and origins, and adapt the chosen resource to `library.Playable` via `caster.Libraries.Playable`. For multiple target types in a broadcast the normal caster target policy decides direct/remux/convert independently. `TVCanReach` currently checks whether the address is usable by a TV, not whether that particular TV can actually connect. On an initial direct failure, reuse or add a bounded fallback to the guarded conversion path at the requested position once, if a compatible resource remains; report a failed conversion rather than looping. Don't wake a TV just to diagnose an unavailable source. Initial source validation and any probe must complete before a new cast wakes its selected destination; preserve the currently playing item on failed preparation according to the existing queue behavior.

Sidecars may appear as additional resources or vendor metadata. Only accept an explicitly associated text subtitle resource of a format already supported by `library.FetchSubtitles` / caster conversion (for example SRT or VTT). Validate URL and format, enforce a small subtitle-size budget and fetch through the same endpoint guard. Never guess filesystem paths from a movie title or request the next arbitrary URL. If a subtitle cannot be fetched, say that it is unavailable, and keep playback usable. No promised support for unspecified vendor subtitle formats.

## Test and documentation plan

Add a native ContentDirectory simulator in `core/internal/sim` with an SSDP/description endpoint, browse tree, optional search, mutable device/URLs, multiple resources, video served via HTTP Range and sidecar subtitle. Expose deterministic counters and scripted failures. Launch it through the existing contract harness with loopback, private settings and `BEAM_NO_DISCOVERY=1`; exercise SSDP parsing with injected packets or namespaces with no external interfaces, never a real LAN. Include one-loopback and Mac-compatible port variants. Reuse renderer simulators to observe the chosen URL, range/seek/stop, wake count and queue effect.

Test-first steps, with an old-code or planted-defect red result for each before implementation:

| Area | Contract witness |
| --- | --- |
| Setup and discovery | Manual URL, explicit candidate selection, invalid/mismatched UDN, ignored reply from unrelated peer, absent service, offline server; discovery-off prevents any implicit query. Config save/remove respects managed settings and does not request or store a token. Existing Jellyfin/Plex token tests pass unchanged. |
| Browse and search | Root, parent/child navigation and native order; pages smaller than requested, unknown total, duplicate/stalled pages and changed update ID; optional Search false/fault, bounded fallback, quoted query and cancellation. Search and browse only return valid playable video selections and non-playable containers. |
| Authority | Hostile URLBase, controlURL, redirect, rebinding, wrong peer, cross-port private and public URLs, userinfo, link-local metadata, excessive XML and malformed DIDL. A trap records zero requests to unapproved endpoints during browsing, probing, thumbnails, subtitles and relay. Sealed discovery flags remain in force. |
| Playback and queue | Exact opaque ID, metadata re-resolution, missing/reused UDN/ID, supported direct video and converted video, explicit conversion, unavailable source without wake, one bounded fallback, sidecars and resume, selected folder/target and broadcast. No URL/credential in log or row. |
| UI and help | Source picker distinguishes DLNA without sign-in; empty-query folder view, back and next page, search and stale-result cancellation. CLI help, completions and JSON parsing match the new commands. Existing Mac/Omarchy library behavior and authenticated library contracts remain green. |

Run affected Go unit and contract packages sealed with `BEAM_CONTRACT_STRICT=1`, `BEAM_NO_DISCOVERY=1`, scratch HOME, XDG and the namespace wrapper, at nice 19 on at most three CPUs. Run Linux and Darwin vet, native Mac checks in hosted CI, and OCR on every implementation delta. Update the README, configuration and usage docs, skill, website and relevant design guide once the feature is implemented. No real-device compatibility claims until the lead runs the separately approved by-hand checklist.

## Decisions for approval

1. Support only read-only, unauthenticated ContentDirectory for videos first, with explicit `library discover dlna` and `library add dlna DESCRIPTION_URL`. No background discovery, write actions or credential inheritance.
2. Pin the verified UDN and configured endpoint. URL-only managed configs can browse, but require explicit identity configuration before queueing. Should URL-only configs instead be allowed to bind the UDN into the queued item without editing TOML, accepting the additional playback-time identity interface change?
3. Require same-origin control/media by default and refuse unapproved redirects. Approve an additional user-set `media_origin` on the same device if needed for servers with separate content ports, or defer that until simulator/compatibility evidence? Approve the direct-play trust boundary above, with conversion as the explicit relay-only option, or require a distinct relay-only switch in this first release?
4. New paged `library browse` and bounded fallback search, with accurate errors for incomplete searches and no fake recent date. Approve the initial limits and the proposed DLNA UI's empty-query browse behavior.
5. Reuse existing queue, caster target/relay, and resume machinery with the opaque encoded ID. Adopt immediate-sibling folder expansion and explicitly associated text sidecars only. This lets the first release work without changing the history policy being designed in #681.

Implementation waits for the maintainer's approval of these decisions.
