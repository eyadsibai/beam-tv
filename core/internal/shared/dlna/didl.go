package dlna

import (
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/py"
)

// escape is xml.sax.saxutils.escape: &, < and >.
func escape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

// truncateUTF8 keeps a title under ~128 bytes of UTF-8: LG's player ignores longer ones.
func truncateUTF8(text string, max int) string {
	if len(text) <= max {
		return text
	}
	return py.RStrip(py.DecodeIgnore([]byte(text[:max-3]))) + "…"
}

func didlVideo(title, url, protocol, subsURL string) string {
	class := "object.item.videoItem"
	if strings.HasPrefix(protocol, "http-get:*:audio/") {
		class = "object.item.audioItem"
	}
	sub := ""
	if subsURL != "" {
		sub = `<res protocolInfo="http-get:*:text/srt:*">` + escape(subsURL) + `</res>` +
			`<sec:CaptionInfoEx sec:type="srt">` + escape(subsURL) + `</sec:CaptionInfoEx>`
	}
	return `<DIDL-Lite xmlns="urn:schemas-upnp-org:metadata-1-0/DIDL-Lite/" ` +
		`xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:upnp="urn:schemas-upnp-org:metadata-1-0/upnp/" ` +
		`xmlns:sec="http://www.sec.co.kr/">` +
		`<item id="0" parentID="-1" restricted="1"><dc:title>` + escape(truncateUTF8(title, 110)) + `</dc:title>` +
		`<upnp:class>` + class + `</upnp:class>` +
		`<res protocolInfo="` + protocol + `">` + escape(url) + `</res>` + sub + `</item></DIDL-Lite>`
}
