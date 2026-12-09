# Beam's design system

The colours, type and rules behind [the website](../site/index.html), [the logo](../assets/logo.svg), the social card and the README. Read this before changing how any of them look, so they keep looking like one thing.

![The website's first screen: a dark page, an amber beam running from a terminal to a drawing of a TV](design/after-desktop.png)

## The idea: a dark room and one warm light

Beam throws something from your computer onto the TV, so the look is a beam of light in a dark room: a warm near-black page, and one amber light on it.

Amber was chosen for three reasons. It is the colour of a projector lamp. It is the colour of an amber terminal, and Beam is a command-line tool. And it keeps Beam away from the violet-to-cyan gradient that most new developer tools share, which the old site had.

Three rules follow from the idea:

1. **Amber marks what you send.** A command you type, the main button, a link's underline, the focus ring, the selected item. If it isn't something the reader types, clicks or has selected, it isn't amber. The one exception is the end of the headline, "the remote."
2. **Blue belongs to the screen.** It is the TV's own glow, and it appears only in drawings, to show a picture that is different from yours (the second monitor in `extend`). It is never text, a link or a button.
3. **One light per view.** A glow or a gradient is light, so it is kept for the beam and for what it lands on: the TV in the hero, the faint spill on the page behind it, and the one behind the closing buttons. A picture on a screen may use gradients, since a screen is lit. Cards, buttons and text are flat.

The site is dark only. The idea needs a dark room, so there is no light theme, and the page declares `color-scheme: dark` so the browser's own controls match.

## Colour

The tokens are CSS custom properties at the top of `site/index.html`. The same hex values are written into `assets/logo.svg`, `assets/social.svg` and the README's badge links, because those can't read CSS. Change a value in all four places.

### The room: backgrounds and lines

| Token | Hex | Use |
|---|---|---|
| `--pit` | `#060504` | Wells that are darker than the page: code blocks, the terminal, the TV's screen when it is off |
| `--room` | `#0E0C09` | The page |
| `--wall` | `#15120F` | Bands and cards: the "works with" strip, boxes, the table, the closing section. Also the logo's tile and the badges' label |
| `--panel` | `#1C1915` | A surface on a card: the table's header |
| `--raise` | `#25221E` | Controls and the hovered or current item: Copy buttons, the current command |
| `--line` | `#322E2A` | Hairlines between things. Decoration only: 1.45:1 on the page |
| `--line-2` | `#646059` | The edge of a control or a well: buttons, the install box, the terminal, `kbd`. 3.1:1 on the page |

### Text

| Token | Hex | Use |
|---|---|---|
| `--ink` | `#F4F0E7` | Headings, code, links, anything to read first |
| `--soft` | `#C6C0B7` | Body text |
| `--dim` | `#9D978F` | Labels, captions, comments, "No" in the table |

### The light

| Token | Hex | Use |
|---|---|---|
| `--beam` | `#FCBA43` | The accent. Rule 1 above |
| `--beam-hi` | `#FBE6B3` | The lit end of the light: the logo's screen, the main button when hovered, the bright end of a gradient |
| `--beam-lo` | `#BB731B` | The dark end of an amber gradient. Fills only, never text on a card (4.2:1 on `--raise`) |
| `--glow` | `#79C0F1` | The secondary. Rule 2 above |
| `--glow-lo` | `#27709C` | The dark end of a blue gradient. Fills only |

`--beam-rgb` holds the accent as `252 186 67`, for the few places that need it at part strength: `rgb(var(--beam-rgb)/.3)`.

### Terminal output

For the terminal-style examples, and for a result in the table. Each always comes with words that say the same thing, so nothing depends on telling the colours apart.

| Token | Hex | Use |
|---|---|---|
| `--ok` | `#75D78D` | It worked: `done.`, "Yes" in the table |
| `--warn` | `#FB864D` | Something to look at before going on |
| `--err` | `#F66D67` | It failed |

In a code block these are the classes `.ok`, `.warn` and `.err`; `.c` is a comment and `.p` is the prompt.

### Contrast

WCAG 2 contrast ratios of each text colour on each background. AA needs 4.5:1 for text and 3:1 for large text and the edges of controls; AAA needs 7:1.

| | `--pit` | `--room` | `--wall` | `--panel` | `--raise` |
|---|---|---|---|---|---|
| `--ink` | 17.9 | 17.2 | 16.4 | 15.4 | 13.9 |
| `--soft` | 11.3 | 10.8 | 10.3 | 9.7 | 8.8 |
| `--dim` | 7.0 | 6.8 | 6.5 | 6.1 | 5.5 |
| `--beam` | 11.9 | 11.4 | 10.9 | 10.2 | 9.2 |
| `--beam-hi` | 16.6 | 15.9 | 15.2 | 14.2 | 12.9 |
| `--glow` | 10.3 | 9.9 | 9.4 | 8.9 | 8.0 |
| `--ok` | 11.5 | 11.0 | 10.5 | 9.9 | 8.9 |
| `--warn` | 8.4 | 8.0 | 7.7 | 7.2 | 6.5 |
| `--err` | 7.1 | 6.8 | 6.5 | 6.1 | 5.5 |

Every pair passes AA. `--ink`, `--soft`, `--beam`, `--beam-hi`, `--glow` and `--ok` pass AAA on every background; `--dim`, `--warn` and `--err` are for short labels and single words, not paragraphs. Dark text on the accent, as on the main button, is `--room` on `--beam` at 11.4:1.

The values were picked in OKLCH so the steps are even: the backgrounds run from lightness 0.115 to 0.255 at hue 75 with almost no chroma, and the accent is `oklch(0.83 0.15 78)`. If you add a colour, check it the same way before using it for text.

### Picture colours

The drawing of the TV in the hero shows a home screen, a film, YouTube and a desktop, and needs a few colours of its own: a dusk sky, hills, grey tiles. They are the `--p-*` properties on `.screen`, and white for what a TV draws over a video. They are for that drawing only.

## Type

No web fonts. The page uses two stacks of fonts the reader already has, so there is nothing to download and nothing sent to a font host:

- `--mono`, the reader's own terminal font (`ui-monospace`, then JetBrains Mono, SF Mono, Menlo, Cascadia, Consolas, DejaVu Sans Mono). For headings, labels, buttons and code. Beam is something you type, and its headings are set in the font you type it in.
- `--sans`, the system's interface font. For everything you read as prose.

| Token | Size | Use |
|---|---|---|
| `--t-h1` | 34 to 58px, fluid | The one headline. Mono 700, tracking -0.045em |
| `--t-h2` | 24 to 34px, fluid | Section headings. Mono 700, tracking -0.035em |
| `--t-lead` | 17 to 19px, fluid | The paragraph under the headline |
| `--t-18` | 18px | The paragraph under a section heading |
| `--t-16` | 16px | Body text, and `h3` in mono 700 |
| `--t-15` | 15px | Secondary prose: notes, the table, the text under a code block |
| `--t-14` | 14px | Commands you can run or pick, small print |
| `--t-13` | 13px | Mono labels, the navigation, code blocks |
| `--t-12` | 12px | The smallest label: captions, tags, small buttons. Nothing goes below this |

Mono weights are 500 for labels, 600 for buttons and 700 for headings. Body text has a line height of 1.6, small text 1.45 to 1.5, and code 1.7.

## Space, radius and shadow

**Space** is on a 4px grid: `--s-1` to `--s-9` are 4, 8, 12, 16, 24, 32, 48, 64 and 96px. `--gut` is the page's side margin, `--sec` the space above and below a section, and `--max` (1120px) the width of the column.

**Radius** has three steps and a pill, and the step says what the thing is:

| Token | Size | Use |
|---|---|---|
| `--r-1` | 6px | Controls: buttons, `kbd`, the navigation, the current row |
| `--r-2` | 10px | Wells: code blocks, the terminal, the install box, screenshots |
| `--r-3` | 16px | Cards: boxes, the table, the TV |
| `--r-pill` | 999px | Tags and the TV picker |

**Shadow** has two values, and most things have neither. A card is told apart from the page by its background and a hairline, not by a shadow.

| Token | Use |
|---|---|
| `--float` | Things drawn as objects in the room: the terminal and the TV in the hero |
| `--lit` | An amber glow, for what the beam lands on: the TV while it is on |

## The logo

![The logo at 128, 32 and 16px, on a white page and on GitHub's dark page](design/logo-sizes.png)

Three shapes on a dark tile: a dot (the source, you), a wedge (the beam) and a rounded rectangle (the lit screen). The beam's two edges touch the screen's top-left and bottom-right corners, so it reads as light spreading to fill the screen. The hero on the website is the same drawing at full size: the terminal, the beam, the TV.

- It is drawn on a 512 grid. The tile is `--wall`, the dot `--ink`, the screen `--beam-hi`, and the beam runs from `--beam` to `--beam` at about a third strength.
- The tile is part of the logo. It gives the mark its dark room, which is what lets one file work on a white page and on a dark one. Don't place the mark on a light background without it. On a background that is already `--room` or `--wall`, as on the social card, the tile can go.
- It holds down to 16px because it has no strokes and no detail smaller than the dot. Don't add any: no TV stand, no laptop, no outline.
- Don't recolour it. One hue is what makes it recognisable at 16px.

Two files are rendered from it. Make them again after changing `assets/logo.svg`:

```sh
# the social card: GitHub's preview and the site's og:image (the text needs JetBrains Mono installed)
rsvg-convert -w 1280 -h 640 assets/social.svg -o assets/social.png

# the Mac app's icon: the logo at 824px, centred on a clear 1024px square
rsvg-convert -w 824 -h 824 assets/logo.svg -o /tmp/logo-824.png
magick -size 1024x1024 xc:none /tmp/logo-824.png -geometry +100+100 -composite macos/AppIcon.png
```

`assets/social.svg` holds its own copy of the three shapes, so change them there too, before rendering it.

## The README

GitHub strips CSS from a README, so colour reaches it only through images: the logo, and the badges.

- Badges use `labelColor=15120F` (`--wall`) and the accent `FCBA43` as their colour. shields.io sets dark text on the amber by itself.
- A badge that reports a state keeps the state's own colour. The CI badge sets only `labelColor`, so it is still green when the tests pass and red when they don't.
- Screenshots keep the colours of the app they show.

## Checking a change

The site is `site/index.html` with `assets/` beside it, which is how [the Pages workflow](../.github/workflows/pages.yml) publishes it:

```sh
out=$(mktemp -d) && cp -R site/. "$out/" && cp -R assets "$out/assets" && xdg-open "$out/index.html"   # `open` on a Mac
```

Look at it at 1440px and at 390px wide, step through the five commands in the hero, and turn on "reduce motion" once. For the logo, render it at 16, 32 and 128px on white and on `#0d1117`:

```sh
for s in 16 32 128; do rsvg-convert -w $s -h $s assets/logo.svg -o /tmp/logo-$s.png; done
```

The site stays one HTML file with no build step, no web fonts and no requests to other hosts.
