# Send to TV: the browser extension and the bookmarklet

Send the page you're on to the TV in one click: a YouTube video, any of the [sites yt-dlp plays](https://github.com/yt-dlp/yt-dlp/blob/master/supportedsites.md), or a plain video file or stream. Rimokon plays it on your TV, or adds it to the queue.

It talks to [`beam web`](../docs/using-beam.md#from-your-phone), which runs on the computer that runs Rimokon, so start that first. The browser can be on that computer or any other on the same Wi-Fi.

For planned changes to the destination shown for Play and Queue, see the [v0.12 remote design](../docs/design/remote-controls.md#keep-the-clients-native).

## Install (Firefox, Chrome, Edge, Brave)

It isn't in the add-on stores yet, so load it from this folder:

- **Chrome, Edge, Brave, Vivaldi:** open `chrome://extensions`, turn on **Developer mode**, click **Load unpacked** and pick this `extension` folder.
- **Firefox (121 or newer):** open `about:debugging#/runtime/this-firefox`, click **Load Temporary Add-on…** and pick `extension/manifest.json`. Firefox forgets a temporary add-on when it closes; until it's on addons.mozilla.org, load it again after a restart.

## Pair it

1. Run `rimokon web` (or `beam web` on older versions) on the computer that runs Rimokon. It prints a link such as `http://192.0.2.20:8770/?t=…`.
2. The extension's options page opens when it's installed (or right-click its button, **Options**). Paste the link and click **Pair**. It checks the link with `beam web` and lists your TVs.

You can also paste the address and the key apart: the key is the part after `?t=`, kept in `~/.local/state/rimokon/web-token` (or the existing `~/.local/state/beam/web-token`). `beam web --new-token` makes a new key and signs every browser out; pair again with the new link.

## Use it

- **The toolbar button** opens a small window with the page, a TV picker (when you have more than one TV), and **Play now** or **Add to queue**. On a YouTube video it also offers **From 1:23**: the TV starts where you are. It remembers your TV and choice; in the options, **Send as soon as I click it** makes it a single click.
- **Right-click a link or a video:** **Send to TV** or **Add to the TV's queue**. A video with its own file (an `.mp4` on a page) sends the file; one that isn't (YouTube) sends the page. The button shows **OK** or **!**; hover over it, or open it, to see what went wrong.

When it can't, it says what to do: *beam web isn't running at …: start it with `beam web`*, *Pairing rejected: the key is out of date*, or what Beam itself said (no TV answering, a link yt-dlp can't play).

## The bookmarklet

For a browser without the extension. Once you've paired, the options page shows a **Send to TV** bookmarklet: drag it to the bookmarks bar, or copy its text into a new bookmark's address. It looks like this, with your `beam web` address:

```js
javascript:(()=>{const v=document.querySelector('video');const s=v?Math.floor(v.currentTime):0;window.open("http://192.0.2.20:8770/send"+'#u='+encodeURIComponent(location.href)+'&s='+s,'beam_send','popup,width=460,height=380')})()
```

Clicking it opens a small window from `beam web` (`/send`) with the page, the TV picker and **Play now** or **Add to queue**. The bookmarklet carries no key: that window signs in with the cookie this browser got when you opened `beam web`'s link, so open that link once in the browser you use it in. The page's address goes after the `#`, which the browser never sends to a server, and the window drops it from its address bar at once.

## What it can reach, and why it's safe

- **Permissions:** `storage` (the address and key), `contextMenus` (the right-click items), `activeTab` (the address of the tab you clicked the button on, only then) and `scripting` (to read where a YouTube video is, in that same tab, only then). No host permissions, no access to your other tabs or history, no remote code, no analytics.
- **It talks only to the `beam web` address you paired.** The key goes in a header (`X-Rimokon-Token` or the bridge header `X-Beam-Token`), never in an address, and the page's link goes in the request's body, never in an address or on a command line: `beam web` hands it to `cast` on stdin.
- **No web page can use `beam web` through it.** `beam web` lets only browser extensions (`chrome-extension://`, `moz-extension://`) read its `/cast` and `/tvs` answers across origins, never with cookies, and refuses `/cast` and `/tvs` from any other site outright. Without the key, a request gets *pairing rejected*.
- `beam web` is plain HTTP, like its phone remote: use it on a Wi-Fi you trust.

## The API it uses

Both need the key (the `X-Rimokon-Token` or `X-Beam-Token` header, or the remote's cookie from a page `beam web` serves), and answer `{"ok": true|false, "error": "...", "data": ...}`.

- `GET /tvs`: the TVs set up, `{"tvs": [{"name", "kind", "current"}], "pinned": ""}` (`pinned` names the TV a `beam -t NAME web` is fixed to).
- `POST /cast` with a JSON body `{"url": "https://...", "mode": "now"|"queue", "tv": "NAME", "start": 90}`. Only `url` is needed: an `http` or `https` link. `mode` defaults to `now` (`cast play`); `queue` is `cast add`. `tv` is a name from `beam tvs` (the current TV if left out). `"all": true` instead of `tv` plays it on every TV at once (`cast play --all`: each TV of any make, a YouTube link in each TV's YouTube app where it has one); it plays now, so it can't go with `"mode": "queue"`, and a `beam web` pinned with `-t` refuses it. `all` must be `true` or `false`, and never comes with `tv`. `start`, in seconds, is for YouTube links: it sets the link's `t=`, where `cast` starts it. A link in the query string (`/cast?url=...`) is refused.

Before sending a link, the extension negotiates the header with a read-only `GET /tvs`. It uses the old header if the new one is rejected, including by the older server’s CORS policy. A failed or ambiguous cast request is never automatically sent again.

From a script (bash; the key and the link stay off curl's command line, which other programs can read):

```sh
state=${XDG_STATE_HOME:-$HOME/.local/state}
old=$state/beam
new=$state/rimokon
there() {
  if [[ -L $1 && $(readlink "$1") == "${1##*/}" ]]; then return 1; fi
  [[ -e $1 || -L $1 ]]
}
in_use() {
  there "$1" || return 1
  [[ -d $1 && ! -L $1 ]] || return 0
  local first
  first=$(find "$1" -mindepth 1 -maxdepth 1 -print -quit 2>/dev/null) || return 0
  [[ -n $first ]]
}
state=$new
if ! in_use "$new" && there "$old" && [[ ! $old -ef $new ]]; then
  state=$old
fi
curl -H @<(printf 'X-Beam-Token: %s\nContent-Type: application/json\n' "$(< "$state/web-token")") \
  --data @- http://192.0.2.20:8770/cast <<'EOF'
{"url": "https://www.youtube.com/watch?v=aqz-KE-bpKQ", "mode": "queue"}
EOF
```

## Developing it

Plain JavaScript modules, no build step and no dependencies. `core/internal/contract/frontend` checks the manifest (Manifest V3, the permissions above and no more) and, with Node installed, the pairing and the bookmarklet in `common.js`; `core/internal/contract/web` and `core/internal/contract/websend` cover the `beam web` side.
