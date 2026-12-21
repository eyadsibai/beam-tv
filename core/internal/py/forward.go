// Package py forwards to shared/text, shared/value and shared/weburl, where its code now
// lives, so that its importers move over one area at a time (#613). It goes once none is
// left.
//
// Deprecated: use shared/text, shared/value and shared/weburl.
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

func ParseFloat(s string) (float64, bool) { return text.ParseFloat(s) }

const MaxIntDigits = text.MaxIntDigits

func Int(s string) (*big.Int, bool)       { return text.Int(s) }
func OSError(err error) (string, bool)    { return text.OSError(err) }
func Strerror(errno syscall.Errno) string { return text.Strerror(errno) }
func Splitext(p string) (string, string)  { return text.Splitext(p) }
func ExpandUser(p string) string          { return text.ExpandUser(p) }
func PathStr(p string) string             { return text.PathStr(p) }
func Suffix(p string) string              { return text.Suffix(p) }

const StdinLineMax = text.StdinLineMax

func StdinLine(r io.Reader, exact bool) (string, error) { return text.StdinLine(r, exact) }

const StdinMax = text.StdinMax

func StdinLines(r io.Reader) ([]string, error) { return text.StdinLines(r) }
func IsSpace(r rune) bool                      { return text.IsSpace(r) }
func Strip(s string) string                    { return text.Strip(s) }
func RStrip(s string) string                   { return text.RStrip(s) }
func Fields(s string) []string                 { return text.Fields(s) }
func SplitLines(s string) []string             { return text.SplitLines(s) }
func Lines(s string) iter.Seq[string]          { return text.Lines(s) }
func Lower(s string) string                    { return text.Lower(s) }
func Repr(s string) string                     { return text.Repr(s) }
func ShellQuote(s string) string               { return text.ShellQuote(s) }
func DecodeIgnore(b []byte) string             { return text.DecodeIgnore(b) }
func Head(s string, n int) string              { return text.Head(s, n) }
func DigitValue(r rune) int                    { return text.DigitValue(r) }
func IsDigits(s string) bool                   { return text.IsDigits(s) }
func ASCIIDigits(s string) string              { return text.ASCIIDigits(s) }
func IsWordChar(r rune) bool                   { return text.IsWordChar(r) }
func DecodeReplace(b []byte) string            { return text.DecodeReplace(b) }

// From shared/value.

type Item = value.Item

func DumpsObjects(rows [][]value.Item) string { return value.DumpsObjects(rows) }
func DumpsString(s string) string             { return value.DumpsString(s) }

type Number = value.Number
type Object = value.Object

func NewObject() *value.Object           { return value.NewObject() }
func Load(data []byte) (any, error)      { return value.Load(data) }
func LoadText(data []byte) (any, error)  { return value.LoadText(data) }
func AsObject(v any) *value.Object       { return value.AsObject(v) }
func Truthy(v any) bool                  { return value.Truthy(v) }
func Str(v any) string                   { return value.Str(v) }
func ValueRepr(v any) string             { return value.Repr(v) }
func Dumps(v any, asciiOnly bool) string { return value.Dumps(v, asciiOnly) }
func DumpsUnicode(s string) string       { return value.DumpsUnicode(s) }
func FloatRepr(f float64) string         { return value.FloatRepr(f) }

// From shared/weburl.

type URL = weburl.URL

func SplitURL(url string) (weburl.URL, error) { return weburl.SplitURL(url) }
func Join(base, url string) (string, error)   { return weburl.Join(base, url) }
func Quote(s string) string                   { return weburl.Quote(s) }
func QuoteSafe(s, safe string) string         { return weburl.QuoteSafe(s, safe) }
func Unquote(s string) string                 { return weburl.Unquote(s) }
func CheckNetloc(netloc string) error         { return weburl.CheckNetloc(netloc) }
