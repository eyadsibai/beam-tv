package ci

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Frozen independent protocol oracles, freshly checked byte for byte against
// androidtvremote2's protocol/protobuf classes (33 files) and pychromecast's
// protobuf encoder (13 frames). The SHA-pinned historical generator source is
// in merged commit 500eb9411101552a5ff96ec49e563e39b7792b39:
//
//	tests/fixtures/atvremote/make.py
//	  source SHA256 39b1db012483a0619d48aeccfb25c4ec5a9b4c90502fb8f5d155d91ba155b382
//	  androidtvremote2==0.3.3
//	tests/sim/make_cast_frames.py
//	  source SHA256 1446cfd3b5ccd424b3009f1d3580d00068a11e82b96bf249eeb133a12ecec50d
//	  pychromecast>=14,<15
//
// To reproduce independently, use git show <the SHA above>:<generator path>
// to recover that source into a scratch directory. Copy the Android corpus
// (including secrets.json's public key-number vectors) beside its generator,
// then run `uv run --script make.py --check` there. Running without --check
// regenerates the data in scratch. Run `uv run --script make_cast_frames.py`
// in a separate scratch directory to regenerate the Cast JSON. Use cached or
// independently installed generator dependencies; compare exact bytes before
// deliberately updating this manifest. Do not generate the oracle from Beam's
// own codec. The existing driver, simulator, keycode, secret and Cast frame Go
// tests compare Beam's actual protocol behavior to these independent vectors.
var frozenAndroidOracle = map[string]string{
	"client-app-link-long.hex":    "6acd4b6b38d56a257ee785842a26cc5aa264e45158eaf0a58aad5ba49dc0ad3a",
	"client-app-link-market.hex":  "efb688960668a4dfc394f04a371b58cf4a9a2483cb674eb91d1e5393d8bead6e",
	"client-app-link-youtube.hex": "620582d3b592f6be0b91497ee58bc93b5b17f38567168a7ecb6346769489cc8a",
	"client-configuration.hex":    "aba2711da89cb5a9efb365c69c15134918b464219f15aa24420f24e4328f3ab0",
	"client-configure.hex":        "74b76fdb4abd3ff23aa78fe2e38c788248f83accde00f58a74c0d06bc2a51f94",
	"client-ime-batch-edit.hex":   "e5866137dfee801d93c15ec6bc17590daf2dfd7f9be5457d064b83921b8c7cdb",
	"client-key-dpad-up.hex":      "160eda020b4a214e3dc5bce1e31997134fab751c14c601ba909dd51cae4b6793",
	"client-key-power.hex":        "0c6e13b7cb5793ffdd9c400cfc0eb4a8e8bbc77a88aca45047ab4d0e15534d2b",
	"client-key-volume-mute.hex":  "35119b75d318b106f49a1190b954107efda34afc89bda2e7e705c68294c38da2",
	"client-options.hex":          "ae78a2fcdc12b6f7b133bc1b891141d0f6b66bab6b556df76eeacaecea5701e7",
	"client-pairing-request.hex":  "d951823be9ba2c881abe88521b7e6e1ac5e6a525785e0e236e9a20f42dcea4c6",
	"client-ping-response.hex":    "f740d7fd4b31f1e51c167c1f00be8fa24759e9e20108beb487a885a9a825c01c",
	"client-secret.hex":           "3c8ce32e1bdba01790c5f47aa059ce37502bbb56ec42fc5650d4f8cac1f50808",
	"client-set-active.hex":       "457eb009af68a7305d47f7d4abaa39dbbe2bd548c15372a6ce7cc1fa48a973c6",
	"framed.hex":                  "f924fa381f4a9fe4865ecc30978a5e6ca7882a8a5a05f6341729994fed7b4abb",
	"keycodes.json":               "16142d6e39031dddead12ffa00f515e5f1e286701f27e50b740da424f17c36dd",
	"secrets.json":                "66b3eaf507e463bfa26c68b71111b3ae4e5079911b73936c5a01c611c2a6067d",
	"tv-bad-secret.hex":           "a0a397670af312dfdae65da2720bbf7bd8a25f776a0027c71a7feb784be7df50",
	"tv-configuration-ack.hex":    "f3dd31a89a9a5de2a65450db88fcdf08a398b90a60caed5c4da41d17d9ef0840",
	"tv-configure.hex":            "e912c5e861f3e23cba07bfdf796a45b603f8f0f3027bf775850c9dace388d01b",
	"tv-ime-key-inject-field.hex": "5d7c0dd5c5790d074918a1b329ac677c6ad82f0e8c67b54817f58f392ee614c1",
	"tv-ime-key-inject.hex":       "3911f5689436f617a47b9503391426d420fccb36373c0039eecf1e8f640c3adf",
	"tv-ime-show.hex":             "94558bc6a6a1418e868b038bb574fde4fd7410d9b911031156ef26217884a896",
	"tv-link-refused.hex":         "4cd112c196e0d27cfd992b8578dc20a1b9e8d87d5815cfba14a37ee957a08b93",
	"tv-options.hex":              "432fec5f18d628943010fa2d96479fe8138e43abbdf3ba609a01e2e7045e6bbb",
	"tv-pairing-request-ack.hex":  "3411acafe43548117b0dc72f9adc2399eae5e2926fcb1f9263e8b766e07043eb",
	"tv-ping.hex":                 "94bf2ad82b835333bf9187eaf5fd98836b093956de75127bf594ce0b341945db",
	"tv-secret-ack.hex":           "0a71ed1345d0a44fd18c7bf7d0aeb8d472a5bc261c0dd0bbd9418c0b98ce3395",
	"tv-set-active.hex":           "83452082d125dc3b537c906605e85731b0393adc37f5e3f977f0f7294bb0f493",
	"tv-start-on.hex":             "39c98cfa1a9dde1079db10683ed2fc3328fb775915ff3481c9051839ca5b523d",
	"tv-start-standby.hex":        "7edb48d8b4c3250e563b59e64585407356407fe7f652e549d69036c7f5ea1e90",
	"tv-volume-muted.hex":         "4cc7fc23db9461db0bbd2fe23e55b9875d753321eafa20209cc1b9066e1dfbd8",
	"tv-volume.hex":               "bcd4b31e869d2533a3b836ed7d098139e23135342292fc593262151ad0ca8f8b",
}

const frozenCastOracle = "fc3e2e89c3fde8b7149c6537abbbc614997e0a37ae296afdf1724aa3c5371dd8"

// frozenOracleFile refuses anything except a regular fixture with exactly the
// independent snapshot's bytes, including text formatting and final newline.
func frozenOracleFile(path, want string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular oracle fixture", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != want {
		return fmt.Errorf("%s differs from its independent snapshot: SHA256 %s, want %s", path, got, want)
	}
	return nil
}

func frozenOracleDirectory(dir string, expected map[string]string) []error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []error{err}
	}
	var problems []error
	for _, entry := range entries {
		if ext := filepath.Ext(entry.Name()); ext != ".hex" && ext != ".json" {
			continue
		}
		if _, ok := expected[entry.Name()]; !ok {
			problems = append(problems, fmt.Errorf("unexpected oracle fixture %s", entry.Name()))
		}
	}
	for _, name := range slices.Sorted(maps.Keys(expected)) {
		if err := frozenOracleFile(filepath.Join(dir, name), expected[name]); err != nil {
			problems = append(problems, err)
		}
	}
	return problems
}

func TestFrozenProtocolFixtureCorpus(t *testing.T) {
	root := packagingRoot(t)
	if len(frozenAndroidOracle) != 33 {
		t.Fatalf("Android oracle manifest has %d files, want 33", len(frozenAndroidOracle))
	}
	for _, err := range frozenOracleDirectory(filepath.Join(root, "tests/fixtures/atvremote"), frozenAndroidOracle) {
		t.Error(err)
	}
	cast := filepath.Join(root, "tests/sim/cast_frames.json")
	if err := frozenOracleFile(cast, frozenCastOracle); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(cast)
	if err != nil {
		t.Fatal(err)
	}
	var frames []json.RawMessage
	if err := json.Unmarshal(data, &frames); err != nil || len(frames) != 13 {
		t.Fatalf("Cast oracle has %d frames, want 13: %v", len(frames), err)
	}
}

func TestFrozenOracleCorpusRejectsMissingChangedExtraAndLinkedFiles(t *testing.T) {
	data := []byte("independent bytes\n")
	expected := map[string]string{"fixture.hex": fmt.Sprintf("%x", sha256.Sum256(data))}
	for _, tc := range []struct {
		name, want string
		alter      func(t *testing.T, dir, file string)
	}{
		{"missing", "no such file", func(t *testing.T, dir, file string) {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		}},
		{"changed", "differs from its independent snapshot", func(t *testing.T, dir, file string) {
			if err := os.WriteFile(file, []byte("changed"), 0600); err != nil {
				t.Fatal(err)
			}
		}},
		{"extra", "unexpected oracle fixture", func(t *testing.T, dir, file string) {
			if err := os.WriteFile(filepath.Join(dir, "extra.json"), data, 0600); err != nil {
				t.Fatal(err)
			}
		}},
		{"linked", "not a regular oracle fixture", func(t *testing.T, dir, file string) {
			other := filepath.Join(dir, "target.txt")
			if err := os.Rename(file, other); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(other, file); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "fixture.hex")
			if err := os.WriteFile(file, data, 0600); err != nil {
				t.Fatal(err)
			}
			if problems := frozenOracleDirectory(dir, expected); len(problems) != 0 {
				t.Fatalf("original fixture rejected: %v", problems)
			}
			tc.alter(t, dir, file)
			problems := frozenOracleDirectory(dir, expected)
			if len(problems) == 0 || !strings.Contains(fmt.Sprint(problems), tc.want) {
				t.Fatalf("got %v, want %q", problems, tc.want)
			}
		})
	}
}

// During the transition the independent generator still checks the corpus.
// Once it is retired from CI, the unconditional checks job must run the
// frozen inventory guard. Requiring exactly one keeps the replacement atomic.
func TestFrozenProtocolOracleScheduled(t *testing.T) {
	root := packagingRoot(t)
	workflow, err := os.ReadFile(filepath.Join(root, ".github/workflows/ci.yml"))
	if os.IsNotExist(err) {
		t.Skip("a package's source without .github")
	}
	if err != nil {
		t.Fatal(err)
	}
	checks := nativeJob(t, string(workflow), "checks")
	const old = "        run: uv run -q --script tests/fixtures/atvremote/make.py --check"
	const native = "        run: go -C core test -count=1 -v ./internal/ci -run '^(TestFrozenProtocolFixtureCorpus|TestFrozenOracleCorpusRejectsMissingChangedExtraAndLinkedFiles|TestFrozenProtocolOracleScheduled)$'"
	found := 0
	for _, step := range strings.Split(checks, "\n      - ") {
		for _, line := range strings.Split(step, "\n") {
			if line != old && line != native {
				continue
			}
			found++
			if strings.Contains(step, "\n        if:") || strings.Contains(step, "\n        continue-on-error:") {
				t.Error("protocol oracle check must run unconditionally and propagate failures")
			}
			if line == old {
				if _, err := os.Stat(filepath.Join(root, "tests/fixtures/atvremote/make.py")); err != nil {
					t.Errorf("the scheduled historical generator is missing: %v", err)
				}
			}
		}
	}
	if found != 1 {
		t.Errorf("checks schedules %d protocol oracle checks, want exactly one independent or frozen check", found)
	}
}
