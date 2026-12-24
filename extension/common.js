// What the popup, the options page and the background share: the pairing with rimokon web,
// and the two requests the extension makes (GET /tvs, POST /cast). Nothing here loads code
// from anywhere, and nothing is sent anywhere but the rimokon web address you paired.

export const api = globalThis.browser ?? globalThis.chrome;

export const YOUTUBE = /^https?:\/\/([\w-]+\.)*(youtube\.com|youtu\.be)\//i;

// How long to wait for rimokon web: cast can take a while to look a link up before it answers
const TIMEOUT_MS = 75000;

export class BeamError extends Error {
  // kind: "unpaired", "down", "pairing", "old", "beam" (beam or cast said no), "timeout"
  constructor(message, kind) {
    super(message);
    this.kind = kind;
  }
}

export function isWebLink(url) {
  try {
    const u = new URL(url);
    return (u.protocol === "http:" || u.protocol === "https:") && !!u.hostname;
  } catch {
    return false;
  }
}

// What you paste: the link rimokon web prints (http://192.0.2.20:8770/?t=KEY), or its address
// and the key apart. Returns { base, token }; throws an Error that says what's wrong.
export function parsePairing(link, key = "") {
  let u;
  try {
    u = new URL(String(link).trim());
  } catch {
    throw new Error("That isn't the link rimokon web prints: it starts with http://");
  }
  if (u.protocol !== "http:" && u.protocol !== "https:") {
    throw new Error("That isn't the link rimokon web prints: it starts with http://");
  }
  const token = String(key).trim() || u.searchParams.get("t") || "";
  if (token.length < 20 || !/^[A-Za-z0-9_-]+$/.test(token)) {
    throw new Error("The key is missing: paste the whole link rimokon web printed, ?t=... and all.");
  }
  return { base: u.origin, token };
}

// The link to send for a right-click: a link's address; a video's own file when it has one
// (an .mp4 on a plain page), else the page it's on (YouTube's video is a blob: yt-dlp wants the page).
export function linkFor(info) {
  if (info.linkUrl && isWebLink(info.linkUrl)) return info.linkUrl;
  if (info.srcUrl && isWebLink(info.srcUrl)) return info.srcUrl;
  return info.frameUrl && isWebLink(info.frameUrl) ? info.frameUrl : info.pageUrl;
}

export async function getPairing() {
  const { base, token } = await api.storage.local.get(["base", "token"]);
  return base && token ? { base, token } : null;
}

export async function getSettings() {
  const s = await api.storage.local.get(["tv", "mode", "oneClick"]);
  return { tv: s.tv || "", mode: s.mode === "queue" ? "queue" : "now", oneClick: s.oneClick === true };
}

// One request to rimokon web, with the key in a header (never a cookie, never the address).
async function request(pairing, header, path, body) {
  if (!pairing) {
    throw new BeamError("Not paired with rimokon web yet: open this extension's options and paste the link rimokon web prints.", "unpaired");
  }
  const headers = { [header]: pairing.token };
  if (body) headers["Content-Type"] = "application/json";
  let r;
  try {
    r = await fetch(pairing.base + path, {
      method: body ? "POST" : "GET",
      headers,
      body: body ? JSON.stringify(body) : undefined,
      credentials: "omit",
      cache: "no-store",
      redirect: "error",
      signal: AbortSignal.timeout(TIMEOUT_MS),
    });
  } catch (e) {
    if (e && e.name === "TimeoutError") {
      throw new BeamError(`rimokon web at ${pairing.base} didn't answer in time.`, "timeout");
    }
    throw new BeamError(`rimokon web isn't running at ${pairing.base}: start it with \`rimokon web\` (\`beam web\` on older versions) on that computer.`, "down");
  }
  const j = await r.json().catch(() => null);
  if (r.status === 403) {
    throw new BeamError("Pairing rejected: the key is out of date. Run `rimokon web` (or `beam web` on older versions) and pair again with the link it prints.", "pairing");
  }
  if (r.status === 404) {
    throw new BeamError("This rimokon web can't take pages yet: update Rimokon, then start rimokon web again.", "old");
  }
  if (!j || typeof j !== "object") {
    throw new BeamError(`Something answered at ${pairing.base}, but it isn't rimokon web (HTTP ${r.status}).`, "down");
  }
  if (!r.ok || !j.ok) {
    throw new BeamError(j.error || `rimokon web said no (HTTP ${r.status}).`, "beam");
  }
  return j.data;
}

// The v0.12 server permits only X-Beam-Token in CORS. Negotiate using a read
// before casting so a lost or rejected POST can never send the same link twice.
async function negotiate(pairing) {
  try {
    const header = "X-Rimokon-Token";
    return { header, tvs: await request(pairing, header, "/tvs") };
  } catch (e) {
    if (!(e instanceof BeamError) || !["down", "pairing"].includes(e.kind)) throw e;
    const header = "X-Beam-Token";
    return { header, tvs: await request(pairing, header, "/tvs") };
  }
}

export async function listTVs(pairing) {
  return (await negotiate(pairing)).tvs;
}

// Send a link: mode "now" or "queue", tv a configured name ("" for the current TV), start in
// seconds for a YouTube link (or null).
export async function sendLink(pairing, url, { mode = "now", tv = "", start = null } = {}) {
  const body = { url, mode };
  if (tv) body.tv = tv;
  if (Number.isInteger(start) && start > 0 && YOUTUBE.test(url)) body.start = start;
  const { header } = await negotiate(pairing);
  return request(pairing, header, "/cast", body);
}

// The bookmarklet for a paired address: it opens rimokon web's /send page with the page (and
// the video's position) after the #, which never reaches a server. It carries no key: /send
// signs in with the cookie this browser got from rimokon web's link.
export function bookmarklet(base) {
  const send = JSON.stringify(new URL("/send", base).href);
  return "javascript:(()=>{const v=document.querySelector('video');" +
    "const s=v?Math.floor(v.currentTime):0;" +
    `window.open(${send}+'#u='+encodeURIComponent(location.href)+'&s='+s,'beam_send','popup,width=460,height=380')})()`;
}

export function clock(s) {
  const h = Math.floor(s / 3600), m = Math.floor(s / 60) % 60, sec = String(s % 60).padStart(2, "0");
  return h ? `${h}:${String(m).padStart(2, "0")}:${sec}` : `${m}:${sec}`;
}
