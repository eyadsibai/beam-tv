package lg

import "strings"

// Foreground reports an app ID even when an input is selected. Keep
// hardware source IDs in the journal so a return to HDMI uses SetInput.
func (s *session) ActivityInput(id string) string {
	suffix, match := strings.CutPrefix(id, "com.webos.app.hdmi")
	if !match || len(suffix) != 1 || suffix[0] < '1' || suffix[0] > '4' {
		return ""
	}
	return "HDMI_" + suffix
}

func (s *session) IsTVInput(id string) bool {
	return id == "com.webos.app.livetv" || s.ActivityInput(id) != ""
}
