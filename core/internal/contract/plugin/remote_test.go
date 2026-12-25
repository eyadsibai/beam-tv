//go:build linux || darwin

package plugin

import (
	"regexp"
	"strings"
	"testing"

	"github.com/eyadsibai/rimokon/core/internal/contract"
)

func TestTranslation_TheRemoteWakesTheTVOnlyFromTheSwitchOrOnceOnOpening(t *testing.T) {
	// Waking on every off report would turn a switched-off TV back on and keep trying an unplugged one.
	var callers []string
	var toggle, initial bool
	for _, line := range strings.Split(appQML(t, "RemoteWindow")+appQML(t, "RemotePipe"), "\n") {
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
	tab, youtube := appQML(t, "RemoteTab"), appQML(t, "RemoteYouTube")
	contains(t, appQML(t, "RemoteWindow"), `readonly property bool searchesOnTv: svc.tvSearchesYouTube`)
	contains(t, tab, "Qt.ShiftModifier) && youtube.canSearchOnTv")
	contains(t, youtube, "readonly property bool canSearchOnTv: remote.searchesOnTv && ")
	contains(t, qmlFunction(t, youtube, "searchOnTv"), "if (!canSearchOnTv || !svc.canControlTV) return",
		`restartProc(ytTv, svc.beam(["youtube", "search", "--on-tv", "--stdin"]), q)`, "leaveTextBox()")
	equal(t, "Shift+Enter and button calls", strings.Count(tab, "youtube.searchOnTv()"), 2)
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
	contains(t, appQML(t, "RemoteYouTube"), "/wasn't sent again/.test(ytTv.outcome)", "/didn't say what's on screen/.test(ytTv.outcome)")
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
	call := regexp.MustCompile(`if \(!?run\(`)
	for _, folder := range folders() {
		t.Run(folder.name, func(t *testing.T) {
			service := folder.qml(t, "Service")
			contains(t, qmlFunction(t, service, "run"), "return false", "return true")
			names := []string{"setTvPower"}
			if folder.name == "bar" {
				names = append(names, "setScreen", "setScreenLayout", "toggleHeadless", "cancelSleep")
			}
			for _, name := range names {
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
		})
	}
}

func TestLink_TheCastSearchPlaysALink(t *testing.T) {
	remote := appQML(t, "RemoteWindow")
	box := suffix(t, appQML(t, "RemoteCastTab"), "id: videoSearch")
	contains(t, section(t, box, "onAccepted", "\n  }"), "remote.playCastLink(false)")
	contains(t, remote, `if (castLink !== "") return []`)
}

func TestLink_ALinkIsNeverSearchedForOrTyped(t *testing.T) {
	contains(t, qmlFunction(t, appQML(t, "RemoteYouTube"), "searchYouTube"), `if (remote.linkKind(q) !== "") { remote.playLinkText(`)
	contains(t, qmlFunction(t, appQML(t, "RemoteTyping"), "syncText"), `now = ""`)
	accepted := suffix(t, suffix(t, appQML(t, "RemoteTab"), "id: typeBox"), "onAccepted")
	link, search := strings.Index(accepted, "remote.typedIsLink"), strings.Index(accepted, "youtube.searchYouTube")
	if link < 0 || search < 0 || link >= search {
		t.Error("type box does not choose a pasted link before searching")
	}
}

func TestLink_AYoutubeVideoOpensTheAppAndALinkWithNoneSaysSo(t *testing.T) {
	play := qmlFunction(t, appQML(t, "RemoteWindow"), "playLinkText")
	contains(t, play, `kind === "youtubeNoVideo"`, "svc.youTubeNoVideoMessage(link)", "startYouTube(link", `svc.castInput([add ? "add" : "play"], [link])`)
}

func TestLink_AFailureStaysLongEnoughToRead(t *testing.T) {
	contains(t, lineWith(t, appQML(t, "RemoteYouTube"), "property Timer ytStatusClear"), "youtube.ytFailed ? 60000")
}

func TestLink_TheCasterOpensAYoutubeVideoInTheApp(t *testing.T) {
	contains(t, qmlFunction(t, appQML(t, "CastWindow"), "playLink"), "if (!svc.playYouTubeLink(query)) return", "if (!queryHasVideo) return")
	contains(t, appQML(t, "Service"), `command: ["beam", "tv", "youtube", "--stdin"]`)
}

func TestLink_TheCastersYoutubeRunHasItsOwnStatus(t *testing.T) {
	service := appQML(t, "Service")
	play := qmlFunction(t, service, "playYouTubeLink")
	excludes(t, play, "actionStatus", "runningLabel")
	contains(t, play, `youtubeStatus = strings.t("service.youtube.busy")`)
	proc := section(t, service, "id: youtubeProcess", "\n  }\n")
	excludes(t, proc, "actionStatus")
	contains(t, proc, "remote.yt.waking", "remote.yt.pickAccount")
	contains(t, appQML(t, "CastWindow"), "svc.youtubeStatus")
}

func TestLink_EveryNoVideoReasonHasAMessage(t *testing.T) {
	for _, lang := range []string{"en", "ar"} {
		data := folders()[1].catalog(t, lang)
		for _, reason := range []string{"playlist", "channel", "cut", "page", "other"} {
			if _, ok := data["remote.link.noVideo."+reason]; !ok {
				t.Errorf("%s: no message for %s", lang, reason)
			}
		}
	}
}
