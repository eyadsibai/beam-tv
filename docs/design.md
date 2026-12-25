# Rimokon’s design system

Rimokon is a remote control for the TVs and speakers in a home. It should look like one: a few big rounded keys in two colours, on something you would leave on the sofa. The [site](../site/index.html), the phone remote and the logo share the same shapes, colours and type.

| By day | At night |
|---|---|
| ![The first screen by day: the headline, a TV showing a ferry at sea, and the logo as a large remote, on pale green](design/after-desktop.png) | ![The same screen at night, on dark aubergine](design/after-desktop-night.png) |

On a phone: [by day](design/after-mobile.png), [at night](design/after-mobile-night.png). Before the change: [desktop](design/before-desktop.png), [phone](design/before-mobile.png), [logo](design/before-logo-sizes.png), [social card](design/before-social.png).

Files: [site.css](../site/site.css), [site.js](../site/site.js), [the pictures](../assets) and [the preview of the remotes](../site/remote-study.html). The phone remote carries its own copy of the colours and fonts, in [web.html](../core/internal/web/web.html), because it is served without the site. The Linux app’s windows have a copy of the colours alone, for desktops other than Omarchy, in [Style.qml](../apps/linux/Rimokon/Style.qml).

## Principles

1. **The logo is the remote.** On the first screen its plus and minus keys work. Nothing else on the page competes with that.
2. **Persimmon means “do this”.** It is for the one main action: Install on the site, Power on the phone remote and, outside Omarchy, in the Linux app. If two things on a screen are persimmon, one of them is wrong. The app icon is the only other place for it.
3. **Bands and keys, not cards.** A page is a stack of flat bands of colour. Things you press are round. No shadows, no gradients, no thin outlines.
4. **It follows the visitor.** Celadon by day, aubergine at night, from their system setting. There is no switch.
5. **Commands are words.** They are set in M PLUS 1 Code, so l and 1, or - and --, can’t be mixed up. Everything else stays in the rounded type. No terminal windows, no monospaced labels.
6. **Say what it does.** Openings, previews and the social card name no TV brand. Brands are for compatibility facts, and every fact is also in the README or the guides.

## Colour

| Name | Value | Use |
|---|---|---|
| Celadon | `#BCDCCB` | The ground by day. Marks and the pressed key at night |
| Aubergine | `#3A1238` | Text, keys and the logo by day. Raised surfaces at night |
| Persimmon | `#FF5A36` | The one main action, and the app icon |
| Key | `#9CC4AF` | A quieter ground: the round pad, dividing lines |
| Mist | `#F3FAF5` | Keys and the lightest band by day. Text at night |

Four shades of aubergine support them: `#240A23` is the ground at night, `#4A2148` a key at night, `#6B3F68` a dividing line at night and `#5A3557` quiet text by day. Quiet text at night is `#CDB9CC` or `#DCCFDB`.

A band sets its colours once, with a class (`celadon`, `mist`, `key` or `ink`), and everything in it uses the names below. Use the names, not the values, so night keeps working.

| Name | What it colours |
|---|---|
| `--bg`, `--ink`, `--soft` | The ground, text, quiet text |
| `--key` | Something you can press |
| `--strong`, `--on-strong` | Something pressed or chosen, and the text on it |
| `--pad`, `--line` | A larger surface, a dividing line |

Contrast (WCAG AA asks for 4.5 for text):

| By day | Ratio | At night | Ratio |
|---|---|---|---|
| Aubergine on mist | 15.0 | Mist on `#240A23` | 17.3 |
| Aubergine on celadon | 10.8 | Mist on aubergine | 15.0 |
| Aubergine on key | 8.3 | Mist on `#4A2148` | 12.4 |
| Quiet text on celadon | 6.8 | Quiet text on `#240A23` | 10.0 |
| Aubergine on persimmon | 5.1 | Aubergine on persimmon | 5.1 |

Text on persimmon is aubergine. White on it is too faint.

## Type

- **M PLUS Rounded 1c** for English, in two weights: 500 to read, 800 for headings, links and buttons.
- **M PLUS 1 Code**, in bold, for what people type or copy: install lines, terminal blocks, commands in a sentence and the command under the sample TV. Its joined-up letters are off.
- **Baloo Bhaijaan 2** for Arabic.

All three are under the [SIL Open Font License](../site/fonts/OFL.txt). The site serves its own subsets from `site/fonts` and asks no font host. The Arabic file is fetched only when a page has Arabic on it. The Japanese name is drawn as an outline, so it needs no font.

Headings are tight (letter spacing −0.03 to −0.04em) and set in sentence case. Reading text is 17–20px with lines of up to about 75 characters. Don’t put small labels above headings, and don’t set anything in capitals.

## The logo

![The logo on its tile, the app icon, the one-colour mark, the wordmark and the tab icon at 32 and 16 pixels, on light and dark](design/logo-sizes.png)

It is リ (*ri*, the first letter of リモコン), drawn as two rocker keys: two strokes 24 units wide, with round ends.

```svg
<path d="M36 28V62M84 28V60C84 82 72 94 52 98" fill="none" stroke-width="24" stroke-linecap="round"/>
```

| Where | File |
|---|---|
| README and anywhere square | [logo.svg](../assets/logo.svg), [logo.png](../assets/logo.png) |
| Mac app, browser extension, the phone remote’s tab and home screen, any app launcher | [app-icon.svg](../assets/app-icon.svg) |
| The website’s browser tab | [favicon.svg](../assets/favicon.svg): the mark fills more of the tile, so it reads at 16px |
| Beside the name | [wordmark.svg](../assets/wordmark.svg), and [wordmark-night.svg](../assets/wordmark-night.svg) on dark |
| One ink | [logo-black.svg](../assets/logo-black.svg), [logo-white.svg](../assets/logo-white.svg) |
| Link previews | [social.svg](../assets/social.svg), [social.png](../assets/social.png) |

`rimokon web` carries its own copy of the app icon, in [web.go](../core/internal/web/web.go).

Plus and minus signs may go on the keys when the mark is 200px or larger. Smaller, leave them off. Don’t tilt it, outline it or change the gap between the keys.

The name is written `rimokon` in the wordmark and Rimokon in text. All lettering in these files is outlined, so they look the same without the fonts.

After changing a drawing, make the PNG files again:

```sh
rsvg-convert -w 1280 assets/social.svg -o assets/social.png
rsvg-convert -w 512 assets/logo.svg -o assets/logo.png

# the Mac icon: 824px, centred on a clear 1024px square
rsvg-convert -w 824 assets/app-icon.svg -o /tmp/icon.png
magick -size 1024x1024 xc:none /tmp/icon.png -geometry +100+100 -composite -strip macos/AppIcon.png

# the extension: 48 and 128 from the app icon; 16 and 32 have the tab icon’s larger mark
for s in 48 128; do rsvg-convert -w $s assets/app-icon.svg -o extension/icons/beam-$s.png; done
sed 's/#BCDCCB/#3A1238/;s/stroke="#3A1238"/stroke="#FF5A36"/' assets/favicon.svg > /tmp/small.svg
for s in 16 32; do rsvg-convert -w $s /tmp/small.svg -o extension/icons/beam-$s.png; done
```

## The site

| The visitor asks | Where |
|---|---|
| What is it? | The first screen, with a TV and a remote to try |
| Where do I press? | Phone, Omarchy, Mac, browser and terminal, one at a time |
| What can I send? | Casting, and the TV as a second screen |
| Can I automate it? | The four-line scene, other rooms, more commands |
| Will my TV do? | The compatibility table, whole or for one TV |
| How do I start? | Install, pairing, what happens on the network |

- **The sample TV** plays *The Last Crossing*, a ferry drawn with the logo’s own strokes ([sea](../site/img/sea.svg), [boat](../site/img/boat.svg)). The boat’s place on the water is the place in the film, so seeking can be seen. The progress bar has a plain dark band under the water. The left key has + and − for the volume. The right key has forward and back arrows, the same signs as the phone remote. The page says it is a sample.
- **Pictures of the apps** are real and keep the app’s own colours. Text shown as output was really printed. The example setup was recorded against the simulated TV used by the tests, and says so.
- **Addresses** of a real network never appear.
- **Movement** only answers a press. With reduced motion there is none.
- **Without scripts** everything can still be read, and the keys do nothing.
- **Links to one part** (`#browser`, `#in-brew`, `#network`, `#agents`) open whatever is hiding it. Keep these names.
- **Planned things** stay out of the tour. The [preview of the remotes](../site/remote-study.html) belongs to its [decision record](design/remote-controls.md) and draws each system’s own look inside this one.

### A page for each kind of TV

[site/tv](../site/tv) has a page for each kind, for people who search for their own TV. Its first screen shows twelve keys: a solid key works on that TV, a half one works partly, and a ring is one it lacks. The table on the home page uses the same three marks.

Don’t edit these pages by hand. Their words are in [tvpages.go](../core/internal/tvpages/tvpages.go) and their layout in [page.html](../core/internal/tvpages/page.html). What works comes from what the driver registers. After a change, write them again, in `core`:

```sh
RIMOKON_GOLDEN=write go test ./internal/tvpages
```

The same tests fail when the home page’s table or the README’s says something else than these pages.

## The README

Badges use `labelColor=3A1238` and the colour `BCDCCB`. A badge that reports a state, such as CI, keeps the state’s own colour.

## Checking a change

There is no build step. Lay the site out as [the Pages workflow](../.github/workflows/pages.yml) does, and serve that folder with any static file server:

```sh
out=$(mktemp -d) && cp -R site/. "$out/" && cp -R assets "$out/assets" && echo "$out"
```

At 390 and 1440px, by day and at night:

1. Press every key on the first screen, with the mouse and with the keyboard. The arrow keys work once a key has the focus.
2. Open every remote, install method and TV. Only the table may scroll sideways.
3. Tab through the page: each stop has a visible ring.
4. Turn on reduced motion, then turn off scripts.
5. In the network panel, every request goes to the site itself.

Take the pictures in `docs/design` again when the first screen changes: 1440 × 940 and 390 × 850.
