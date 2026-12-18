// Command atv-emulator-helper contains the local parsers for scripts/android-tv-emulator.
// It is built only when the development launcher needs it.
package main

import (
	"bufio"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"math/big"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, in io.Reader, out, stderr io.Writer) int {
	var line string
	var err error
	switch {
	case len(args) == 2 && args[0] == "catalogue":
		host := map[string]string{"linux": "linux", "darwin": "macosx"}[runtime.GOOS]
		arch := map[string]string{"amd64": "x64", "arm64": "aarch64"}[runtime.GOARCH]
		line, err = cataloguePick(in, args[1], host, arch)
	case len(args) == 2 && args[0] == "flake":
		line, err = flakePin(args[1])
	case len(args) == 1 && args[0] == "pair-code":
		var data []byte
		data, err = io.ReadAll(in)
		if err == nil {
			line = pairCode(string(data))
			if line == "" {
				return 1 // The caller keeps polling; absence is silent.
			}
		}
	default:
		fmt.Fprintln(stderr, "usage: atv-emulator-helper catalogue <package> | flake <lock file> | pair-code")
		return 2
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if _, err := fmt.Fprintln(out, line); err != nil {
		return 1
	}
	return 0
}

// A catalogue uses several XML namespaces. As ElementTree did, select by local
// name, keeping child order for the revision tuple and last duplicate field.
type xmlNode struct {
	XMLName  xml.Name
	Attrs    []xml.Attr `xml:",any,attr"`
	Text     string     `xml:",chardata"`
	Children []xmlNode  `xml:",any"`
}

// readCatalogue consumes the whole document before returning a candidate. A
// broken trailing element must not turn a partial catalogue into a download.
func readCatalogue(in io.Reader) (*xmlNode, error) {
	buffer := bufio.NewReader(in)
	if prefix, err := buffer.Peek(3); err == nil && string(prefix) == "\xef\xbb\xbf" {
		buffer.Discard(3) // UTF-8 XML documents may start with a BOM.
	}
	decoder := xml.NewDecoder(buffer)
	// The previous Python parser read stdin as Unicode before parsing XML,
	// so the encoding declaration did not reinterpret the already-decoded
	// UTF-8 text. The XML reader still rejects invalid UTF-8 bytes.
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	var root *xmlNode
	firstToken, seenDoctype := true, false
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		switch element := token.(type) {
		case xml.StartElement:
			if root != nil {
				return nil, errors.New("multiple root elements")
			}
			root = new(xmlNode)
			if err := decoder.DecodeElement(root, &element); err != nil {
				return nil, err
			}
		case xml.CharData:
			if strings.Trim(string(element), " \t\r\n") != "" {
				return nil, errors.New("unexpected text outside the root element")
			}
		case xml.Directive:
			rest, ok := strings.CutPrefix(string(element), "DOCTYPE")
			if root != nil || seenDoctype || !ok || rest == "" || !strings.ContainsAny(rest[:1], " \t\r\n") {
				return nil, errors.New("unexpected XML directive")
			}
			seenDoctype = true
		case xml.ProcInst:
			if strings.EqualFold(element.Target, "xml") && (!firstToken || element.Target != "xml") {
				return nil, errors.New("unexpected XML declaration")
			}
		}
		firstToken = false
	}
	if root == nil {
		return nil, errors.New("no root element")
	}
	if err := root.walk(func(n *xmlNode) error {
		seen := map[xml.Name]bool{}
		for _, attr := range n.Attrs {
			if seen[attr.Name] {
				return errors.New("duplicate XML attribute")
			}
			seen[attr.Name] = true
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return root, nil
}

func (n *xmlNode) attribute(name string) string {
	for _, attr := range n.Attrs {
		if attr.Name.Space == "" && attr.Name.Local == name {
			return attr.Value
		}
	}
	return ""
}

func (n *xmlNode) children() map[string]*xmlNode {
	kids := make(map[string]*xmlNode, len(n.Children))
	for i := range n.Children {
		child := &n.Children[i]
		kids[child.XMLName.Local] = child
	}
	return kids
}

func (n *xmlNode) walk(visit func(*xmlNode) error) error {
	if err := visit(n); err != nil {
		return err
	}
	for i := range n.Children {
		if err := n.Children[i].walk(visit); err != nil {
			return err
		}
	}
	return nil
}

func revision(n *xmlNode) ([]*big.Int, error) {
	var parts []*big.Int
	if n == nil {
		return parts, nil
	}
	for _, child := range n.Children {
		switch child.XMLName.Local {
		case "major", "minor", "micro":
			part, ok := new(big.Int).SetString(strings.TrimSpace(child.Text), 10)
			if !ok || len(child.Children) != 0 {
				return nil, errors.New("invalid catalogue revision")
			}
			parts = append(parts, part)
		}
	}
	return parts, nil
}

var (
	zipName = regexp.MustCompile(`^[A-Za-z0-9._-]+\.zip$`)
	sha1Sum = regexp.MustCompile(`^[0-9a-f]{40}$`)
	decimal = regexp.MustCompile(`^[0-9]+$`)
)

func archiveDownload(arc *xmlNode, host, arch string) (string, error) {
	fields := map[string]*xmlNode{}
	if err := arc.walk(func(part *xmlNode) error {
		fields[part.XMLName.Local] = part
		return nil
	}); err != nil {
		return "", err
	}
	if os := fields["host-os"]; os != nil && (os.Text != host || len(os.Children) != 0) {
		return "", nil
	}
	if cpu := fields["host-arch"]; cpu != nil && (cpu.Text != arch || len(cpu.Children) != 0) {
		return "", nil
	}
	for _, key := range []string{"url", "checksum", "size"} {
		if part := fields[key]; part == nil || part.Text == "" || len(part.Children) != 0 {
			return "", errors.New("catalogue archive is missing download metadata")
		}
	}
	url := strings.TrimSpace(fields["url"].Text)
	sha := strings.TrimSpace(fields["checksum"].Text)
	size := strings.TrimSpace(fields["size"].Text)
	// The launcher appends this bare filename to Google's fixed repository
	// URL and uses the checksum and decimal size as shell argument words.
	if !zipName.MatchString(url) || !sha1Sum.MatchString(sha) || !decimal.MatchString(size) {
		return "", nil
	}
	return url + " " + sha + " " + size, nil
}

func cataloguePick(in io.Reader, want, host, arch string) (string, error) {
	root, err := readCatalogue(in)
	if err != nil {
		return "", fmt.Errorf("invalid SDK catalogue: %w", err)
	}
	var best []*big.Int
	var download string
	err = root.walk(func(pkg *xmlNode) error {
		if pkg.XMLName.Local != "remotePackage" || pkg.attribute("path") != want {
			return nil
		}
		kids := pkg.children()
		if channel := kids["channelRef"]; channel != nil && channel.attribute("ref") != "channel-0" {
			return nil
		}
		version, err := revision(kids["revision"])
		if err != nil {
			return err
		}
		archives := kids["archives"]
		if archives == nil {
			return errors.New("catalogue package has no archives")
		}
		for i := range archives.Children {
			candidate, err := archiveDownload(&archives.Children[i], host, arch)
			if err != nil {
				return err
			}
			if candidate != "" && (download == "" || slices.CompareFunc(version, best, (*big.Int).Cmp) > 0) {
				best, download = version, candidate
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if download == "" {
		return "", fmt.Errorf("no %s for this machine in the catalogue", want)
	}
	return download, nil
}

var narHash = regexp.MustCompile(`^sha256-[A-Za-z0-9+/=]+$`)

// A pinned Nix expression receives only the exact fields the launcher already
// validates. Reject trailing or malformed input as a failed pin.
func flakePin(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("invalid flake.lock: %w", err)
	}
	var entry json.RawMessage = b
	for _, key := range []string{"nodes", "nixpkgs", "locked"} {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(entry, &fields); err != nil {
			return "", fmt.Errorf("invalid flake.lock: %w", err)
		}
		entry = fields[key]
		if entry == nil {
			return "", errors.New("invalid flake.lock: missing nixpkgs pin")
		}
	}
	var locked map[string]json.RawMessage
	if err := json.Unmarshal(entry, &locked); err != nil {
		return "", fmt.Errorf("invalid flake.lock: %w", err)
	}
	var rev, hash string
	if err := json.Unmarshal(locked["rev"], &rev); err != nil {
		return "", errors.New("invalid flake.lock: missing nixpkgs revision")
	}
	if err := json.Unmarshal(locked["narHash"], &hash); err != nil {
		return "", errors.New("invalid flake.lock: missing nixpkgs hash")
	}
	if !sha1Sum.MatchString(rev) || !narHash.MatchString(hash) {
		return "", errors.New("invalid flake.lock: odd nixpkgs pin")
	}
	return rev + " " + hash, nil
}

var textAttr = regexp.MustCompile(`text="([^"]*)"`)
var numericEntity = regexp.MustCompile(`&#(?:[0-9]+|[xX][0-9a-fA-F]+);?`)

// Python's html.unescape dropped invalid numeric control/noncharacter
// references, replaced out-of-range values, and decoded a reference once.
// Go's html.UnescapeString alone can also overflow on a huge numeric entity.
// Decode numeric references separately and retain the standard named entities.
func unescapeDumpText(text string) string {
	var out strings.Builder
	prev := 0
	for _, match := range numericEntity.FindAllStringIndex(text, -1) {
		out.WriteString(html.UnescapeString(text[prev:match[0]]))
		out.WriteString(numericReference(text[match[0]+2 : match[1]]))
		prev = match[1]
	}
	out.WriteString(html.UnescapeString(text[prev:]))
	return out.String()
}

func numericReference(value string) string {
	value = strings.TrimSuffix(value, ";")
	base := 10
	if value[0] == 'x' || value[0] == 'X' {
		base, value = 16, value[1:]
	}
	n, err := strconv.ParseUint(value, base, 64)
	if err != nil || n == 0 || n > utf8.MaxRune || n >= 0xd800 && n <= 0xdfff {
		return "\ufffd"
	}
	if n >= 0x80 && n <= 0x9f {
		return html.UnescapeString("&#" + strconv.FormatUint(n, 10) + ";")
	}
	if n >= 1 && n <= 8 || n == 0x0b || n >= 0x0e && n <= 0x1f || n == 0x7f ||
		n >= 0xfdd0 && n <= 0xfdef || n&0xffff >= 0xfffe {
		return ""
	}
	return string(rune(n))
}

func isWord(r rune) bool      { return r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) }
func pythonSpace(r rune) bool { return unicode.IsSpace(r) || r >= 0x1c && r <= 0x1f }

func hexCode(text string, length int) bool {
	if len(text) != length {
		return false
	}
	for _, c := range text {
		if !(c >= '0' && c <= '9' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// uiautomator can dump multiple windows or partial XML. Keep the original raw
// text-attribute scan: a six-character view wins before a run of single views.
func pairCode(dump string) string {
	var texts []string
	for _, match := range textAttr.FindAllStringSubmatchIndex(dump, -1) {
		if match[0] > 0 {
			previous, _ := utf8.DecodeLastRuneInString(dump[:match[0]])
			if isWord(previous) {
				continue
			}
		}
		text := strings.TrimFunc(unescapeDumpText(dump[match[2]:match[3]]), pythonSpace)
		if text != "" {
			texts = append(texts, text)
		}
	}
	for _, text := range texts {
		code := strings.ReplaceAll(text, " ", "")
		if hexCode(code, 6) {
			return code
		}
	}
	var run string
	for _, text := range texts {
		if !hexCode(text, 1) {
			run = ""
			continue
		}
		run += text
		if len(run) == 6 {
			return run
		}
	}
	return ""
}
