# App-name Unicode data

The Go table in `../casefold.go` matches the default full case folding in Unicode 16.0.0. The independent historical CPython 3.14.10 normalization oracle in `../testdata/norm-codepoints.json` records all 155,063 assigned non-private, non-surrogate code points from the same Unicode release. Its SHA-256 is `516d21aeafd47365d1b46a4ea07b77b41e011679bb58f210ea77b76e6e9eb3cd`. Keep this reference intact, including its CPython provenance.

The development generator uses the Unicode Character Database directly. It accepts only the exact following files, obtained from the Unicode 16.0.0 release. Download them once, preserving the relative paths, before running offline. The repository does not need to contain the 2.28 MB raw inputs, and regular tests use the checked-in historical oracle without downloading files.

| Input relative to the UCD directory | SHA-256 |
| --- | --- |
| [CaseFolding.txt](https://www.unicode.org/Public/16.0.0/ucd/CaseFolding.txt) | `6f1f9c588eb4a5c718d9e8f93b782685e5c7fec872cf05e8e6878053599e09bb` |
| [UnicodeData.txt](https://www.unicode.org/Public/16.0.0/ucd/UnicodeData.txt) | `ff58e5823bd095166564a006e47d111130813dcf8bf234ef79fa51a870edb48f` |
| [extracted/DerivedNumericType.txt](https://www.unicode.org/Public/16.0.0/ucd/extracted/DerivedNumericType.txt) | `786833e0a3f5ec0c0cd0940e4c15f730f3a92163f354ecd7dede28a70c0fa892` |

Unicode data is distributed under the [Unicode License](https://www.unicode.org/license.txt), reproduced in [LICENSE-Unicode.txt](LICENSE-Unicode.txt).

From `core/`, verify the entire production casefold table and every historical oracle answer using the downloaded directory:

```sh
go run ./internal/shared/apps/generate.go -ucd-dir /path/to/ucd -check-dir internal/shared/apps
```

To generate candidates in a separate directory, run:

```sh
go run ./internal/shared/apps/generate.go -ucd-dir /path/to/ucd -out-dir /path/to/candidates
```

This writes `casefold.go` and `norm-codepoints-ucd.json`. The latter has its own Unicode data provenance, leaving the independently captured `norm-codepoints.json` intact. The default full mappings use statuses C and F in CaseFolding.txt. UnicodeData.txt supplies general categories (including paired First/Last ranges); DerivedNumericType.txt supplies all numeric code points. The oracle folds first and retains letters, numeric characters and the plus sign. It is derived without invoking Beam's normalization or Go's runtime Unicode classification tables.

A future Unicode update requires an explicit new version and input pins, review of changes to the casefold table, and a separately recorded new oracle. Retain the historical CPython reference and its category-overlap test. For the pinned version, the generator reproduces all 1,557 table mappings and verifies the historical oracle's 155,063 rows in 4,266 ranges.
