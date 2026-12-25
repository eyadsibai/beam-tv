# Omarchy command palette (#265)

**Approved first delivery.** See [the keyboard picker](../omarchy-and-mac.md#find-a-room-app-or-scene) for setup and supported actions.

One keyboard shortcut opens a focused search of Rimokon's configured rooms, apps and scenes. The selected action always shows its destination before Enter.

```text
Search: bed
  Open YouTube       Bedroom
  Open Remote        Bedroom
  Movie scene        Bedroom, Living room · confirm
```

## First delivery

- Try Omarchy's launcher integration first. The independent Linux app landed in #168. Its existing TV menu is a static menu extension. A small compatibility spike should establish whether the launcher can accept dynamic rows with a visible target, stable action IDs, a return selection, confirmation and keyboard focus. If those requirements are unavailable, use a small native Quickshell palette in the Linux app with the same theme, shortcuts and translations. The bar panel stays compact.
- Expose a shared, read-only candidate model from Rimokon's configured devices, available app IDs/favourites and validated scenes. Use cached status/capabilities when available and mark unknown/stale fields. Opening or searching the palette performs no wake, setup, discovery or live app launch. An explicit refresh may read an already configured device. The CLI and remote windows still work without the palette.
- Each candidate has an opaque action ID, display label, exact target identity, required capability and configuration revision, and a rendered confirmation summary. Search locally by action and room names, with matching highlights. The action goes through existing typed command/routing logic (or Rimokon's exact selector) on activation. Do not execute the query text as a command. Revalidate the selected ID against the latest settings and capabilities; a changed/removed device or stale action asks for a new selection.
- Room-only rows may open Remote or select the room explicitly. Opening controls must preserve power state. A speaker-only home offers the supported speaker controls. Every mutation displays its exact target even if the default TV changes elsewhere. A scene that reaches several devices lists all affected rooms and asks once before dispatch. Ambiguous targets remain choices, not silent prefix matches. Cancel or a stale result cannot send an action, and one Enter executes at most once.

## Interaction and privacy

Focus the search on open, use arrows to move, Enter to activate and Escape to close without acting. Restore focus to the invoking surface. Include a visible selection, accessible labels including the room, English and Arabic text, appropriate right-to-left reading order and physical spatial keys, as in the [approved remote design](remote-controls.md). An explicit clipboard action asks before reading the clipboard and shows the parsed target/action before sending. The first version can omit that action entirely.

Recently played files and links can follow #274 and #681. Use one private opt-in history with a clear/delete/disable control and sanitized display titles. Replay resolves the opaque entry and exact saved device locally. Neither search nor preview should read source credentials or put links, text or clipboard contents in logs, shell commands or retained selection history. Raycast (#22) can later use the same candidate/action contract.

## Acceptance

With sealed simulators and a mock launcher, search two similarly named rooms, navigate by keyboard, launch an app in the second room, cancel, change the CLI default mid-selection, remove that device before Enter, launch a multi-room scene with and without confirmation, and operate a speaker-only home. Assert every receiver's actual effects, with zero commands from opening/searching/cancelling or stale/ambiguous selection. Test no clipboard read before permission, one Enter under key repeat, failed/unreachable target, focus return, small window, Arabic and accessibility labels, and a launcher version without the required capability. Verify native launcher/Quickshell behavior on the hosted or lead desktop fixture after the spike.

## Implementation choices

Omarchy’s static TV submenu cannot search runtime choices. The menu’s select mode can filter rows, but returns the label and detail and closes the window on Enter. It cannot keep a separate opaque ID and the same focused selection during a second confirmation. Rimokon opens an independent Quickshell window with its Linux app’s theme and English and Arabic strings. The palette never loads the remote’s background status service.

`rimokon palette --json` reads only local data. The caller filters the rows, shows the targets and returns a selected ID. The Go command checks it against a fresh model before delivery. This first version supports saved remotes, speaker mute controls, known favourites and the scene commands that can be compiled with exact destinations. Nothing reads the clipboard, remembers a query or registers a key. The proposed Super+Shift+Space shortcut is already Omarchy’s bar toggle. Super+Alt+P is a suggestion to check locally.
