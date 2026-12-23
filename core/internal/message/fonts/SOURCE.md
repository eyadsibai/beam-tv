# Message fonts

These are the project's existing web fonts in a form FFmpeg/libass can load,
pinned to the web assets in commit `57a69d777b3b5875ec2512bc5bba61a67cfb53e7`.
Their copyright and SIL Open Font License 1.1 are in OFL.txt.

| Source in `core/internal/web/fonts/` | SHA-256 |
| --- | --- |
| `latin-800.woff2` (M PLUS Rounded 1c 1.060) | `1a0383f180af817927b23daf21dc13f7be36c18edd7182266cc91c36a2306990` |
| `arabic.woff2` (Baloo Bhaijaan 2 1.701) | `bd0e4157a444fc47c1a0ddd65c25629bf4719c197934660da5ee9e55723b5d23` |

To reproduce, in a scratch directory, copy the above two files and run
`woff2_decompress latin-800.woff2` and
`woff2_decompress arabic.woff2`. Rename `latin-800.ttf` to
`RoundedMplus1c-ExtraBold.ttf`; create the other static font with:

```sh
fonttools varLib.instancer arabic.ttf wght=800 --static --update-name-table --no-recalc-timestamp -o BalooBhaijaan2-ExtraBold.ttf
```

| Result | SHA-256 |
| --- | --- |
| `RoundedMplus1c-ExtraBold.ttf` | `79bea421533ac04927155613f03b2b01d0f0748bb42f43fd9b37e955091c8583` |
| `BalooBhaijaan2-ExtraBold.ttf` | `d4c144d7d15cb673a51ac451d07b7ca06944bda35581c610be56c1cd0d6fbe78` |

Both contain the project's Latin and Arabic web subsets (see
`core/internal/web/web.html` for their Unicode ranges). Libass can use a
system fallback for glyphs outside those subsets. The preview checks that
libass actually uses the bundled faces for the covered scripts.
