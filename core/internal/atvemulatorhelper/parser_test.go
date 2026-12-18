package atvemulatorhelper

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testSHA = "0123456789abcdef0123456789abcdef01234567"

func archive(url string) string {
	return "<archive><complete><url>" + url + "</url><checksum>" + testSHA + "</checksum><size>123</size></complete></archive>"
}
func pkg(version, archives string) string {
	return `<r:remotePackage xmlns:r="urn:repo" path="emulator"><revision>` + version + "</revision><archives>" + archives + "</archives></r:remotePackage>"
}
func catalogue(packages ...string) string {
	return "<repository>" + strings.Join(packages, "") + "</repository>"
}

func TestCatalogueRevisionTupleAndDocumentOrder(t *testing.T) {
	// Catalogue versions are integers and compare as sequences. Neither
	// machine-sized integer overflow nor lexical sorting changes the winner.
	xml := "\xef\xbb\xbf" + catalogue(
		pkg("<major>9223372036854775807</major>", archive("old.zip")),
		pkg("<major>9223372036854775808</major>", archive("new.zip")),
		pkg("<major>9223372036854775808</major><minor>0</minor>", archive("newer.zip")+archive("same.zip")),
		pkg("<major>9223372036854775808</major><minor>0</minor>", archive("later.zip")),
	)
	got, err := cataloguePick(strings.NewReader(xml), "emulator", "linux", "x64")
	if err != nil || got != "newer.zip "+testSHA+" 123" {
		t.Fatalf("catalogue choice = %q, %v", got, err)
	}
}

func TestCatalogueDeclarationFollowsAlreadyDecodedText(t *testing.T) {
	document := catalogue(pkg("<major>1</major>", archive("valid.zip")))
	for _, encoding := range []string{"UTF-8", "ISO-8859-1", "US-ASCII", "UTF-16", "made-up"} {
		input := `<?xml version="1.0" encoding="` + encoding + `"?>` + document
		got, err := cataloguePick(strings.NewReader(input), "emulator", "linux", "x64")
		if err != nil || got != "valid.zip "+testSHA+" 123" {
			t.Errorf("XML declaration %s changed decoded text: %q, %v", encoding, got, err)
		}
	}
}

func TestCatalogueMalformedNeverOutputsPartialCandidate(t *testing.T) {
	valid := catalogue(pkg("<major>1</major>", archive("valid.zip")))
	for _, input := range []string{
		valid + "<another/>", valid + "junk", valid + "<!DOCTYPE another>", strings.TrimSuffix(valid, "</repository>"),
		"\u00a0" + valid, valid + "\u00a0", "<!FOO repository>" + valid, " \n" + `<?xml version="1.0"?>` + valid,
		`<repository><remotePackage path="emulator" path="emulator"><archives/></remotePackage></repository>`,
		catalogue(pkg("<major>one</major>", archive("valid.zip"))),
		catalogue(pkg("<major>1</major>", "<archive><url>valid.zip</url></archive>")),
		catalogue(pkg("<major>1</major>", archive("va<node/>lid.zip"))),
	} {
		var out, stderr bytes.Buffer
		code := Run([]string{"catalogue", "emulator"}, strings.NewReader(input), &out, &stderr)
		if code != 1 || out.Len() != 0 || stderr.Len() == 0 {
			t.Fatalf("malformed catalogue accepted: code=%d stdout=%q stderr=%q", code, out.String(), stderr.String())
		}
	}
}

func TestFlakePinExactFieldsAndRefusesInjection(t *testing.T) {
	const prefix = `{"nodes":{"nixpkgs":{"locked":{"rev":`
	const suffix = `,"narHash":"sha256-abcd="}}}}`
	path := filepath.Join(t.TempDir(), "flake.lock")
	for _, tc := range []struct{ data, want string }{
		{prefix + `"` + testSHA + `"` + suffix, testSHA + " sha256-abcd=\n"},
		{prefix + `"` + testSHA + `\nsha256-bad"` + suffix, ""},
		{prefix + `"` + testSHA + `"` + suffix + `{}`, ""},
		{`{"nodes":{"nixpkgs":{"locked":{"Rev":"` + testSHA + `","narHash":"sha256-abcd="}}}}`, ""},
		{`{"nodes":{"nixpkgs":{"locked":{"rev":"` + testSHA + `","narHash":"sha256-abcd=\";bad"}}}}`, ""},
		{`{"nodes":null}`, ""},
	} {
		if err := os.WriteFile(path, []byte(tc.data), 0o600); err != nil {
			t.Fatal(err)
		}
		var out, stderr bytes.Buffer
		code := Run([]string{"flake", path}, strings.NewReader(""), &out, &stderr)
		if tc.want == "" {
			if code != 1 || out.Len() != 0 || stderr.Len() == 0 {
				t.Fatalf("bad pin accepted: %d %q %q", code, out.String(), stderr.String())
			}
		} else if code != 0 || out.String() != tc.want || stderr.Len() != 0 {
			t.Fatalf("valid pin: %d %q %q", code, out.String(), stderr.String())
		}
	}
}

func TestPairDumpBoundaryAndSilentMiss(t *testing.T) {
	for _, tc := range []struct{ dump, want string }{
		{`<node nottext="ABC123" text="F A 1 2 B C"/>`, "FA12BC\n"},
		{`<node étext="ABC123" text="AB12CD"/>`, "AB12CD\n"},
		{`<node text="&#x41;B12CD"/>`, "AB12CD\n"},
		{`<node text="AB&#1;12CD"/>`, "AB12CD\n"},
		{`<node text="AB&#1CD12"/>`, "ABCD12\n"},
		{`<node text="AB&#xFDD0;12CD"/>`, "AB12CD\n"},
		{`<node text="&#4294967361;B12CD"/>`, ""},
		{`<node text="&#38;#65;B12CD"/>`, ""},
		{`<node text="A"/><node text="B"/><node text=""/><node text="1"/><node text="2"/><node text="C"/><node text="D"/>`, "AB12CD\n"},
		{`<node text="AB12CD0"/><node text="ab12cd"/><node text="no code"/>`, ""},
	} {
		var out, stderr bytes.Buffer
		code := Run([]string{"pair-code"}, strings.NewReader(tc.dump), &out, &stderr)
		wantCode := 0
		if tc.want == "" {
			wantCode = 1
		}
		if code != wantCode || out.String() != tc.want || stderr.Len() != 0 {
			t.Fatalf("pair dump result: status %d, output %q, stderr %q", code, out.String(), stderr.String())
		}
	}
}
