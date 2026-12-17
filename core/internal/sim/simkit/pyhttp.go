//go:build linux || darwin

package simkit

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/eyadsibai/beam-tv/core/internal/py"
)

// What a simulator whose Python one was http.server (not aiohttp) needs, to answer as it did.

// Latin1 is b read as ISO-8859-1, a character a byte: how http.server read a request line,
// and http.client a header.
func Latin1(b string) string {
	r := make([]rune, len(b))
	for i := range len(b) {
		r[i] = rune(b[i])
	}
	return string(r)
}

// XMLQuoteAttr is xml.sax.saxutils.quoteattr: escaped, quoted with " unless it has one and
// no '.
func XMLQuoteAttr(s string) string {
	s = strings.NewReplacer("&", "&amp;", ">", "&gt;", "<", "&lt;", "\n", "&#10;", "\r", "&#13;", "\t", "&#9;").Replace(s)
	if strings.Contains(s, `"`) {
		if strings.Contains(s, "'") {
			return `"` + strings.ReplaceAll(s, `"`, "&quot;") + `"`
		}
		return "'" + s + "'"
	}
	return `"` + s + `"`
}

// ParseQSL is dict(urllib.parse.parse_qsl(query)): pairs split at &, + a space, %XX decoded,
// and a pair with no = or an empty value left out; a name given twice has its last value.
func ParseQSL(query string) map[string]string {
	q := map[string]string{}
	for _, pair := range strings.Split(query, "&") {
		name, value, ok := strings.Cut(pair, "=")
		if !ok || value == "" {
			continue
		}
		q[py.Unquote(strings.ReplaceAll(name, "+", " "))] = py.Unquote(strings.ReplaceAll(value, "+", " "))
	}
	return q
}

// Unsupported is http.server's 501 for a method it has no handler for, as Python 3.14 writes
// it: the reason is its own, and it hangs up. A HEAD gets the headers alone.
func Unsupported(w http.ResponseWriter, method, server string) {
	conn, brw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	defer conn.Close()
	message := "Unsupported method (" + py.Repr(method) + ")"
	body := fmt.Sprintf(errorPage, 501, EscapeXML(message), 501, "Server does not support this operation")
	fmt.Fprintf(brw, "HTTP/1.1 501 %s\r\nServer: %s\r\nConnection: close\r\nContent-Type: text/html;charset=utf-8\r\n"+
		"Content-Length: %d\r\n\r\n", message, server, len(body))
	if method != "HEAD" {
		brw.WriteString(body)
	}
	brw.Flush()
}

// errorPage is http.server's, as Python 3.14 has it.
const errorPage = `<!DOCTYPE HTML>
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
