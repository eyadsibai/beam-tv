package cli

const rokuHelp = `rimokon tv — Roku over its local External Control Protocol (ECP). No pairing needed.

  rimokon tv find [--json]          find Roku receivers on the local network
  rimokon tv status                 power, name, current app or input
  rimokon tv host                   print the selected receiver address
  rimokon tv on | off               turn a Roku TV on or off (players stay on)
  rimokon tv vol <up|down>          step the volume (level unavailable)
  rimokon tv mute | unmute          toggle mute / unmute with volume steps
  rimokon tv play | pause           play or pause if the media player reports its state
  rimokon tv ff | rew               fast forward or rewind
  rimokon tv input [1-4|tuner|av]   list or select TV inputs
  rimokon tv apps [--json]          list installed channels
  rimokon tv app <name|id>          launch an installed channel
  rimokon tv youtube <url|id>       launch a YouTube video
  rimokon tv key <KEY>...           press keys (--hold <duration> <KEY> holds one)
  rimokon tv type [--enter] <text>  type into the focused field (or --stdin)
  rimokon tv remote                 interactive terminal remote
  rimokon tv pipe                   stdin: key NAME, text TEXT, del [N], enter, wake

Enable Settings > System > Advanced system settings > Control by mobile apps on the Roku.
Roku does not support Rimokon's DLNA casting. ROKUTV_HOST overrides the address and the
TV table's api_port sets ECP's port (8060 by default).
`

func parseRoku(words []string) (op, []string) {
	if len(words) > 0 {
		switch words[0] {
		case "find":
			return opToolCommand, words
		case "status":
			return opToolStatus, words[1:]
		case "host":
			return opTVHost, words[1:]
		}
	}
	return parseTV(words)
}
