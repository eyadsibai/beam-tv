// The right-click menu: "Send to TV" and "Add to the TV's queue" on links and videos. The
// toolbar button is the popup (popup.html).
import { api, getPairing, getSettings, isWebLink, linkFor, sendLink } from "./common.js";

const MENUS = [
  { id: "send-now", title: "Send to TV", mode: "now" },
  { id: "send-queue", title: "Add to the TV's queue", mode: "queue" },
];

// Firefox's browser.* takes no callbacks: wait on the promise (Chromium's MV3 returns one too)
async function makeMenus() {
  await api.contextMenus.removeAll();
  for (const m of MENUS) {
    api.contextMenus.create({ id: m.id, title: m.title, contexts: ["link", "video"] });
  }
}

api.runtime.onInstalled.addListener(async (details) => {
  await makeMenus();
  if (details.reason === "install" && !(await getPairing())) {
    api.runtime.openOptionsPage();
  }
});
api.runtime.onStartup.addListener(makeMenus);

async function badge(text, color, title) {
  await api.action.setBadgeBackgroundColor({ color });
  await api.action.setBadgeText({ text });
  await api.action.setTitle({ title });
  setTimeout(() => {
    api.action.setBadgeText({ text: "" });
    api.action.setTitle({ title: "Send to TV" });
  }, 6000);
}

api.contextMenus.onClicked.addListener(async (info) => {
  const menu = MENUS.find((m) => m.id === info.menuItemId);
  if (!menu) return;
  const url = linkFor(info);
  let last;
  try {
    if (!isWebLink(url)) throw new Error("Only http and https links can be sent to the TV.");
    const { tv } = await getSettings();
    await sendLink(await getPairing(), url, { mode: menu.mode, tv });
    last = { ok: true, text: menu.mode === "queue" ? "Added to the queue." : "On its way to the TV." };
    await badge("OK", "#0e7490", last.text);
  } catch (e) {
    last = { ok: false, text: e.message, kind: e.kind || "" };
    await badge("!", "#b91c1c", e.message);
  }
  // The popup shows what happened to the last right-click
  await api.storage.local.set({ last: { ...last, at: Date.now() } });
});
