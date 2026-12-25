package cli

const rokuHelp = `rimokon tv — Roku over its local External Control Protocol (ECP). No pairing needed.

= find: find Roku receivers
  rimokon tv find [--json]          find Roku receivers on the local network
= status: power and app or input
  rimokon tv status                 power, name, current app or input
= host: receiver address
  rimokon tv host                   print the selected receiver address
= on: turn the Roku TV on
= off: standby
  rimokon tv on | off               turn a Roku TV on or off (players stay on)
= vol: step the volume
  rimokon tv vol <up|down>          step the volume (level unavailable)
= mute
= unmute
  rimokon tv mute | unmute          toggle mute / unmute with volume steps
= play
= pause
  rimokon tv play | pause           play or pause if the media player reports its state
= ff
= rew
  rimokon tv ff | rew               fast forward or rewind
= input: list or switch TV inputs
  rimokon tv input [1-4|tuner|av]   list or select TV inputs
= apps: list installed channels
  rimokon tv apps [--json]          list installed channels
= app: launch a channel
  rimokon tv app <name|id>          launch an installed channel
= youtube: play a YouTube video
  rimokon tv youtube <url|id>       launch a YouTube video
= key: press remote keys
  rimokon tv key <KEY>...           press keys (--hold <duration> <KEY> holds one)
= type: type in a focused field
  rimokon tv type [--enter] <text>  type into the focused field (or --stdin)
= remote: terminal remote
  rimokon tv remote                 interactive terminal remote
= pipe: control from stdin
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
