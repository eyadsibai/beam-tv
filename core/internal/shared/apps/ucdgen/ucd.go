// Package ucdgen reads pinned Unicode Character Database files for the
// development-only app-name casefold generator.
package ucdgen

import (
	"bufio"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type runeRange struct {
	start, end rune
}

type categoryRange struct {
	runeRange
	category string
}

type oracleRange struct {
	Start    rune    `json:"start"`
	End      rune    `json:"end"`
	Category string  `json:"category"`
	Answer   *string `json:"answer"`
}

type normOracle struct {
	Source  string        `json:"source"`
	Unicode string        `json:"unicode"`
	Count   int           `json:"count"`
	Ranges  []oracleRange `json:"ranges"`
}

func codePoint(text string) (rune, error) {
	n, err := strconv.ParseUint(text, 16, 32)
	if err != nil || n > utf8.MaxRune {
		return 0, fmt.Errorf("invalid code point %q", text)
	}
	return rune(n), nil
}

func readLines(in io.Reader, visit func(string) error) error {
	scanner := bufio.NewScanner(in)
	for line := 1; scanner.Scan(); line++ {
		text, _, _ := strings.Cut(scanner.Text(), "#")
		if text = strings.TrimSpace(text); text == "" {
			continue
		}
		if err := visit(text); err != nil {
			return fmt.Errorf("line %d: %w", line, err)
		}
	}
	return scanner.Err()
}

// Default full case folding uses the common (C) and full (F) mappings.
// Simple (S) and Turkic-specific (T) mappings do not enter this table.
func parseCaseFolding(in io.Reader) (map[rune]string, error) {
	fold := map[rune]string{}
	err := readLines(in, func(line string) error {
		fields := strings.Split(line, ";")
		if len(fields) != 4 || strings.TrimSpace(fields[3]) != "" {
			return fmt.Errorf("invalid CaseFolding record")
		}
		switch strings.TrimSpace(fields[1]) {
		case "S", "T":
			return nil
		case "C", "F":
		default:
			return fmt.Errorf("unknown casefold status %q", fields[1])
		}
		cp, err := codePoint(strings.TrimSpace(fields[0]))
		if err != nil || !utf8.ValidRune(cp) {
			return fmt.Errorf("invalid casefold source %q", fields[0])
		}
		var result strings.Builder
		for _, value := range strings.Fields(fields[2]) {
			r, err := codePoint(value)
			if err != nil || !utf8.ValidRune(r) {
				return fmt.Errorf("invalid casefold target %q", value)
			}
			result.WriteRune(r)
		}
		if result.Len() == 0 {
			return fmt.Errorf("empty casefold for %U", cp)
		}
		if _, exists := fold[cp]; exists {
			return fmt.Errorf("duplicate default casefold for %U", cp)
		}
		fold[cp] = result.String()
		return nil
	})
	return fold, err
}

func validCategory(category string) bool {
	switch category {
	case "Lu", "Ll", "Lt", "Lm", "Lo", "Mn", "Mc", "Me", "Nd", "Nl", "No",
		"Pc", "Pd", "Ps", "Pe", "Pi", "Pf", "Po", "Sm", "Sc", "Sk", "So",
		"Zs", "Zl", "Zp", "Cc", "Cf", "Cs", "Co", "Cn":
		return true
	}
	return false
}

// UnicodeData records some blocks with paired First and Last records. Keep
// their whole range, including every assigned code point between the markers.
func parseUnicodeData(in io.Reader) ([]categoryRange, error) {
	var ranges []categoryRange
	var pending categoryRange
	var pendingName string
	previous := rune(-1)
	err := readLines(in, func(line string) error {
		fields := strings.Split(line, ";")
		if len(fields) != 15 || !validCategory(fields[2]) {
			return fmt.Errorf("invalid UnicodeData record")
		}
		cp, err := codePoint(fields[0])
		if err != nil {
			return err
		}
		if cp <= previous {
			return fmt.Errorf("unordered code point %U", cp)
		}
		previous = cp
		name, category := fields[1], fields[2]
		switch {
		case strings.HasSuffix(name, ", First>"):
			if pendingName != "" {
				return fmt.Errorf("unclosed range %q", pendingName)
			}
			pendingName = strings.TrimSuffix(name, ", First>")
			pending = categoryRange{runeRange{cp, cp}, category}
		case strings.HasSuffix(name, ", Last>"):
			if pendingName == "" || strings.TrimSuffix(name, ", Last>") != pendingName || category != pending.category {
				return fmt.Errorf("unmatched range end %q", name)
			}
			pending.end = cp
			ranges = append(ranges, pending)
			pendingName = ""
		default:
			if pendingName != "" {
				return fmt.Errorf("unclosed range %q", pendingName)
			}
			ranges = append(ranges, categoryRange{runeRange{cp, cp}, category})
		}
		return nil
	})
	if err == nil && pendingName != "" {
		err = fmt.Errorf("unclosed range %q", pendingName)
	}
	return ranges, err
}

func categoryAt(ranges []categoryRange, cp rune) string {
	i := sort.Search(len(ranges), func(i int) bool { return ranges[i].end >= cp })
	if i < len(ranges) && ranges[i].start <= cp {
		return ranges[i].category
	}
	return ""
}

// Python's isdecimal, isdigit and isnumeric together cover the non-None
// Numeric_Type property, including numeric values recorded in Unihan.
func parseNumericType(in io.Reader) ([]runeRange, error) {
	var ranges []runeRange
	err := readLines(in, func(line string) error {
		fields := strings.Split(line, ";")
		if len(fields) != 2 {
			return fmt.Errorf("invalid DerivedNumericType record")
		}
		switch strings.TrimSpace(fields[1]) {
		case "Decimal", "Digit", "Numeric":
		default:
			return fmt.Errorf("unknown Numeric_Type %q", fields[1])
		}
		first, last, hasRange := strings.Cut(strings.TrimSpace(fields[0]), "..")
		start, err := codePoint(first)
		if err != nil {
			return err
		}
		end := start
		if hasRange {
			end, err = codePoint(last)
			if err != nil {
				return err
			}
		}
		if end < start {
			return fmt.Errorf("reversed numeric range %U..%U", start, end)
		}
		ranges = append(ranges, runeRange{start, end})
		return nil
	})
	if err != nil {
		return nil, err
	}
	// The UCD lists ranges by property, not by code point.
	sort.Slice(ranges, func(i, j int) bool { return ranges[i].start < ranges[j].start })
	for i := 1; i < len(ranges); i++ {
		if ranges[i].start <= ranges[i-1].end {
			return nil, fmt.Errorf("overlapping numeric ranges at %U", ranges[i].start)
		}
	}
	return ranges, nil
}

func numericAt(ranges []runeRange, cp rune) bool {
	i := sort.Search(len(ranges), func(i int) bool { return ranges[i].end >= cp })
	return i < len(ranges) && ranges[i].start <= cp
}

func sameAnswer(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

// Derive answers solely from UCD data, without calling apps.Norm or Go's
// Unicode classification tables. A null answer denotes the input rune itself.
func makeOracle(fold map[rune]string, categories []categoryRange, numeric []runeRange) normOracle {
	out := normOracle{Source: "Unicode Character Database", Unicode: unicodeVersion}
	for _, span := range categories {
		switch span.category {
		case "Cs", "Co", "Cn":
			continue
		}
		for cp := span.start; cp <= span.end; cp++ {
			folded, ok := fold[cp]
			if !ok {
				folded = string(cp)
			}
			var result strings.Builder
			for _, r := range folded {
				if r == '+' || strings.HasPrefix(categoryAt(categories, r), "L") || numericAt(numeric, r) {
					result.WriteRune(r)
				}
			}
			var answer *string
			if value := result.String(); value != string(cp) {
				answer = &value
			}
			out.Count++
			if n := len(out.Ranges); n > 0 {
				last := &out.Ranges[n-1]
				if last.End+1 == cp && last.Category == span.category && sameAnswer(last.Answer, answer) {
					last.End = cp
					continue
				}
			}
			out.Ranges = append(out.Ranges, oracleRange{cp, cp, span.category, answer})
		}
	}
	return out
}
