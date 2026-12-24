# Omarchy command palette (#265)

**Proposed, not approved**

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

## Decisions for the maintainer

1. **Launcher.** I recommend testing the current Omarchy launcher adapter first and using the small native Linux app palette only if the adapter cannot meet the target/confirmation requirements. Approve this fallback?
2. **First actions.** I recommend rooms, supported apps and named scenes first, no automatic wake on open, and second confirmation for multi-room effects. Approve keeping clipboard casting and recent files for a later opt-in step?
3. **Shortcut.** I recommend a configurable shortcut distinct from the existing Remote and Cast bindings, proposed `SUPER + SHIFT + Space` after checking for a collision in Omarchy. Which shortcut should be the default?
4. **Shared API.** I recommend a stable read-only candidate/action format that the launcher and future Raycast client share. Approve the exact-target, revalidation and no-arbitrary-query-execution boundary?
