# Beam’s design system

Beam controls televisions and speakers from a computer. The [site](../site/index.html) should show a visitor what they can do, let them try it and help them find the right install command. The [controls reference](design/remote-controls.md) describes the planned panel, Remote and Cast across platforms, with [interactive examples and screenshots](design/remote-controls.md#try-the-design) and a [Windows tray concept](design/remote-controls.md#windows-tray-preview).

![Beam on desktop with a lake playing on the illustrated TV, a remote you can press and a command underneath](design/after-desktop.png)

[Mobile layout](design/after-mobile.png) · [Website styles](../site/beam.css) · [Interactions](../site/beam.js) · [Control previews](../site/remote-study.html)

## The room and the screen

Use a dark room, cream type and one warm accent. Keep the strongest colour on the picture and on actions. A visitor should be able to see the command change when they press a button and recognize the same controls later in the tour.

- **Picture.** The original [lake illustration](../site/img/lake.svg) uses a limited set of warm inks. A canoe, ridgelines and progressively smaller trees give it depth at phone size. Use this artwork again in the display example so switching from Extend to Mirror has an obvious effect.
- **Hardware.** The set has a thin bezel, a deeper chin and two feet. Give the handset a distinct silhouette and use a restrained shadow and a raised edge to distinguish its keys. Reserve this depth for the illustrated hardware. Separate reading sections with space and rules.
- **Product images.** Keep screenshots in the app’s own colours. Pair the panel with its matching remote. The browser example shows the existing extension popup rendered with a sample page and devices. A screenshot should never look like an active form. Put its explanation and next action alongside it.
- **Accent.** Use amber for the primary action, focus, an active control, Beam commands and two pen marks, the headline underline and the arrow to the remote. Status colours always have a text equivalent.
- **Voice.** Explain the task first. Use the exact commands and prerequisites in [the guides](using-beam.md). A person with a Samsung TV should discover the typing limitation before installing. A person on macOS should know the wireless screen requires Linux.

## Current product and plans

The main tour and compatibility table describe the released product. Keep planned controls in a labelled preview and link to [the decision](design/remote-controls.md). Windows is a [tray concept](design/remote-controls.md#windows-tray-preview). Until the port ships, keep it out of install options and platform metadata. Screenshots of the phone remote and browser extension illustrate two different workflows.

| Visitor’s question | Place on the site | What to preserve |
| --- | --- | --- |
| What can I do from my desk? | Opening | Working playback, volume, mute and power keys with a matching command |
| Where do I control it? | Remote | Omarchy, macOS, phone, browser extension and terminal examples |
| What can I send? | Cast and Display | Files, links, queues, speakers, display modes and their requirements |
| How do I automate it? | Movie scene | A copyable scene, named devices, configuration, the agent skill and MCP |
| Will my devices work? | Compatibility | All models side by side or a single family with the setup column |
| How do I get started? | Install | Platform commands, pairing, diagnostics and network behaviour |

The interactive TV uses local sample state. [The recorded walkthrough](https://github.com/eyadsibai/beam-tv/issues/194) still needs footage from a real setup. [Performance and comparison work](https://github.com/eyadsibai/beam-tv/issues/195) needs measurements on hardware. Publish figures only with the setup, version and measurement method.

## Colour

The website’s custom properties live in [beam.css](../site/beam.css). Use the same brand colours in the logo, social artwork and README badges. The illustration can use additional shades for terrain and reflections.

| Token | Value | Role |
| --- | --- | --- |
| `--room` | `#0E0C09` | Page background |
| `--pit` | `#060504` | Standby screen and text on the main action |
| `--wall` | `#15120F` | Examples, screenshots and table header |
| `--raise` | `#25221E` | Hovered controls |
| `--line` | `#322E2A` | Decorative dividers |
| `--line-2` | `#646059` | Outlines and illustrated displays |
| `--ink` | `#F4F0E7` | Titles, links, commands |
| `--soft` | `#C6C0B7` | Body text |
| `--dim` | `#9D978F` | Secondary notes and captions |
| `--beam` | `#FCBA43` | Actions, focus and selections |
| `--beam-hi` | `#FBE6B3` | Hovered primary controls |
| `--ok` | `#75D78D` | Confirmed support or success |
| `--warn` | `#FB864D` | A setup warning |
| `--err` | `#F66D67` | An error |

### Contrast

Check text against the surface where it appears. These ratios use the sRGB values above.

| | `--pit` | `--room` | `--wall` | `--raise` |
|---|---|---|---|---|
| `--ink` | 17.9 | 17.2 | 16.4 | 13.9 |
| `--soft` | 11.3 | 10.8 | 10.3 | 8.8 |
| `--dim` | 7.0 | 6.8 | 6.5 | 5.5 |
| `--beam` | 11.9 | 11.4 | 10.9 | 9.2 |
| `--ok` | 11.5 | 11.0 | 10.5 | 8.9 |
| `--warn` | 8.4 | 8.0 | 7.7 | 6.5 |
| `--err` | 7.1 | 6.8 | 6.5 | 5.5 |

## Type and space

Use the system sans-serif for reading, navigation and headlines. Commands, file paths and the small section labels use the reader’s monospace font. The site loads no font files.

| Element | Treatment |
| --- | --- |
| Headline | Two lines. Desktop size up to 74px, weight 730, tracking −0.05em. Keep the pen stroke attached to the final word. |
| Section heading | 34–56px, weight 680, short enough for a single thought |
| Feature heading | 24–32px, weight 680 |
| Body and lead | 16–20px with 1.58–1.65 line spacing |
| Code and controls | 14–16px. Use larger type for the four-line scene. |
| Captions and table notes | 12–14px with sufficient contrast |

Use `--page` for the 76rem maximum width, `--gutter` for the viewport edges, `--gap` between columns and `--space` for section padding. Use the 8px `--r` for primary actions. Larger radii belong to equipment and media. The opening gives the TV a little over half the desktop width. At 900px or less, stack the copy, then the demo. Keep the main action and compatibility link together where they fit.

## Interaction

- The TV starts still. Press the centre key to play or pause. The side keys seek ten seconds, the top and bottom keys adjust volume. Power and mute have separate buttons. The same arrow keys work when the remote has focus. Disable the other controls in standby.
- Respect reduced motion. Keep the Omarchy recording still until someone plays it. Leaving its view stops the recording. The example TV can advance its timeline without moving the artwork.
- Use labelled buttons with a visible focus ring and a pressed state for choosing a platform or mode. Preserve direct links such as `#browser`, `#agents`, `#in-brew` and `#network`. With scripts disabled, the examples and installation commands remain readable.
- Compatibility rows have a shared baseline. Keep the feature column and header visible while scrolling. Only the table may scroll sideways. Choosing a TV family keeps the feature, answer and requirements on screen together.
- Copy only the contents of the command block. Keep commentary, prompts and optional plugin commands separate. If clipboard access fails, select the command and tell the reader to copy it.
- The page, artwork and interactions are local static files. Avoid analytics, third-party embeds, device discovery and requests to a running Beam instance.

## The logo

![Beam on white and dark backgrounds, including the favicon at actual size and enlarged five times, both one-colour marks and the wordmark](design/logo-sizes.png)

A cream dot sends a wedge of amber light to the TV. A narrow gap around the dot keeps it distinct from the light. The illustrated TV in the opening uses the same amber and cream.

| Where | Artwork | How to use it |
|---|---|---|
| README, site header and Mac app | [Full logo](../assets/logo.svg) | Keep the dark tile on light and dark pages. The README uses 112px and the site header uses 40px on desktop and 33px on phones. |
| Browser tab | [Favicon](../assets/favicon.svg) | Drawn on a 16px grid. At 16px and 32px the screen, light and dot carry the shape. The bezel, stand and power light would crowd it. |
| Website and social card | [Wordmark](../assets/wordmark.svg) | The sloping middle stroke of the B follows the beam. Use the cream letters on a dark background. In the header, leave 8px between the logo and the wordmark (68px on desktop and 58px on phones). Give the link one accessible name with `alt="Beam"` on the wordmark and `alt=""` on the logo. |
| One-colour print or template icons | [Black](../assets/logo-black.svg) or [white](../assets/logo-white.svg) | Use black on light, white on dark. The gaps are transparent so the screen and light stay separate in one ink. |

The full logo uses a 512-unit grid. The tile is `--wall`, the dot `--ink`, the beam `--beam` and the screen `--beam-hi`. The bezel and stand use `--line-2` and turn brown (`#634617`) where the light crosses them. Keep each fill flat.

The social card has its own copy of the logo and wordmark in [social.svg](../assets/social.svg) so it renders on its own. Keep those shapes and the headline underline in sync with the site. On the card the room replaces the tile, so use `--room` for the gap around the dot. After changing the artwork, regenerate the card and the Mac icon.

```sh
# the social card: GitHub's preview and the site's og:image (the text needs JetBrains Mono installed)
rsvg-convert -w 1280 -h 640 assets/social.svg -o assets/social.png

# the Mac app's icon: the logo at 824px, centred on a clear 1024px square
rsvg-convert -w 824 -h 824 assets/logo.svg -o /tmp/logo-824.png
magick -size 1024x1024 xc:none /tmp/logo-824.png -geometry +100+100 -composite -strip macos/AppIcon.png
```

## The README

The [README](../README.md) opens with the same illustrated TV, wordmark and headline as the website. Its banner links to the demo. Keep Install in the first navigation row. Show the proposed controls in labelled galleries, with links to the matching interactive examples. Keep the released screenshots under **Current release** and identify Windows as a future concept.

- Use the [wide banner](../assets/readme.png) by default and the [stacked version](../assets/readme-mobile.png) at 600px and below. GitHub strips inline CSS. Use a `picture` element and keep the name and tagline in the image’s alternative text.
- Badges use `labelColor=15120F` (`--wall`) and the accent `FCBA43` as their colour. shields.io sets dark text on the amber by itself.
- A badge that reports a state keeps the state's own colour. The CI badge sets only `labelColor`, so it is still green when the tests pass and red when they don't.
- Screenshots keep the colours of the app they show. Give the three remotes proportional widths so they fit in one row on phones. Link each picture to its full-size image and put the platform links in the caption.
- To refresh the galleries, open the examples in the [control reference](design/remote-controls.md#try-the-design) at 1400px wide and 2× pixel density. Capture the panel including its bar (`.panel`), the Remote (`.remote.unit`), Beam Cast (`.cast.unit`) or the phone (`.mobile.unit`). Use the Mac TV playlist for the menu, the Mac Library for Cast and the default film for the others. In [Send to TV](../site/send-study.html) capture `#popup` for YouTube and for the other room. Keep captions and target names consistent with the captures.

<details>
<summary>Refresh the README banners from the site</summary>

Open the locally assembled page described [below](#checking-a-change). With a fresh page and the TV in its initial state, run this snippet in the browser console. It rearranges the existing opening for a still capture.

```js
const pitch = document.querySelector('.pitch')
pitch.replaceChildren(document.querySelector('.brand'), document.querySelector('h1'), document.querySelector('.readout'))
document.querySelector('.invite').hidden = true
const style = document.createElement('style')
style.textContent = `
  .hero { width:1120px; padding:40px 46px 36px 66px; gap:24px; grid-template-columns:46fr 54fr; background:var(--room) }
  .pitch { display:grid; justify-items:start; gap:31px }
  .brand img:first-child { width:48px }
  .brand img:last-child { width:90px }
  h1 { font-size:64px }
  .readout { position:static; border:none; background:none; padding:6px 0; gap:12px; font-size:21px }
  @media (max-width:600px) {
    .hero { width:420px; padding:28px 24px 20px; grid-template-columns:1fr }
    .pitch { justify-items:center; gap:18px; text-align:center }
    .brand img:first-child { width:38px }
    .brand img:last-child { width:68px }
    h1 { font-size:48px }
    .readout { display:none }
  }
`
document.head.append(style)
```

In Chromium’s device toolbar, use a device pixel ratio of 2. At viewport widths of 1280px and 480px, select the `.hero` element in the inspector and use **Capture node screenshot**. Save the two images to `assets/readme.png` and `assets/readme-mobile.png` respectively. Reload the page to restore the tour. Check both layouts in the rendered README on a light and a dark background.

</details>

## Checking a change

To preview locally, copy `site/` and `assets/` into the same directory layout as [the Pages workflow](../.github/workflows/pages.yml).

```sh
out=$(mktemp -d) && cp -R site/. "$out/" && cp -R assets "$out/assets" && xdg-open "$out/index.html"   # `open` on a Mac
```

Check the assembled site on a narrow phone, a tablet and a desktop. Refresh [the desktop capture](design/after-desktop.png) at 1440 × 940 and [the mobile capture](design/after-mobile.png) at 390 × 850 when the opening changes.

1. Use the remote by mouse and keyboard. Check power, muted volume, playback, seek and reduced motion.
2. Switch through every client. Start and stop the Omarchy recording. Verify Cast screenshots, Extend and Mirror, and the Windows concept link.
3. Select each TV family and scroll the table on a phone. Check that the page width stays fixed.
4. Copy the movie scene and each install block. Test denied clipboard access as well. Follow a direct link to a hidden example.
5. Check the navigation and the guides without JavaScript. Open the network panel in developer tools and check that the tour loads only local assets.

When the logo changes, refresh `docs/design/logo-sizes.png` and inspect the favicon at actual size and enlarged with nearest-neighbour sampling.

```sh
for s in 32 128; do rsvg-convert -w "$s" assets/logo.svg -o "/tmp/logo-$s.png"; done
for s in 16 32; do rsvg-convert -w "$s" assets/favicon.svg -o "/tmp/favicon-$s.png"; done
magick /tmp/favicon-16.png -sample 500% /tmp/favicon-detail.png
```

The Pages workflow copies the directory as written. Keep the site free of a build step.
