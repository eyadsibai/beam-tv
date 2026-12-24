// Pairing: the link rimokon web prints (or its parts), checked against rimokon web before it's kept.
import { api, bookmarklet, getPairing, getSettings, listTVs, parsePairing } from "./common.js";

const $ = (id) => document.getElementById(id);

function say(text, kind = "") {
  $("pairMsg").textContent = text;
  $("pairMsg").className = "msg" + (kind ? " " + kind : "");
}

function showPaired(pairing) {
  $("forget").hidden = !pairing;
  $("bookmarkletBox").hidden = !pairing;
  if (!pairing) return;
  $("link").value = pairing.base;
  $("key").value = "";
  const code = bookmarklet(pairing.base);
  $("bookmarklet").href = code;
  $("bookmarkletText").value = code;
}

// Clicking it here would do nothing (and the extension's own pages don't run it): it's for dragging
$("bookmarklet").addEventListener("click", (e) => e.preventDefault());

$("pair").addEventListener("click", async () => {
  let pairing;
  try {
    pairing = parsePairing($("link").value, $("key").value);
  } catch (e) {
    say(e.message, "bad");
    return;
  }
  $("pair").disabled = true;
  say("Checking with rimokon web…");
  try {
    const data = await listTVs(pairing);
    await api.storage.local.set({ base: pairing.base, token: pairing.token, last: null });
    const tvs = (data.tvs || []).map((t) => t.name);
    say(`Paired with rimokon web at ${pairing.base}.` +
        (tvs.length ? ` TVs: ${tvs.join(", ")}.` : " It has no TVs set up yet: run rimokon setup there."), "good");
    showPaired(pairing);
  } catch (e) {
    say(e.message, "bad");
  } finally {
    $("pair").disabled = false;
  }
});

$("forget").addEventListener("click", async () => {
  await api.storage.local.remove(["base", "token", "tv", "last"]);
  $("link").value = "";
  showPaired(null);
  say("Forgotten: this browser no longer has the key.");
});

$("oneClick").addEventListener("change", () => api.storage.local.set({ oneClick: $("oneClick").checked }));

(async () => {
  const pairing = await getPairing();
  showPaired(pairing);
  if (pairing) say(`Paired with rimokon web at ${pairing.base}.`, "good");
  $("oneClick").checked = (await getSettings()).oneClick;
})();
