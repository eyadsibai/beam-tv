// Package webserve is what Beam's own HTTP servers for a TV share: a file with Range seeking
// and the DLNA headers, and errors as Python's http.server wrote them.
package webserve

import (
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// DLNAFlags are the DLNA.ORG_FLAGS the servers send: streaming, with Range seeking.
const DLNAFlags = "01700000000000000000000000000000"

var errorPage = `<!DOCTYPE HTML>
<html lang="en">
    <head>
        <meta charset="utf-8">
        <style type="text/css">
            :root {
                color-scheme: light dark;
            }
        </style>
        <title>Error response</title>
    </head>
    <body>
        <h1>Error response</h1>
        <p>Error code: %d</p>
        <p>Message: %s.</p>
        <p>Error code explanation: %d - %s.</p>
    </body>
</html>
`

var errorText = map[int][2]string{
	403: {"Forbidden", "Request forbidden -- authorization will not help"},
	404: {"Not Found", "Nothing matches the given URI"},
	410: {"Gone", "URI no longer exists and has been permanently removed"},
	416: {"Range Not Satisfiable", "Cannot satisfy request range"},
	501: {"Not Implemented", "Server does not support this operation"},
	502: {"Bad Gateway", "Invalid responses from another server/proxy"},
}

// Error answers as Python's BaseHTTPRequestHandler.send_error does.
func Error(w http.ResponseWriter, r *http.Request, code int, message string) {
	t, ok := errorText[code]
	if !ok {
		t = [2]string{http.StatusText(code), http.StatusText(code)}
	}
	if message == "" {
		message = t[0]
	}
	body := fmt.Sprintf(errorPage, code, htmlEscape(message), code, htmlEscape(t[1]))
	h := w.Header()
	h["Connection"] = []string{"close"}
	h["Content-Type"] = []string{"text/html;charset=utf-8"}
	h["Content-Length"] = []string{strconv.Itoa(len(body))}
	w.WriteHeader(code)
	if r.Method != "HEAD" {
		io.WriteString(w, body)
	}
}

func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// parseByteRange reads a Range header against a file of size bytes: "full", "partial"
// (start to end) or "invalid" (416), as tvcommon.parse_byte_range.
func parseByteRange(header string, size int64) (kind string, start, end int64) {
	rest, ok := strings.CutPrefix(header, "bytes=")
	if !ok {
		return "full", 0, size - 1
	}
	a := leadingDigits(rest)
	rest = rest[len(a):]
	if !strings.HasPrefix(rest, "-") {
		return "full", 0, size - 1
	}
	b := leadingDigits(rest[1:])
	if a == "" && b == "" {
		return "full", 0, size - 1
	}
	if size <= 0 {
		return "invalid", 0, -1
	}
	if a != "" {
		start = digits(a)
		end = size - 1
		if b != "" {
			end = digits(b)
		}
	} else {
		suffix := digits(b)
		if suffix <= 0 {
			return "invalid", 0, -1
		}
		start = max(0, size-suffix)
		end = size - 1
	}
	end = min(end, size-1)
	if start >= size || start > end {
		return "invalid", 0, -1
	}
	return "partial", start, end
}

// latin1 is a header's bytes as Python's http.server reads them (ISO-8859-1): one
// character per byte, so a UTF-8 digit like "٣" isn't a digit there.
func latin1(s string) string {
	r := make([]rune, len(s))
	for i := 0; i < len(s); i++ {
		r[i] = rune(s[i])
	}
	return string(r)
}

func leadingDigits(s string) string {
	for i, r := range s {
		if py.DigitValue(r) < 0 {
			return s[:i]
		}
	}
	return s
}

// File serves a file with Range seeking and the DLNA streaming headers, with their names in
// the case TVs expect; to a HEAD, the headers alone. subsURL is where its subtitles are, ""
// for none, and more are headers besides.
func File(w http.ResponseWriter, r *http.Request, path, mime, subsURL string, more map[string]string) {
	st, err := os.Stat(path)
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	size := st.Size()
	kind, start, end := parseByteRange(latin1(r.Header.Get("Range")), size)
	if kind == "invalid" {
		Error(w, r, 416, "")
		return
	}
	h := w.Header()
	status := 200
	if kind == "partial" {
		status = 206
		h["Content-Range"] = []string{fmt.Sprintf("bytes %d-%d/%d", start, end, size)}
	}
	length := int64(0)
	if size != 0 {
		length = end - start + 1
	}
	h["Content-Type"] = []string{mime}
	h["Accept-Ranges"] = []string{"bytes"}
	h["Content-Length"] = []string{strconv.FormatInt(length, 10)}
	h["transferMode.dlna.org"] = []string{"Streaming"}
	h["contentFeatures.dlna.org"] = []string{"DLNA.ORG_OP=01;DLNA.ORG_FLAGS=" + DLNAFlags}
	if subsURL != "" {
		h["CaptionInfo.sec"] = []string{subsURL}
	}
	for k, v := range more {
		h[k] = []string{v}
	}
	w.WriteHeader(status)
	if r.Method == "HEAD" || length == 0 {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return
	}
	io.CopyN(w, f, length)
}

// digits is a string of decimal digits as a number, saturating far beyond any file's size.
func digits(s string) int64 {
	n, err := strconv.ParseInt(py.ASCIIDigits(s), 10, 64)
	if err != nil {
		return math.MaxInt64
	}
	return n
}
