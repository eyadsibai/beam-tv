# Message fonts

The two bundled faces match the project's web fonts and use the same
ExtraBold weights. FFmpeg/libass loads their TrueType versions. Copyright
and the SIL Open Font License 1.1 are in OFL.txt.

M PLUS Rounded 1c 1.060 retains the project's Latin web subset, pinned to
`core/internal/web/fonts/latin-800.woff2` in commit
`57a69d777b3b5875ec2512bc5bba61a67cfb53e7` (SHA-256
`1a0383f180af817927b23daf21dc13f7be36c18edd7182266cc91c36a2306990`).
Run `woff2_decompress latin-800.woff2` and rename the result to
`RoundedMplus1c-ExtraBold.ttf`.

Baloo Bhaijaan 2 1.701 uses the full upstream face so ASCII punctuation
and digits in Arabic messages can be rendered by the same font as the
Arabic letters. Its source is pinned to the [Google Fonts repository](https://github.com/google/fonts/blob/d3d979f3d55ff92d8c696a63f337defb5c84f64e/ofl/baloobhaijaan2/BalooBhaijaan2%5Bwght%5D.ttf),
SHA-256 `3e9f07fbc796c0ddcb3e6e0aa26f9c86741d9f5b7f5cb72f4ed3c06e55a19336`.
In a scratch directory, save the font as `arabic.ttf` and instantiate its
weight as follows.

```sh
fonttools varLib.instancer arabic.ttf wght=800 --static --update-name-table --no-recalc-timestamp -o BalooBhaijaan2-ExtraBold.ttf
```

| Result | SHA-256 |
| --- | --- |
| `RoundedMplus1c-ExtraBold.ttf` | `79bea421533ac04927155613f03b2b01d0f0748bb42f43fd9b37e955091c8583` |
| `BalooBhaijaan2-ExtraBold.ttf` | `625f708d07d37ac836a4f2d2d08f1ca76762b51833280d7469d9c0a36bd2d130` |

The preview checks that libass actually uses the bundled faces. Libass may
choose a system fallback for glyphs outside their coverage.
