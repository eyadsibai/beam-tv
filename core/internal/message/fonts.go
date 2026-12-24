package message

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"unicode"
)

const (
	latinPS      = "RoundedMplus1c-ExtraBold"
	arabicPS     = "BalooBhaijaan2-ExtraBold"
	maxFontBytes = 32 << 20
)

type fontFace struct {
	name       string
	postscript string
	source     string
	index      int
}

type fontSet struct {
	primary fontFace
	arabic  *fontFace
}

func prepareFonts(ctx context.Context, dir, choice string) (fontSet, error) {
	if err := ctx.Err(); err != nil {
		return fontSet{}, err
	}
	fonts := filepath.Join(dir, "fonts")
	if err := os.Mkdir(fonts, 0700); err != nil {
		return fontSet{}, errors.New("could not prepare message fonts")
	}
	if choice != "" && choice != "rounded" {
		return prepareCustomFont(ctx, fonts, choice)
	}
	primary := fontFace{name: latinFont, postscript: latinPS}
	arabic := fontFace{name: arabicFont, postscript: arabicPS}
	for _, face := range []fontFace{primary, arabic} {
		name := face.postscript + ".ttf"
		data, err := bundled.ReadFile("fonts/" + name)
		if err != nil {
			return fontSet{}, errors.New("bundled message font is unavailable")
		}
		if err := os.WriteFile(filepath.Join(fonts, name), data, 0600); err != nil {
			return fontSet{}, errors.New("could not prepare message fonts")
		}
	}
	return fontSet{primary: primary, arabic: &arabic}, nil
}

func safeFaceName(s string) bool {
	return s != "" && len(s) <= 256 && !strings.ContainsFunc(s, func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || strings.ContainsRune(" ._+-()'", r))
	})
}

// fontconfig's exact metadata identifies the face rather than accepting its
// automatic fallback for a misspelled or absent installed font.
func installedFont(ctx context.Context, choice string) (fontFace, string, error) {
	if _, err := exec.LookPath("fc-match"); err != nil {
		return fontFace{}, "", errors.New("installed font names need fontconfig (fc-match)")
	}
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, "fc-match", "--format", "%{family}\n%{fullname}\n%{postscriptname}\n%{file}\n%{index}\n", "--", choice)
	cmd.Stdout = &boundedLog{dst: &out, left: 4096}
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fontFace{}, "", ctx.Err()
		}
		return fontFace{}, "", errors.New("could not identify the requested font")
	}
	fields := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	if len(fields) != 5 || !safeFaceName(fields[1]) || !safeFaceName(fields[2]) {
		return fontFace{}, "", errors.New("could not identify the installed font face")
	}
	index, err := strconv.Atoi(fields[4])
	if err != nil || index < 0 || index > 65535 {
		return fontFace{}, "", errors.New("choose a font face with a fixed style")
	}
	return fontFace{name: fields[1], postscript: fields[2], source: fields[3], index: index}, fields[0], nil
}

func fontFile(choice string) bool {
	ext := strings.ToLower(filepath.Ext(choice))
	return strings.ContainsRune(choice, os.PathSeparator) || ext == ".ttf" || ext == ".otf" || ext == ".ttc"
}

func prepareCustomFont(ctx context.Context, fonts, choice string) (fontSet, error) {
	source := choice
	var named fontFace
	if !fontFile(choice) {
		if !safeFaceName(choice) {
			return fontSet{}, errors.New("invalid font name")
		}
		var families string
		var err error
		named, families, err = installedFont(ctx, choice)
		if err != nil {
			return fontSet{}, err
		}
		exact := strings.EqualFold(choice, named.name) || strings.EqualFold(choice, named.postscript)
		for _, family := range strings.Split(families, ",") {
			exact = exact || strings.EqualFold(choice, family)
		}
		if !exact {
			return fontSet{}, errors.New("the requested installed font was not found")
		}
		source = named.source
	}
	ext := strings.ToLower(filepath.Ext(source))
	if ext != ".ttf" && ext != ".otf" && ext != ".ttc" {
		return fontSet{}, errors.New("choose a .ttf, .otf or .ttc font file")
	}
	// Open nonblocking, then inspect the actual descriptor. This avoids
	// waiting for a pipe or allocating an unbounded read if the file changes.
	input, err := os.OpenFile(source, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fontSet{}, errors.New("font file is unavailable")
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFontBytes {
		return fontSet{}, errors.New("font file is not regular or too large (32 MiB maximum)")
	}
	// Copy to a fixed private name. User paths never become filter strings,
	// and scanning this copy means libass sees the same bytes.
	data, err := io.ReadAll(io.LimitReader(input, maxFontBytes+1))
	if err != nil || len(data) > maxFontBytes {
		return fontSet{}, errors.New("could not read the font file")
	}
	copied := filepath.Join(fonts, "custom"+ext)
	if err := os.WriteFile(copied, data, 0600); err != nil {
		return fontSet{}, errors.New("could not prepare the message font")
	}
	face, err := fontName(data, named.index)
	if err != nil {
		return fontSet{}, err
	}
	if named.name != "" && (named.name != face.name || named.postscript != face.postscript) {
		return fontSet{}, errors.New("could not identify the same installed font")
	}
	return fontSet{primary: face}, nil
}

// Only accept the selected primary face from the private font directory.
// System fallback for otherwise unsupported glyphs is still available.
func selectedFace(trace string, face fontFace) bool {
	prefix := "fontselect: (" + face.name + ", "
	for _, line := range strings.Split(trace, "\n") {
		if !strings.Contains(line, prefix) {
			continue
		}
		// In-memory loaded fonts are reported by PostScript name. This is
		// distinguishable from a system file path with an identical face.
		return strings.HasSuffix(line, " -> "+face.postscript+", "+strconv.Itoa(face.index)+", "+face.postscript)
	}
	return false
}
