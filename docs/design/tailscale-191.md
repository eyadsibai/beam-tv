# Rimokon away from home over Tailscale (#191)

**Approved for directed control, setup and an optional wake relay.** A route without positive remote evidence keeps local behavior.

Reach an explicitly configured device over a trusted route from another location. Rimokon remains a client of the TV/speaker protocols. The owner configures Tailscale separately, approves routes and limits access to their own devices and the required services. Rimokon does not create a tunnel, advertise routes, change firewall rules or add a public listener.

## Two useful arrangements

- **Subnet router at home.** An always-on home machine advertises the home subnet. The remote laptop can address a configured TV or speaker directly through that route, even when the receiver cannot install Tailscale. Route approval and access policy are separate. Tailscale subnet routes use source address translation by default. A TV's ability to reply to a routed control connection does not establish that the TV can initiate a new media connection to the remote laptop. [Tailscale subnet routers](https://tailscale.com/docs/features/subnet-routers)
- **Tailscale on the receiver.** A supported receiver with its own tailnet address or MagicDNS name can accept directed connections if its control service is available and the policy permits them. Pairing and standby behavior remain driver-specific. Use the system resolver and the explicitly configured host, including a hostname. [Tailscale MagicDNS](https://tailscale.com/docs/features/magicdns)

## Capability boundary for the first delivery

| Feature | Remote behavior |
| --- | --- |
| Power off, keys, volume, apps, status and speaker control | Directed TCP, HTTP or WebSocket actions where the actual driver and route allow them. Use saved pairing, report refusal or missing service. |
| Power on | A supported directed power-on can work. A LAN-only magic-packet wake is unavailable without a home-side relay. |
| YouTube, native app or URL handed directly to a TV | Supported where the receiver fetches the media itself and Rimokon has a verified directed control path. |
| Cast control of an already configured receiver | A reachable control session may work. Do not assume the separate media endpoint is reachable. |
| Local files, conversion, relayed links, DLNA serving, wireless display | Refuse up front on a remote route in the first delivery. These require the receiver to reach the media/display server. In a later phase an explicitly verified return path, including on a tailnet-native receiver, could qualify. |
| Discovery, MAC lookup, address relocation | Do not scan or use multicast/broadcast discovery on a routed or remote interface. An unreachable configured host stays in place and gets a diagnostic. |
| Pairing | Only an explicit directed setup/pair action. Explain that someone at the TV may need to accept a prompt or enter a code. Never forward saved credentials to another candidate. |
| HDMI-CEC | Works on the physically attached Rimokon machine. Remote control of that machine is a separate, owner-configured path. |

The web remote cannot browse local files. To play a file stored at home,
start it on the home machine or run a preconfigured scene for that file.
The remote can control the existing queue or submit a web link.

Before using the web remote, verify encryption from the browser to the Rimokon host.
For example, use an authenticated private tunnel terminating on that same
host and forward to a loopback listener. A tailnet route through a separate
subnet router can leave the last LAN hop in plaintext. Do not send the
reusable sign-in token over that path. Keep the link private and restrict
access to the intended devices. Leave web access disabled if the full path
cannot be protected.

## Routing, setup and wake

- Add a route-context helper used at the directed dial and media-serving entry points. Classify direct local, routed/remote and unknown routes using OS route/interface metadata. A Tailscale interface or tailnet DNS/address hint can inform the display, but a generic macOS `utun` device is insufficient to prove Tailscale. Show `via: tailscale` in status only on supported evidence, with a separate routed/unknown result. Conservative media/discovery rules apply to all remote routes. An explicit per-device remote scope could cover platforms whose route metadata cannot prove it.
- `rimokon setup <host>` on a tailnet-only device is a directed probe of that exact address, with kind selection if needed. Save the confirmed kind and host, leave the owner-selected name and keys under existing rules, and never sweep the tailnet or neighboring subnet. Require owner-directed pairing if the driver needs it. No implicit fallback to another TV, no MAC learning for a remote route and no automatic relocation (#187). Ordinary setup/discover uses only eligible local interfaces (#186). `RIMOKON_NO_DISCOVERY` remains sticky. A route change revalidates eligibility before the next command.
- Check whether the selected operation needs a callback media server before starting a cast/converter/display session. On a remote or uncertain route, explain that this receiver's fetch path is unverified and suggest a direct native app action or running Rimokon at home. Do not send an unreachable URL. Use bounded directed timeouts appropriate to measured relay latency, leaving local behavior unchanged.
- For wake, the initial remote command reports a LAN-only wake refusal clearly. A later explicit per-TV relay can invoke a fixed Rimokon wake operation on the owner's home machine through their configured SSH host alias and validated exact target. Reuse host-key checking, avoid arbitrary shell commands, and do not expose pairing keys or raw device identifiers in logs. A private daemon wake interface is a separate opt-in design under #185. No relay is enabled automatically.

## Acceptance

Sealed Go tests with fake route tables and simulators cover direct, Tailscale, generic VPN, ambiguous/missing route, mid-command route change, hostname/subnet-router setup, explicit host failure, discovery disabled and no address sweep or multicast on remote routes, media refusal before any server starts, and directed control success/refusal. Test exact home relay arguments with a fake SSH executable, authentication refusal and no wake packet when no relay is configured. Document a separate lead-only acceptance for a real subnet router and a tailnet-native receiver, including reverse media reachability and pairing prompts. No live tailnet or real TV in CI.

## Decisions for the maintainer

1. **First scope.** I recommend directed control/setup and clear refusal of unverified callback media/display paths first. Approve deferring remote file/screen support until an explicitly verified return-path design?
2. **Route model.** I recommend conservative generic routed/unknown classification, using the Tailscale label only when the route can prove it. Approve an explicit remote-scope setting for uncertain platforms?
3. **Wake.** I recommend an explicit per-TV SSH wake relay as a second step, never deployed automatically. Approve this and defer a daemon relay?
4. **Access.** I recommend a narrow owner-configured tailnet ACL, no automatic network changes, and direct setup for only the user-specified host. Approve keeping remote discovery and identity relocation disabled by default?
