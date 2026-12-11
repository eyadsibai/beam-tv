// The toolbar button: sends the tab you're on, to the TV you pick, now or to the queue.
import { api, clock, getPairing, getSettings, isWebLink, listTVs, sendLink, YOUTUBE } from "./common.js";

const $ = (id) => document.getElementById(id);

function say(text, kind = "") {
  $("msg").textContent = text;
  $("msg").className = "msg" + (kind ? " " + kind : "");
}

$("options").addEventListener("click", (e) => {
  e.preventDefault();
  api.runtime.openOptionsPage();
});
$("pair").addEventListener("click", () => api.runtime.openOptionsPage());

// Where the tab's video is, for a YouTube page. activeTab lets this read the tab you clicked
// the button on, and only that one, only now.
async function position(tab) {
  if (!YOUTUBE.test(tab.url)) return null;
  try {
    const [res] = await api.scripting.executeScript({
      target: { tabId: tab.id },
      func: () => {
        const v = document.querySelector("video");
        return v && Number.isFinite(v.currentTime) ? Math.floor(v.currentTime) : null;
      },
    });
    return res && Number.isInteger(res.result) ? res.result : null;
  } catch {
    return null;
  }
}

async function main() {
  const pairing = await getPairing();
  if (!pairing) {
    $("unpaired").hidden = false;
    return;
  }
  const [tab] = await api.tabs.query({ active: true, currentWindow: true });
  const url = (tab && tab.url) || "";
  if (!isWebLink(url)) {
    say("This page can't go to the TV: only http and https pages can.", "bad");
    return;
  }
  $("paired").hidden = false;
  $("link").textContent = tab.title ? `${tab.title}\n${url}` : url;

  const settings = await getSettings();
  const { last } = await api.storage.local.get("last");
  if (last && !last.ok && Date.now() - last.at < 120000) {
    say("Last right-click: " + last.text, "bad");
  }

  const at = await position(tab);
  if (at > 0) {
    $("startText").textContent = "From " + clock(at);
    $("startRow").hidden = false;
  }

  let data;
  try {
    data = await listTVs(pairing);
  } catch (e) {
    say(e.message, "bad");
    return;
  }
  const tvs = data.tvs || [];
  const names = new Set(tvs.map((t) => t.name));
  const current = tvs.find((t) => t.current);
  const box = $("tv");
  const first = document.createElement("option");
  first.value = "";
  first.textContent = current ? `The current TV (${current.name})` : "The current TV";
  box.append(first);
  for (const t of tvs) {
    const o = document.createElement("option");
    o.value = t.name;
    o.textContent = t.name;
    box.append(o);
  }
  box.value = names.has(settings.tv) ? settings.tv : "";
  $("tvRow").hidden = !!data.pinned || tvs.length < 2;
  $("now").disabled = $("queue").disabled = false;
  (settings.mode === "queue" ? $("queue") : $("now")).focus();

  async function send(mode) {
    $("now").disabled = $("queue").disabled = true;
    say("Sending…");
    const tv = $("tvRow").hidden ? "" : box.value;
    await api.storage.local.set({ tv, mode, last: null });
    try {
      await sendLink(pairing, url, { mode, tv, start: !$("startRow").hidden && $("start").checked ? at : null });
      say(mode === "queue" ? "Added to the queue." : "On its way to the TV.", "good");
      setTimeout(() => window.close(), 1200);
    } catch (e) {
      say(e.message, "bad");
      $("now").disabled = $("queue").disabled = false;
    }
  }
  $("now").addEventListener("click", () => send("now"));
  $("queue").addEventListener("click", () => send("queue"));
  if (settings.oneClick) send(settings.mode);
}

main().catch((e) => say(String(e && e.message ? e.message : e), "bad"));
