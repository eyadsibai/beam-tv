# CPython MIME oracle

`mime-python314.json` records CPython 3.14.10 `mimetypes.guess_type(path)[0] or ""` results. The first 23 paths are the original live-oracle test's inputs. The remaining paths exercise compound and compressed suffixes, extension case, Unicode case, hidden names, comment handling, Unicode whitespace, and file precedence.

To refresh the data with stock CPython 3.14 on Linux or Darwin, record its stock `mimetypes.knownfiles` list, then set `mimetypes.knownfiles` to an empty list and call `mimetypes.init()` before recording the `default` results. Write the two recorded `files` as UTF-8 in a scratch folder, create `directory.types` as a directory and leave `missing.types` absent. Set `mimetypes.knownfiles` to the full scratch paths in this order: `early.types`, `missing.types`, `directory.types`, `late.types`. Call `mimetypes.init()` again and record the `overlay` results for the same paths. Do not use Beam's own MIME table or parser to derive these expected values.

The default Go test uses separate processes for the two databases and an empty `PATH`. MIME files on actual systems can be changed independently of Beam. For example, the 3.14 default for MKV is `video/matroska`, while this capture machine’s `/etc/mime.types` provides `video/x-matroska`. A recorded database cannot assert a different host’s live contents. The previous host-specific comparison remains available from `core/` when Python is installed:

```sh
BEAM_TEST_MIME_ORACLE=1 go test -count=1 ./internal/dlna -run '^TestGuessTypeMatchesHostPython$'
```

The live witness retains the original Python version and stock MIME-file-list checks, including the skip for incompatible Python builds.
