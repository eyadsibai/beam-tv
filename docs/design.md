# Beam's design system

The colours, type and rules behind [the website](../site/index.html), [the logo](../assets/logo.svg), the social card and the README. Read this before changing how any of them look, so they keep looking like one thing.

![The website's first screen: a dark page, the headline across it with a hand-drawn underline, and a flat amber beam running from a terminal to a drawing of a TV](design/after-desktop.png)

## The idea: a dark room and one warm light, printed flat

Beam throws something from your computer onto the TV, so the look is a beam of light in a dark room: a warm near-black page, and one amber light on it.

Amber was chosen for three reasons. It is the colour of a projector lamp. It is the colour of an amber terminal, and Beam is a command-line tool. And it keeps Beam away from the violet-to-cyan gradient that most new developer tools share, which the old site had.

The page should look made by a person, not generated. It is set like a printed page in two inks, amber and cream, and it shows the real thing wherever it can. Six rules follow:

1. **Amber marks what you send.** A command you type, the main button, a link's underline, the focus ring, the selected item, and the pen (rule 5). If it isn't one of those, it isn't amber. The headline is cream.
2. **No blue.** Everything is warm, the pictures on the TV too. A picture that must differ from yours (the second monitor in `extend`) uses another warm tone, never a cool colour.
3. **Flat fills only.** No gradients, no glows, no shadows, no blur: not on the page, in the pictures, in the logo or on the social card. The beam is one solid amber shape. Where a picture needs depth, it gets a few flat shapes in distinct tones, like a screen print.
4. **Show the real thing.** A real screenshot or real terminal output beats a drawing of one. The only drawings are the logo, the TV in the opening (which is the logo drawn large) and the two small diagrams of `extend` and `mirror`. Screenshots sit on the page without a frame and keep the colours of the app they show.
5. **The pen, sparingly.** A few marks are drawn by hand in amber: the underline in the headline, and an arrow from a note to the thing it is about. Three on the page is the limit. They are drawn as irregular paths, never as tidy geometry, and a note's words are plain mono text, not a handwriting font.
6. **A plain voice.** Say what Beam does and what it doesn't. Use the first person where the maker is speaking ("I build and test it on..."). Every fact must already be true in the README or the guides: no invented claims, users or quotes.

The site is dark only. The idea needs a dark room, so there is no light theme, and the page declares `color-scheme: dark` so the browser's own controls match.

## Colour

The tokens are CSS custom properties at the top of `site/index.html`. The same hex values are written into `assets/logo.svg`, `assets/social.svg` and the README's badge links, because those can't read CSS. Change a value in all four places.

### The room: backgrounds and lines

| Token | Hex | Use |
|---|---|---|
| `--pit` | `#060504` | A terminal: the one in the opening and the first-run session. Always with a `--line-2` edge, since it is close to the page |
| `--room` | `#0E0C09` | The page |
| `--wall` | `#15120F` | A file or a block of commands, as a flat label with no edge. Also the logo's tile and the badges' label |
| `--raise` | `#25221E` | Controls and the hovered or current item: Copy buttons, the current command, the TV's screen when it is off |
| `--line` | `#322E2A` | Hairlines between things. Decoration only: 1.45:1 on the page |
| `--line-2` | `#646059` | The edge of a control or a terminal, and the heavier rules. 3.1:1 on the page |

### Text

| Token | Hex | Use |
|---|---|---|
| `--ink` | `#F4F0E7` | Headings, code, links, anything to read first. The cream ink |
| `--soft` | `#C6C0B7` | Body text |
| `--dim` | `#9D978F` | Labels, captions, comments, "No" in the table |

### The light

| Token | Hex | Use |
|---|---|---|
| `--beam` | `#FCBA43` | The accent, and the beam itself. Rule 1 above |
| `--beam-hi` | `#FBE6B3` | The lit screen, in the logo and in the opening. Also the main button when hovered |
| `--beam-lo` | `#BB731B` | A darker amber, for flat shapes in a picture. Not for text |
| `--shade` | `#F0D08F` | A tone between the screen and the beam, for flat shapes in a picture. Not for text |

A picture on the lit screen is drawn in those four tones and `--room`, all flat. Keep amber and near-black away from the screen's left and bottom edges, where they would run into the beam or the page.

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

| | `--pit` | `--room` | `--wall` | `--raise` |
|---|---|---|---|---|
| `--ink` | 17.9 | 17.2 | 16.4 | 13.9 |
| `--soft` | 11.3 | 10.8 | 10.3 | 8.8 |
| `--dim` | 7.0 | 6.8 | 6.5 | 5.5 |
| `--beam` | 11.9 | 11.4 | 10.9 | 9.2 |
| `--ok` | 11.5 | 11.0 | 10.5 | 8.9 |
| `--warn` | 8.4 | 8.0 | 7.7 | 6.5 |
| `--err` | 7.1 | 6.8 | 6.5 | 5.5 |

Every pair passes AA. `--ink`, `--soft`, `--beam` and `--ok` pass AAA on every background; `--dim`, `--warn` and `--err` are for short labels and single words, not paragraphs. Dark text on the light tones is `--room`: 11.4:1 on `--beam` (the main button) and 15.9:1 on `--beam-hi` (words on the lit screen).

The values were picked in OKLCH so the steps are even: the backgrounds run from lightness 0.115 to 0.255 at hue 75 with almost no chroma, and the accent is `oklch(0.83 0.15 78)`. If you add a colour, check it the same way before using it for text.

## Type

No web fonts. The page uses two stacks of fonts the reader already has, so there is nothing to download and nothing sent to a font host:

- `--mono`, the reader's own terminal font (`ui-monospace`, then JetBrains Mono, SF Mono, Menlo, Cascadia, Consolas, DejaVu Sans Mono). For headings, labels, buttons and code. Beam is something you type, and its headings are set in the font you type it in.
- `--sans`, the system's interface font. For everything you read as prose.

| Token | Size | Use |
|---|---|---|
| `--t-h1` | 34 to 68px, fluid | The one headline, on one line across the page where there is room. Mono 700, tracking -0.045em |
| `--t-h2` | 24 to 34px, fluid | Section headings. Mono 700, tracking -0.035em |
| `--t-lead` | 17 to 19px, fluid | The paragraph under the headline |
| `--t-18` | 18px | The paragraph under a section heading |
| `--t-16` | 16px | Body text, and `h3` in mono 700 |
| `--t-15` | 15px | Secondary prose: notes, the table, the text under a code block |
| `--t-14` | 14px | Commands you can run or pick, small print |
| `--t-13` | 13px | Mono labels, the navigation, code blocks |
| `--t-12` | 12px | The smallest label: captions, tags, small buttons. Nothing goes below this |

Mono weights are 500 for labels, 600 for buttons and 700 for headings. Body text has a line height of 1.6, small text 1.45 to 1.5, and code 1.7.

## Layout

The page is laid out like a terminal session, not as a stack of centred blocks and cards.

- **The opening** is the headline across the full width, then two unequal columns: what Beam is and how to install it, beside the logo drawn large.
- **Each section** has its command in the left margin (`--rail`, 10.5rem) and what the command gives you beside it. Hand notes may hang in that margin too. Below 900px the margin folds away and the command sits above the heading.
- **Some things break out** of that column to the page's full width: the compatibility table.
- **No cards.** Nothing sits in a bordered, rounded box. Things are told apart by space, by a hairline above them, or by being a different kind of thing (a screenshot, a file, a terminal). Lists are rows between hairlines.
- **Don't line everything up.** Two screenshots of the same window are staggered, and the Mac's Cast window lies over the corner of the Omarchy one. A table is set like a printed one: a heavy rule on top, hairlines between rows, no box.
- **Install commands are shell lines**: a `# comment` saying where, then the command and a Copy button.

## Space and corners

**Space** is on a 4px grid: `--s-1` to `--s-9` are 4, 8, 12, 16, 24, 32, 48, 64 and 96px. `--gut` is the page's side margin, `--sec` the space above a section, and `--max` (1120px) the width of the page.

**Corners** are nearly square. One thing on the page is round, and it is the lit screen, as in the logo.

| Token | Size | Use |
|---|---|---|
| `--r` | 3px | Everything with corners: buttons, `kbd`, code, the terminal, screenshots |
| `--r-pill` | 999px | Tags and the TV picker |
| `--r-screen` | 12 to 22px, fluid | The lit screen in the opening |

There are no shadows and no glows (rule 3), so there are no tokens for them.

## The logo

![The logo at 128, 32 and 16px, on a white page and on GitHub's dark page](design/logo-sizes.png)

Three flat shapes on a dark tile: a dot (the source, you), a wedge (the beam) and a rounded rectangle (the lit screen). The beam's two edges touch the screen's top-left and bottom-right corners, so it reads as light spreading to fill the screen. The opening of the website is the same drawing at full size: the terminal, the beam, the TV.

- It is drawn on a 512 grid. The tile is `--wall`, the dot `--ink`, the beam `--beam` and the screen `--beam-hi`. Each is one flat fill.
- The tile is part of the logo. It gives the mark its dark room, which is what lets one file work on a white page and on a dark one. Don't place the mark on a light background without it. On a background that is already `--room` or `--wall`, as on the social card, the tile can go.
- It holds down to 16px because it has no strokes and no detail smaller than the dot. Don't add any: no TV stand, no laptop, no outline.
- Don't recolour it, and don't shade it.

Two files are rendered from it. Make them again after changing `assets/logo.svg`:

```sh
# the social card: GitHub's preview and the site's og:image (the text needs JetBrains Mono installed)
rsvg-convert -w 1280 -h 640 assets/social.svg -o assets/social.png

# the Mac app's icon: the logo at 824px, centred on a clear 1024px square
rsvg-convert -w 824 -h 824 assets/logo.svg -o /tmp/logo-824.png
magick -size 1024x1024 xc:none /tmp/logo-824.png -geometry +100+100 -composite macos/AppIcon.png
```

`assets/social.svg` holds its own copy of the three shapes and of the headline's underline, so change them there too, before rendering it.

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

Look at it at 1440px and at 390px wide, step through the five commands in the opening, and turn on "reduce motion" once. Search the file for `gradient`, `shadow` and `blur`: the only match should be the comment at the top that states the rule. For the logo, render it at 16, 32 and 128px on white and on `#0d1117`:

```sh
for s in 16 32 128; do rsvg-convert -w $s -h $s assets/logo.svg -o /tmp/logo-$s.png; done
```

The site stays one HTML file with no build step, no web fonts and no requests to other hosts.
