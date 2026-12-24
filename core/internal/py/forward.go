// Package py forwards to shared/textfmt, shared/jsonv and shared/weburl, where its code now
// lives, so that its importers can move over one area at a time. The last refactor PR of
// #613 (F) removes it.
package py

import (
	"io"
	"iter"
	"math/big"
	"syscall"

	"github.com/eyadsibai/rimokon/core/internal/shared/jsonv"
	"github.com/eyadsibai/rimokon/core/internal/shared/textfmt"
	"github.com/eyadsibai/rimokon/core/internal/shared/weburl"
)

// From shared/textfmt.

// See textfmt.ParseFloat.
func ParseFloat(s string) (float64, bool) { return textfmt.ParseFloat(s) }

// See textfmt.MaxIntDigits.
const MaxIntDigits = textfmt.MaxIntDigits

// See textfmt.Int.
func Int(s string) (*big.Int, bool) { return textfmt.Int(s) }

// See textfmt.OSError.
func OSError(err error) (string, bool) { return textfmt.OSError(err) }

// See textfmt.Strerror.
func Strerror(errno syscall.Errno) string { return textfmt.Strerror(errno) }

// See textfmt.Splitext.
func Splitext(p string) (string, string) { return textfmt.Splitext(p) }

// See textfmt.ExpandUser.
func ExpandUser(p string) string { return textfmt.ExpandUser(p) }

// See textfmt.PathStr.
func PathStr(p string) string { return textfmt.PathStr(p) }

// See textfmt.Suffix.
func Suffix(p string) string { return textfmt.Suffix(p) }

// See textfmt.StdinLineMax.
const StdinLineMax = textfmt.StdinLineMax

// See textfmt.StdinLine.
func StdinLine(r io.Reader, exact bool) (string, error) { return textfmt.StdinLine(r, exact) }

// See textfmt.StdinMax.
const StdinMax = textfmt.StdinMax

// See textfmt.StdinLines.
func StdinLines(r io.Reader) ([]string, error) { return textfmt.StdinLines(r) }

// See textfmt.IsSpace.
func IsSpace(r rune) bool { return textfmt.IsSpace(r) }

// See textfmt.Strip.
func Strip(s string) string { return textfmt.Strip(s) }

// See textfmt.RStrip.
func RStrip(s string) string { return textfmt.RStrip(s) }

// See textfmt.Fields.
func Fields(s string) []string { return textfmt.Fields(s) }

// See textfmt.SplitLines.
func SplitLines(s string) []string { return textfmt.SplitLines(s) }

// See textfmt.Lines.
func Lines(s string) iter.Seq[string] { return textfmt.Lines(s) }

// See textfmt.Lower.
func Lower(s string) string { return textfmt.Lower(s) }

// See textfmt.Repr.
func Repr(s string) string { return textfmt.Repr(s) }

// See textfmt.ShellQuote.
func ShellQuote(s string) string { return textfmt.ShellQuote(s) }

// See textfmt.DecodeIgnore.
func DecodeIgnore(b []byte) string { return textfmt.DecodeIgnore(b) }

// See textfmt.Head.
func Head(s string, n int) string { return textfmt.Head(s, n) }

// See textfmt.DigitValue.
func DigitValue(r rune) int { return textfmt.DigitValue(r) }

// See textfmt.IsDigits.
func IsDigits(s string) bool { return textfmt.IsDigits(s) }

// See textfmt.ASCIIDigits.
func ASCIIDigits(s string) string { return textfmt.ASCIIDigits(s) }

// See textfmt.IsWordChar.
func IsWordChar(r rune) bool { return textfmt.IsWordChar(r) }

// See textfmt.DecodeReplace.
func DecodeReplace(b []byte) string { return textfmt.DecodeReplace(b) }

// From shared/jsonv.

// See jsonv.Item.
type Item = jsonv.Item

// See jsonv.DumpsObjects.
func DumpsObjects(rows [][]jsonv.Item) string { return jsonv.DumpsObjects(rows) }

// See jsonv.DumpsString.
func DumpsString(s string) string { return jsonv.DumpsString(s) }

// See jsonv.Number.
type Number = jsonv.Number

// See jsonv.Object.
type Object = jsonv.Object

// See jsonv.NewObject.
func NewObject() *jsonv.Object { return jsonv.NewObject() }

// See jsonv.Load.
func Load(data []byte) (any, error) { return jsonv.Load(data) }

// See jsonv.LoadText.
func LoadText(data []byte) (any, error) { return jsonv.LoadText(data) }

// See jsonv.AsObject.
func AsObject(v any) *jsonv.Object { return jsonv.AsObject(v) }

// See jsonv.Truthy.
func Truthy(v any) bool { return jsonv.Truthy(v) }

// See jsonv.Str.
func Str(v any) string { return jsonv.Str(v) }

// See jsonv.Repr.
func ValueRepr(v any) string { return jsonv.Repr(v) }

// See jsonv.Dumps.
func Dumps(v any, asciiOnly bool) string { return jsonv.Dumps(v, asciiOnly) }

// See jsonv.DumpsUnicode.
func DumpsUnicode(s string) string { return jsonv.DumpsUnicode(s) }

// See jsonv.FloatRepr.
func FloatRepr(f float64) string { return jsonv.FloatRepr(f) }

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
