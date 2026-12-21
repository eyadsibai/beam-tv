//go:build linux || darwin

package plugin

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/beam-tv/core/internal/contract"
)

func TestTranslation_TheRemoteWakesTheTVOnlyFromTheSwitchOrOnceOnOpening(t *testing.T) {
	// Waking on every off report would turn a switched-off TV back on and keep trying an unplugged one.
	var callers []string
	var toggle, initial bool
	for _, line := range strings.Split(qml(t, "RemoteWindow"), "\n") {
		if strings.Contains(line, "wakeTv()") && !strings.Contains(line, "function wakeTv") {
			callers = append(callers, strings.TrimSpace(line))
			toggle = toggle || strings.Contains(line, "function togglePower")
			initial = initial || strings.Contains(line, "needed && !waking")
		}
	}
	if len(callers) != 2 || !toggle || !initial {
		t.Errorf("unexpected wake callers: %v", callers)
	}
}

func TestTranslation_SearchOnTheTVSendsTheSearchOnStdinForAnLGTVOnly(t *testing.T) {
	remote := qml(t, "RemoteWindow")
	contains(t, remote, `readonly property bool searchesOnTv: svc.tv.backend === "lg"`,
		"readonly property bool canSearchOnTv: searchesOnTv && ", "Qt.ShiftModifier) && win.canSearchOnTv")
	contains(t, qmlFunction(t, remote, "searchOnTv"), "if (!canSearchOnTv) return",
		`restartProc(ytTv, ["beam", "youtube", "search", "--on-tv", "--stdin"], q)`, "leaveTextBox()")
	equal(t, "Shift+Enter and button calls", strings.Count(remote, "win.searchOnTv()"), 2)
}

func TestTranslation_SearchOnTheTVShowsHowItWent(t *testing.T) {
	goSource := read(t, contract.Repo("core", "internal", "drivers", "lg", "youtube.go"))
	lines := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^\t(ytShown|ytLeft|ytUnsure) += "([^"]*)"`).FindAllStringSubmatch(goSource, -1) {
		lines[m[1]] = m[2]
	}
	if len(lines) != 3 {
		t.Fatal("missing the YouTube outcome strings")
	}
	contains(t, lines["ytLeft"], "wasn't sent again")
	contains(t, lines["ytUnsure"], "didn't say what's on screen")
	excludes(t, lines["ytShown"], "wasn't sent again", "didn't say what's on screen")
	contains(t, qml(t, "RemoteWindow"), "/wasn't sent again/.test(ytTv.outcome)", "/didn't say what's on screen/.test(ytTv.outcome)")
	for _, path := range []string{"macos/Sources/Beam/RemoteSession.swift", "core/internal/web/actions.go"} {
		contains(t, read(t, contract.Repo(path)), "wasn't sent again", "didn't say what's on screen")
	}
}

func TestTranslation_ToggleHeadlessDecidesBeforeChangingState(t *testing.T) {
	body := qmlFunction(t, qml(t, "Service"), "toggleHeadless")
	after := suffix(t, body, "_screenActive =")
	excludes(t, strings.ReplaceAll(after, "_screenActive", ""), "screenActive ?")
}

func TestTranslation_TheTVsTitleCarriesNoMarkup(t *testing.T) {
	contains(t, lineWith(t, qml(t, "Service"), "property string nowTitle"), `.replace(/</g, "‹").replace(/>/g, "›")`)
}

func TestTranslation_OptimisticStateWaitsForTheActionToStart(t *testing.T) {
	service := qml(t, "Service")
	contains(t, qmlFunction(t, service, "run"), "return false", "return true")
	call := regexp.MustCompile(`if \(!?run\(`)
	for _, name := range []string{"setTvPower", "setScreen", "setScreenLayout", "toggleHeadless", "cancelSleep"} {
		t.Run(name, func(t *testing.T) {
			body := qmlFunction(t, service, name)
			at := call.FindStringIndex(body)
			if at == nil {
				t.Fatal("run() must be checked")
			}
			for _, state := range []string{"_screenActive =", "_tvPower =", "sleepEnd =", "Settle.restart()"} {
				if i := strings.Index(body, state); i >= 0 && i <= at[0] {
					t.Errorf("%s changes before run() is checked", state)
				}
			}
		})
	}
}

func TestLink_TheCastSearchPlaysALink(t *testing.T) {
	remote := qml(t, "RemoteWindow")
	box := suffix(t, remote, "id: videoSearch")
	contains(t, section(t, box, "onAccepted", "\n          }"), "win.playCastLink(false)")
	contains(t, remote, `if (castLink !== "") return []`)
}

func TestLink_ALinkIsNeverSearchedForOrTyped(t *testing.T) {
	remote := qml(t, "RemoteWindow")
	contains(t, qmlFunction(t, remote, "searchYouTube"), `if (linkKind(q) !== "") { playLinkText(`)
	contains(t, qmlFunction(t, remote, "syncText"), `now = ""`)
	accepted := suffix(t, suffix(t, remote, "id: typeBox"), "onAccepted")
	link, search := strings.Index(accepted, "win.typedIsLink"), strings.Index(accepted, "win.searchYouTube")
	if link < 0 || search < 0 || link >= search {
		t.Error("type box does not choose a pasted link before searching")
	}
}

func TestLink_AYoutubeVideoOpensTheAppAndALinkWithNoneSaysSo(t *testing.T) {
	play := qmlFunction(t, qml(t, "RemoteWindow"), "playLinkText")
	contains(t, play, `kind === "youtubeNoVideo"`, "svc.youTubeNoVideoMessage(link)", "startYouTube(link", `svc.castInput([add ? "add" : "play"], [link])`)
}

func TestLink_AFailureStaysLongEnoughToRead(t *testing.T) {
	contains(t, lineWith(t, qml(t, "RemoteWindow"), "id: ytStatusClear"), "win.ytFailed ? 60000")
}

func TestLink_TheCasterOpensAYoutubeVideoInTheApp(t *testing.T) {
	contains(t, qmlFunction(t, qml(t, "CastWindow"), "playLink"), "if (!svc.playYouTubeLink(query)) return", "if (!queryHasVideo) return")
	contains(t, qml(t, "Service"), `command: ["beam", "tv", "youtube", "--stdin"]`)
}

func TestLink_TheCastersYoutubeRunHasItsOwnStatus(t *testing.T) {
	service := qml(t, "Service")
	play := qmlFunction(t, service, "playYouTubeLink")
	excludes(t, play, "actionStatus", "runningLabel")
	contains(t, play, `youtubeStatus = strings.t("service.youtube.busy")`)
	proc := section(t, service, "id: youtubeProcess", "\n  }\n")
	excludes(t, proc, "actionStatus")
	contains(t, proc, "remote.yt.waking", "remote.yt.pickAccount")
	contains(t, qml(t, "CastWindow"), "svc.youtubeStatus")
}

func TestLink_EveryNoVideoReasonHasAMessage(t *testing.T) {
	for _, lang := range []string{"en", "ar"} {
		data := catalog(t, lang)
		for _, reason := range []string{"playlist", "channel", "cut", "page", "other"} {
			if _, ok := data["remote.link.noVideo."+reason]; !ok {
				t.Errorf("%s: no message for %s", lang, reason)
			}
		}
	}
}

// The pipe's volume line is the TV's own (#617): it updates the TV's level and mute in the
// service, never a linked speaker's, a level being set, or a mute on its way. What the bar
// and the remote show stays the speaker's while one is linked.
func TestVolume_ThePipesVolumeLineIsTheTVsOnly(t *testing.T) {
	contains(t, lineWith(t, qml(t, "RemoteWindow"), "m.volume"), "if (m.volume !== undefined) svc.applyTvVolume(m.volume, m.muted === true)")
	service := qml(t, "Service")
	body := qmlFunction(t, service, "applyTvVolume")
	contains(t, body, "tv = Object.assign({}, tv, ", "if (!volumeProcess.running) change.muted = isMuted")
	excludes(t, body, "sonos", "_volume", "_pending", "volumeDebounce")
	contains(t, service, "readonly property bool muted: hasSonos ? sonosMuted : tv.muted === true",
		"readonly property var _reportedVolume: hasSonos ? sonos.volume : tv.volume",
		"readonly property int volume: _volume >= 0 ? _volume : ")
}
