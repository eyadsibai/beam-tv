// Package py forwards to shared/text, shared/value and shared/weburl, where its code now
// lives, so that its importers can move over one area at a time. The last refactor PR of
// #613 (F) removes it.
package py

import (
	"io"
	"iter"
	"math/big"
	"syscall"

	"github.com/eyadsibai/beam-tv/core/internal/shared/text"
	"github.com/eyadsibai/beam-tv/core/internal/shared/value"
	"github.com/eyadsibai/beam-tv/core/internal/shared/weburl"
)

// From shared/text.

// See text.ParseFloat.
func ParseFloat(s string) (float64, bool) { return text.ParseFloat(s) }

// See text.MaxIntDigits.
const MaxIntDigits = text.MaxIntDigits

// See text.Int.
func Int(s string) (*big.Int, bool) { return text.Int(s) }

// See text.OSError.
func OSError(err error) (string, bool) { return text.OSError(err) }

// See text.Strerror.
func Strerror(errno syscall.Errno) string { return text.Strerror(errno) }

// See text.Splitext.
func Splitext(p string) (string, string) { return text.Splitext(p) }

// See text.ExpandUser.
func ExpandUser(p string) string { return text.ExpandUser(p) }

// See text.PathStr.
func PathStr(p string) string { return text.PathStr(p) }

// See text.Suffix.
func Suffix(p string) string { return text.Suffix(p) }

// See text.StdinLineMax.
const StdinLineMax = text.StdinLineMax

// See text.StdinLine.
func StdinLine(r io.Reader, exact bool) (string, error) { return text.StdinLine(r, exact) }

// See text.StdinMax.
const StdinMax = text.StdinMax

// See text.StdinLines.
func StdinLines(r io.Reader) ([]string, error) { return text.StdinLines(r) }

// See text.IsSpace.
func IsSpace(r rune) bool { return text.IsSpace(r) }

// See text.Strip.
func Strip(s string) string { return text.Strip(s) }

// See text.RStrip.
func RStrip(s string) string { return text.RStrip(s) }

// See text.Fields.
func Fields(s string) []string { return text.Fields(s) }

// See text.SplitLines.
func SplitLines(s string) []string { return text.SplitLines(s) }

// See text.Lines.
func Lines(s string) iter.Seq[string] { return text.Lines(s) }

// See text.Lower.
func Lower(s string) string { return text.Lower(s) }

// See text.Repr.
func Repr(s string) string { return text.Repr(s) }

// See text.ShellQuote.
func ShellQuote(s string) string { return text.ShellQuote(s) }

// See text.DecodeIgnore.
func DecodeIgnore(b []byte) string { return text.DecodeIgnore(b) }

// See text.Head.
func Head(s string, n int) string { return text.Head(s, n) }

// See text.DigitValue.
func DigitValue(r rune) int { return text.DigitValue(r) }

// See text.IsDigits.
func IsDigits(s string) bool { return text.IsDigits(s) }

// See text.ASCIIDigits.
func ASCIIDigits(s string) string { return text.ASCIIDigits(s) }

// See text.IsWordChar.
func IsWordChar(r rune) bool { return text.IsWordChar(r) }

// See text.DecodeReplace.
func DecodeReplace(b []byte) string { return text.DecodeReplace(b) }

// From shared/value.

// See value.Item.
type Item = value.Item

// See value.DumpsObjects.
func DumpsObjects(rows [][]value.Item) string { return value.DumpsObjects(rows) }

// See value.DumpsString.
func DumpsString(s string) string { return value.DumpsString(s) }

// See value.Number.
type Number = value.Number

// See value.Object.
type Object = value.Object

// See value.NewObject.
func NewObject() *value.Object { return value.NewObject() }

// See value.Load.
func Load(data []byte) (any, error) { return value.Load(data) }

// See value.LoadText.
func LoadText(data []byte) (any, error) { return value.LoadText(data) }

// See value.AsObject.
func AsObject(v any) *value.Object { return value.AsObject(v) }

// See value.Truthy.
func Truthy(v any) bool { return value.Truthy(v) }

// See value.Str.
func Str(v any) string { return value.Str(v) }

// See value.Repr.
func ValueRepr(v any) string { return value.Repr(v) }

// See value.Dumps.
func Dumps(v any, asciiOnly bool) string { return value.Dumps(v, asciiOnly) }

// See value.DumpsUnicode.
func DumpsUnicode(s string) string { return value.DumpsUnicode(s) }

// See value.FloatRepr.
func FloatRepr(f float64) string { return value.FloatRepr(f) }

// From shared/weburl.

// See weburl.URL.
type URL = weburl.URL

// See weburl.SplitURL.
func SplitURL(url string) (weburl.URL, error) { return weburl.SplitURL(url) }

// See weburl.Join.
func Join(base, url string) (string, error) { return weburl.Join(base, url) }

// See weburl.Quote.
func Quote(s string) string { return weburl.Quote(s) }

// See weburl.QuoteSafe.
func QuoteSafe(s, safe string) string { return weburl.QuoteSafe(s, safe) }

// See weburl.Unquote.
func Unquote(s string) string { return weburl.Unquote(s) }

// See weburl.CheckNetloc.
func CheckNetloc(netloc string) error { return weburl.CheckNetloc(netloc) }
