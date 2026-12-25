// Package tvpages makes the website's page for each kind of TV (site/tv), from what the kind
// registers of itself (device.Kind) and the words here. Only tests use it: they hold the pages, the
// website's table and the README's to one another. RIMOKON_GOLDEN=write go test ./internal/tvpages
// writes the pages again.
package tvpages

import (
	"bytes"
	_ "embed"
	"fmt"
	"html"
	"html/template"
	"regexp"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/device"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/androidtv" // each registers its kind
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/cec"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/chromecast"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/dlnatv"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/lg"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/roku"
	_ "github.com/eyadsibai/rimokon/core/internal/drivers/samsung"
)

// Answer is whether a kind of TV can do something. The website's table marks it with these letters too.
type Answer string

const (
	Yes    Answer = "y"
	Partly Answer = "p"
	No     Answer = "n"
)

func (a Answer) Word() string { return map[Answer]string{Yes: "Yes", Partly: "Partly", No: "No"}[a] }

func when(is bool) Answer {
	if is {
		return Yes
	}
	return No
}

// say is what's said of a feature: the command that does it, if one does, and the words.
type say struct{ Run, Text string }

// feature is a key on the page.
type feature struct {
	id, name, icon string
	of             func(device.Kind) Answer
	can, cant      say
}

// The keys, in rows of four. What a kind registers decides; "partly" for one TV of a kind, or for
// one more thing to switch on, is in its own words (page.says).
var features = []feature{
	{"power", "On and off", "power", func(k device.Kind) Answer { return when(k.Remote) },
		say{"rimokon on", "Turn it on, and off with `rimokon off`. `rimokon off --in 45m` is a sleep timer."}, say{Text: "Turn it on or off."}},
	{"volume", "Volume", "sound", func(k device.Kind) Answer {
		if k.NoLevel || k.GenericRenderer {
			return Partly
		}
		return Yes
	}, say{"rimokon vol 20", "Set the volume, or step it with `rimokon vol up`. `rimokon mute` mutes it."}, say{}},
	{"keys", "Arrows and OK", "arrows", func(k device.Kind) Answer { return when(k.Remote) },
		say{"rimokon remote", "A remote in the terminal: arrows, OK, Back, Home and volume."}, say{Text: "Press its remote's keys, such as the arrows."}},
	{"apps", "Open apps", "apps", func(k device.Kind) Answer { return when(k.OpensApps) },
		say{"rimokon app netflix", "Open an app by its name."}, say{Text: "Open apps."}},
	{"type", "Typing", "type", func(k device.Kind) Answer { return when(k.TypesText) },
		say{"rimokon type 'the big race'", "Type into a search box that's open on the TV."}, say{Text: "Type into the TV's search boxes."}},
	{"youtube", "YouTube", "play", func(k device.Kind) Answer { return when(k.YouTube) },
		say{"rimokon youtube LINK", "Play a YouTube video in the TV's own YouTube app."}, say{Text: "Open a video in the TV's own YouTube app."}},
	{"cast", "Casting", "cast", func(k device.Kind) Answer { return when(k.Casts()) },
		say{"rimokon cast movie.mkv", "Play files, folders and web links, with subtitles. What the TV can't play is converted."}, say{Text: "Play your files or web links on it."}},
	{"window", "Linux remote", "window", func(k device.Kind) Answer { return when(k.QuickPipe) },
		say{"rimokon remote --window", "The remote in a window, on Linux with Quickshell."}, say{Text: "Use the remote window on Linux."}},
	{"shot", "Screenshots", "shot", func(k device.Kind) Answer { return when(k.DevMode || k.NetworkDebugging) }, // the test asks the drivers
		say{"rimokon shot", "Save a picture of what's on the TV. Protected video shows black. `rimokon peek` follows the screen in a window, with `mpv`."}, say{Text: "Show the TV's screen on your computer."}},
	{"playing", "What’s playing", "playing", func(k device.Kind) Answer {
		if k.YouTubeSearch {
			return Partly
		}
		return when(k.NetworkDebugging)
	}, say{"rimokon tv playing", "See what plays and where it is, and jump in it with `rimokon tv seek`."}, say{Text: "Say what's playing in the TV's own apps."}},
	{"message", "Messages", "message", func(k device.Kind) Answer { return when(k.Messages) },
		say{"rimokon notify 'Dinner is ready'", "Show a message on the TV for a moment. `rimokon alert` shows one with an OK button."}, say{Text: "Show a short message over what's on."}},
	{"screen", "Second screen", "screen", func(k device.Kind) Answer { return when(k.Moonlight != "") },
		say{"rimokon screen extend", "Use the TV as a wireless screen, from Linux with Hyprland. [The setup](docs:wireless-screen.md)"}, say{Text: "Be a wireless screen for your computer."}},
}

// page is what's said of one kind.
type page struct {
	Kind, Name string // Name is what the page and its links call it
	Title      string
	About      string // for search results
	Works      string // which models do, and which don't
	Tested     string
	Switch     []say // Run is the setting's name, or the thing's
	Pair       []string
	Paired     string // what to know after that
	says       map[string]say
	also       []say  // what only this kind does
	some       string // the feature that only some TVs of the kind have
	Limits     []string
	Problems   []say // Run is the problem
}

const (
	sameNetwork = "Turn the TV on, and connect it to the same network as your computer. A guest network won't do."
	runSetup    = "Run `rimokon setup` and choose the TV from its list. If it isn't there, give its address: `rimokon setup <address>`."
	tryIt       = "Run `rimokon status` to see that it answers."
)

var firewall = say{"A cast doesn't start", "The TV fetches the video from your computer, so the firewall has to let it in. `rimokon doctor` says whether it does, and `rimokon firewall` opens ufw for the TV's address."}

var pages = []page{
	{Kind: "lg", Name: "LG",
		Title:  "LG TV: control it from Linux or a Mac",
		About:  "What Rimokon does with an LG webOS TV from Linux or a Mac: which models, what to switch on, how to pair it, and what to do when it doesn't answer.",
		Works:  "LG TVs with webOS, from 2014 or newer. An LG without webOS gets no remote, but it may still take casts, like [other TVs with DLNA](page:dlna).",
		Tested: "This is the kind Rimokon is developed on, and it's tested on a real LG TV.",
		Switch: []say{
			{"LG Connect Apps, or Mobile TV On", "In the TV's network settings. It lets a computer or phone on your network control the TV, and pairing needs it."},
			{"Turn on via Wi-Fi", "In General > Devices > TV Management, or under Mobile TV On. Rimokon needs it to turn the TV on."}},
		Pair:   []string{sameNetwork, runSetup, "The TV asks whether to allow this computer. Choose Yes within 2 minutes.", tryIt},
		Paired: "Rimokon keeps the TV's key on your computer, so the TV asks only once.",
		says: map[string]say{
			"keys":    {"rimokon remote", "A remote in the terminal: arrows, OK, Back, Home, volume, and the TV's pointer."},
			"window":  {"rimokon remote --window", "The remote in a window, on Linux with Quickshell. Its touchpad moves the TV's pointer."},
			"playing": {"rimokon remote --window", "For YouTube only: the remote window shows where the video is, and jumps in it."},
			"screen":  {"rimokon screen extend", "Use the TV as a wireless screen, from Linux with Hyprland. Moonlight goes on the TV through LG's Developer Mode. [The setup](docs:wireless-screen.md)"}},
		also: []say{
			{"rimokon youtube search --on-tv 'nature'", "Show a YouTube search on the TV, to pick from with the arrows."},
			{"rimokon gridtype 'arrival'", "Type on the letter grids that Plex, Prime Video and Shahid have of their own."},
			{"rimokon tv screen off", "Turn the picture off and keep the sound."}},
		Limits: []string{"See what plays in apps other than YouTube."},
		Problems: []say{
			{"The TV doesn't turn on", "Check Turn on via Wi-Fi, above. Rimokon also needs the TV's MAC address, which `rimokon setup` saves while the TV is on."},
			{"Pairing fails, or the TV asks nothing", "LG Connect Apps, or Mobile TV On, may be off, or the TV may be in standby. Then run `rimokon pair`, and choose Yes on the TV."},
			{"“another device answers at the TV's address”", "The TV may have a new address, or changed from Wi-Fi to a cable. Look up its address on the TV, run `rimokon setup <address>` and give the name you saved it under."}}},

	{Kind: "samsung", Name: "Samsung",
		Title:  "Samsung TV: control it from Linux or a Mac",
		About:  "What Rimokon does with a Samsung Tizen TV from Linux or a Mac: which models, what to switch on, how to pair it, and what it can't do.",
		Works:  "Samsung TVs with Tizen, from 2016 or newer. An older one gets no remote, but it may still take casts, like [other TVs with DLNA](page:dlna).",
		Tested: "Tested with a simulator of Samsung's remote control, not yet on a real TV.",
		Switch: []say{{"Power On with Mobile", "In General > Network > Expert Settings. Rimokon needs it to turn the TV on."}},
		Pair:   []string{sameNetwork, runSetup, "The TV asks whether to allow “Beam”, Rimokon's old name. Allow it within 45 seconds.", tryIt},
		Paired: "Rimokon keeps the TV's token on your computer, so the TV asks only once.",
		says: map[string]say{
			"apps": {"rimokon app netflix", "Open an app by its name. Many TVs from 2020 or newer don't list their apps; there it's the apps Rimokon knows."},
			"cast": {"rimokon cast movie.mkv", "On most models: play files, folders and web links, with subtitles. What the TV can't play is converted."}},
		also: []say{{"rimokon key --hold 1s right", "Hold a key down, for up to 30 seconds."}},
		Problems: []say{
			{"The TV doesn't ask", "Open Settings > General > External Device Manager > Device Connect Manager > Device List on the TV and remove Beam. Then run `rimokon pair`."},
			{"The TV doesn't turn on", "Check Power On with Mobile, above. Rimokon also needs the TV's MAC address, which `rimokon setup` saves while the TV is on."},
			{"“another device answers at the TV's address”", "Another TV has the address now, and yours wasn't found. Turn yours on and run `rimokon setup`."}}},

	{Kind: "androidtv", Name: "Android TV and Google TV",
		Title:  "Android TV and Google TV: control them from Linux or a Mac",
		About:  "What Rimokon does with an Android TV or Google TV from Linux or a Mac: which makes, how to pair it, what network debugging adds, and common fixes.",
		Works:  "TVs and boxes with Android TV or Google TV: Sony, Philips, TCL, Hisense, Nvidia Shield and others. Fire TV isn't supported yet.",
		Tested: "Tested with Google's own Google TV emulator, not yet on a real TV.",
		Switch: []say{
			{"Network standby, or Wake-on-LAN", "Rimokon needs it to turn the TV on."},
			{"Network debugging, if you want more", "It adds screenshots, what's playing, and the list of installed apps. In Settings > System > About, press OK on Android TV OS build seven times. In Developer options, turn on USB debugging, and Wireless or Network debugging if it's there. Then run `rimokon tv adb setup`. [Every step](docs:using-beam.md#android-tv-network-debugging-adb)"}},
		Pair:   []string{sameNetwork, runSetup, "The TV shows a code. Type it in the terminal.", tryIt},
		Paired: "Rimokon keeps its certificate on your computer, so the TV asks only once.",
		says: map[string]say{
			"power":   {"rimokon on", "Turn it on, on most models, and off with `rimokon off`. `rimokon off --in 45m` is a sleep timer."},
			"window":  {"rimokon remote --window", "The remote in a window, on Linux with Quickshell. Its touchpad moves the focus."},
			"cast":    {"rimokon cast movie.mkv", "On models with Chromecast built in, and on some others over DLNA: play files, folders and web links, with subtitles."},
			"shot":    {"rimokon shot", "With network debugging: save a picture of what's on the TV. Protected video shows black. `rimokon peek` follows the screen in a window, with `mpv`."},
			"playing": {"rimokon tv playing", "With network debugging: see what plays and where it is, and jump in it with `rimokon tv seek`."}},
		also: []say{
			{"rimokon key --hold 1s enter", "Hold OK, for the menu an app shows on a long press."},
			{"rimokon apps --all", "With network debugging: list the apps on the TV's home screen."}},
		Problems: []say{
			{"A cast doesn't play", "Most Google TVs take Google Cast and not DLNA. Run `rimokon setup` again with the TV on, so that Rimokon notes which. The firewall has to let the TV in too: `rimokon doctor` says whether it does."},
			{"“the TV couldn't open …”", "Apps open through the Play Store, so it has to be on the TV and know the app. With network debugging, others open too."},
			{"“a different device answers at …”", "Another Android TV has the address now. Turn yours on and try again, or run `rimokon setup`."}}},

	{Kind: "roku", Name: "Roku",
		Title:  "Roku: control it from Linux or a Mac",
		About:  "What Rimokon does with a Roku TV or streaming player from Linux or a Mac: what to switch on, what works, and what a Roku doesn't allow.",
		Works:  "Roku TVs and Roku streaming players. A player has no power or inputs of its own.",
		Tested: "Tested on a simulator only.",
		some:   "power", // a player is always on
		Switch: []say{
			{"Control by mobile apps", "In Settings > System > Advanced system settings. If it's off, the Roku can refuse what Rimokon sends."},
			{"Fast TV Start", "On a Roku TV that has it, so that it can be turned on from standby."}},
		Pair:   []string{sameNetwork, runSetup, tryIt},
		Paired: "A Roku has no pairing: anyone on your network can control it, and what's sent isn't encrypted. Use it on a network you trust.",
		says: map[string]say{
			"power":   {"rimokon on", "On a Roku TV: turn it on, and off with `rimokon off`. A player is always on."},
			"volume":  {"rimokon vol up", "Up and down a step at a time, and mute. A Roku never says how loud it is, so there's no `rimokon vol 20`."},
			"apps":    {"rimokon app netflix", "Open a channel by its name. `rimokon apps --all` lists the ones it has."},
			"youtube": {"rimokon youtube LINK", "Play a YouTube video, once the YouTube channel is installed."},
			"cast":    {Text: "Play your files or web links on it. Rimokon casts to another TV instead."}},
		also: []say{{"rimokon input 2", "On a Roku TV: switch to HDMI 2."}},
		Problems: []say{
			{"The Roku refuses commands", "Turn on Control by mobile apps, above, and try again."},
			{"A Roku TV doesn't turn on", "Turn on Fast TV Start, if the TV has it. Rimokon also needs the TV's MAC address, which it saves while the TV is on."},
			{"“the address belongs to a different Roku”", "Another Roku has the address now. Run `rimokon setup` to find yours."}}},

	{Kind: "chromecast", Name: "Chromecast",
		Title:  "Chromecast and Nest displays: cast from Linux or a Mac",
		About:  "What Rimokon does with a Chromecast or a Nest display from Linux or a Mac: casting files and links, YouTube and volume, and what it can't do.",
		Works:  "Chromecasts and Nest displays. A Chromecast with Google TV has a remote as well: see [Android TV and Google TV](page:androidtv).",
		Tested: "Tested with a simulator of Google Cast. This part is new, so a report from a real one helps.",
		Switch: []say{{"Nothing on the device", "It only has to be on your network, not on a guest network."}},
		Pair:   []string{"Set the Chromecast up as usual, on the same network as your computer.", runSetup, tryIt},
		Paired: "There's nothing to pair.",
		says: map[string]say{
			"volume":  {"rimokon vol 20", "Set the device's own volume, or step it with `rimokon vol up`. `rimokon mute` mutes it."},
			"cast":    {"rimokon cast movie.mkv", "Play files, folders and web links, with subtitles. For a device that can't play 4K, the video is converted to 1080p, or 720p for a Nest Hub."},
			"youtube": {"rimokon youtube LINK", "Play a YouTube video in the device's own YouTube app, and jump in it."},
			"power":   {Text: "Turn it off, or on by itself. Casting to a Chromecast turns its TV on, if the TV has HDMI-CEC on."},
			"keys":    {Text: "Press arrows or other keys: a Chromecast has none."}},
		Problems: []say{
			firewall,
			{"It plays another YouTube video than the one you queued", "The YouTube app went on to the next video by itself, and Rimokon doesn't notice. Turn off autoplay in the YouTube app, or run `rimokon cast stop`."},
			{"A video stutters", "Run `rimokon cast --transcode movie.mkv`, which converts it as it plays."}}},

	{Kind: "dlna", Name: "Other TVs with DLNA",
		Title:  "Other TVs with DLNA: cast from Linux or a Mac",
		About:  "What Rimokon does with a smart TV that it has no remote for: cast files and links over DLNA, set the volume while they play, and fix a cast that won't start.",
		Works:  "Most smart TVs that play videos from your network, which is often called DLNA. If yours is an [LG](page:lg), a [Samsung](page:samsung), an [Android TV](page:androidtv) or a [Roku](page:roku), its own page has more.",
		Tested: "Tested with a DLNA player program and with a simulator. A report from a real TV helps.",
		Switch: []say{{"Nothing special", "The TV only has to be on, and on your network."}},
		Pair:   []string{sameNetwork, runSetup, "Try a cast: `rimokon cast movie.mkv`."},
		Paired: "There's nothing to pair.",
		says: map[string]say{
			"volume":  {"rimokon vol 20", "On most models, while something you cast is playing. `rimokon mute` mutes it."},
			"cast":    {"rimokon cast movie.mkv", "On most models: play files, folders and web links, with subtitles. What the TV can't play is converted."},
			"youtube": {Text: "Open a video in the TV's own YouTube app. A YouTube link is cast as a video instead."}},
		Problems: []say{
			firewall,
			{"The TV isn't in the list", "It answers only while it's on. Some mesh and guest networks hide devices from each other. Try `rimokon setup <address>`, with the address in the TV's network settings."},
			{"A video stutters or won't play", "Run `rimokon cast --transcode movie.mkv`, which converts it as it plays."}}},

	{Kind: "cec", Name: "HDMI-CEC",
		Title:  "HDMI-CEC: control the TV your Linux computer is plugged into",
		About:  "What Rimokon does over HDMI-CEC, for a TV plugged into a Linux computer: which adapter you need, what to switch on, and what works without a network.",
		Works:  "TVs with HDMI-CEC, plugged into a Linux computer that has a CEC adapter. It needs no network. It doesn't work on a Mac.",
		Tested: "Tested with a simulated CEC adapter, not yet on a real TV.",
		Switch: []say{
			{"CEC, in the TV's settings", "Each make has its own name for it: Anynet+ on Samsung, SimpLink on LG, Bravia Sync on Sony, EasyLink on Philips, CEC on Hisense and TCL."},
			{"A CEC adapter on the computer", "Most graphics cards don't have CEC on their HDMI port. A Raspberry Pi does; for others there's a USB-CEC adapter, or a USB-C to HDMI adapter that passes CEC on. [What works](docs:install.md#a-tv-over-hdmi-cec)"},
			{"libcec", "It's in the packages of Arch, Debian, Ubuntu, Fedora and NixOS."}},
		Pair:   []string{"Connect the TV through the adapter, and turn it on.", "Run `rimokon adapters` to see that the adapter is found.", "Run `rimokon setup` and choose HDMI-CEC.", tryIt},
		Paired: "There's nothing to pair.",
		says: map[string]say{
			"volume": {"rimokon vol up", "Up, down and mute. A level, such as `rimokon vol 20`, needs a soundbar or receiver on the HDMI chain that says how loud it is."},
			"keys":   {"rimokon remote", "A remote in the terminal. Each TV takes the keys it chooses: many take the arrows, OK and Back, and some only power, volume and input."},
			"cast":   {Text: "Play your files or web links on it. If the TV is also on your network, set it up there as well."}},
		also: []say{{"rimokon input", "Switch the TV to this computer."}},
		Problems: []say{
			{"“the TV didn't answer over HDMI-CEC”", "Turn CEC on in the TV's settings, and check that the cable goes through the adapter."},
			{"The adapter is found but doesn't open", "You may lack permission to use it. `rimokon doctor` prints the command that adds you to the right group; then log out and in again."},
			{"The adapter is busy", "Only one program can use it at a time. Quit Kodi, or whatever else has it."}}},
}

// Key is a feature as a page shows it.
type Key struct {
	Name, Icon string
	Answer     Answer
}

// Answers is what a kind of TV can do, by feature.
func Answers(kind string) map[string]Answer {
	about, all := device.About(kind), map[string]Answer{}
	for _, f := range features {
		all[f.id] = f.of(about)
	}
	for _, p := range pages {
		if p.Kind == kind && p.some != "" {
			all[p.some] = Partly
		}
	}
	return all
}

func (p page) Can() (can []say) {
	for _, f := range features {
		if Answers(p.Kind)[f.id] == No {
			continue
		}
		s, own := p.says[f.id]
		if !own {
			s = f.can
		}
		can = append(can, s)
	}
	return append(can, p.also...)
}

func (p page) Cant() (cant []string) {
	for _, f := range features {
		if Answers(p.Kind)[f.id] != No {
			continue
		}
		s, own := p.says[f.id]
		if !own {
			s = f.cant
		}
		cant = append(cant, s.Text)
	}
	return append(cant, p.Limits...)
}

func (p page) Keys() (keys []Key) {
	for _, f := range features {
		keys = append(keys, Key{f.name, f.icon, Answers(p.Kind)[f.id]})
	}
	return keys
}

func (p page) File() string { return p.Kind + ".html" }

func (p page) Others() (others []page) {
	for _, o := range pages {
		if o.Kind != p.Kind {
			others = append(others, o)
		}
	}
	return others
}

var (
	codeRE = regexp.MustCompile("`([^`]+)`")
	linkRE = regexp.MustCompile(`\[([^\]]+)\]\((page|docs):([^)]+)\)`)
)

// words is text as HTML: `code`, links to another kind's page and to the docs, and real apostrophes.
func words(text string) template.HTML {
	text = html.EscapeString(strings.ReplaceAll(text, "'", "’"))
	text = codeRE.ReplaceAllStringFunc(text, func(c string) string {
		return "<code>" + strings.ReplaceAll(strings.Trim(c, "`"), "’", "&#39;") + "</code>"
	})
	return template.HTML(linkRE.ReplaceAllStringFunc(text, func(l string) string {
		m := linkRE.FindStringSubmatch(l)
		if m[2] == "page" {
			return fmt.Sprintf(`<a href="%s.html">%s</a>`, m[3], m[1])
		}
		return fmt.Sprintf(`<a href="https://github.com/eyadsibai/rimokon/blob/main/docs/%s">%s</a>`, m[3], m[1])
	}))
}

//go:embed page.html
var pageHTML string

var layout = template.Must(template.New("page").Funcs(template.FuncMap{"words": words}).Parse(pageHTML))

var (
	letterRE = regexp.MustCompile(`(?s)<symbol id="ri".*?</symbol>`)
	logoRE   = regexp.MustCompile(`(?s)<a class="brand"[^>]*>(<svg.*?</svg>)`)
)

// Pages are the files of site/tv by name, for a website whose home page is home: the logo is taken
// from there.
func Pages(home string) (map[string]string, error) {
	letter, logo := letterRE.FindString(home), logoRE.FindStringSubmatch(home)
	if letter == "" || logo == nil {
		return nil, fmt.Errorf("the home page has no logo to take")
	}
	files := map[string]string{}
	for _, p := range pages {
		var b bytes.Buffer
		if err := layout.Execute(&b, map[string]any{"P": p, "Letter": template.HTML(letter), "Logo": template.HTML(logo[1])}); err != nil {
			return nil, err
		}
		files[p.File()] = b.String()
	}
	return files, nil
}
