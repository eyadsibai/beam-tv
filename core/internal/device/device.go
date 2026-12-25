// Package device is what every kind of TV looks like to beam: a Driver per kind, which
// opens a Session; the optional features a driver has if its TV can do them; the typed
// errors every driver returns, which beam turns into the same messages for every TV; and
// the registry that finds a TV's driver from its kind.
package device

import (
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/eyadsibai/rimokon/core/internal/py"
	"github.com/eyadsibai/rimokon/core/internal/shared/image"
	"github.com/eyadsibai/rimokon/core/internal/shared/keypress"
	"github.com/eyadsibai/rimokon/core/internal/shared/shows"
)

// Config is a TV as it's set up in Beam's settings: BEAM_TV_<name>="<kind> <host> k=v ...".
type Config struct {
	Name, Kind, Host string
	Fields           map[string]string // the k=v fields (mac=, speaker=, ...)
	// Pinned is a TV that's only ever used at Host: when something else answers there, or nothing does,
	// it isn't looked for at another address.
	Pinned bool
}

// Field is one of the k=v fields, "" when it isn't set.
func (c Config) Field(k string) string { return c.Fields[k] }

// Info says which TV a driver drives.
type Info struct {
	Kind string // lg, samsung, androidtv, ...
	Name string // its name in the settings ("" for one given only by address)
	Host string // its address as set up ("" when it has none yet)
}

// PairMode is what Connect does about pairing.
type PairMode int

const (
	// PairIfNeeded pairs when there's no key the TV takes, which may prompt on the TV (not when ctx is
	// for what nobody typed: pair.ByItself).
	PairIfNeeded PairMode = iota
	// PairAgain pairs even with a key (beam pair).
	PairAgain
	// PairNever fails with ErrNotPaired rather than prompt on the TV.
	PairNever
)

// Driver is one kind of TV. Connect opens a session to the TV; the rest of what a TV can
// do is the Session's.
type Driver interface {
	Info() Info
	Connect(ctx context.Context, mode PairMode) (Session, error)
}

// Session is a connection to a TV, for one command or many. Every driver has all of it;
// what its kind of TV can't do at all returns device.Unsupported (ErrUnsupported).
type Session interface {
	// Status is one shape for every TV. A TV that answers but isn't on (Samsung's
	// standby) returns what it said with an ErrOff: beam prints those lines and nothing
	// more, as its power line says it already.
	Status(ctx context.Context) (Status, error)
	Power(ctx context.Context, on bool) error
	Volume(ctx context.Context) (Volume, error)
	SetVolume(ctx context.Context, change VolumeChange) error
	Mute(ctx context.Context, on bool) error
	Key(ctx context.Context, key Key) error // the shared vocabulary, translated by the driver
	Apps(ctx context.Context) ([]App, error)
	Launch(ctx context.Context, app App, params Params) error
	Quit(ctx context.Context, app App) error     // beam close: then beam opens what was on before (Recaller)
	Foreground(ctx context.Context) (App, error) // the app on screen; its ID at least
	Inputs(ctx context.Context) ([]Input, error)
	SetInput(ctx context.Context, input Input) error
	Close() error
}

// Status is what a TV says about itself. A status cut short by an error has the fields
// the TV answered before it, marked in Answered.
type Status struct {
	Name     string // the TV's own name and model, for the tv: line; "" when it won't say (LG's)
	Power    string // the TV's own word (Active, Active Standby, Screen Off, ...); "" when it won't say
	App      string // the app on screen; "" when it isn't known
	Input    string // the active input label, when the receiver reports one
	Volume   Volume
	Answered Answered
	// Endpoint is the established connection's address, when the session can
	// identify it. The aggregate status can expose it to an opt-in client.
	Endpoint string
	// NotPaired is a TV that answers, but is known not to take keys from this computer: it isn't
	// paired with it. (One that says nothing at all until then fails with ErrNotPaired.)
	NotPaired bool
	// Playing is what plays, for a TV whose status can say (an Android TV with network
	// debugging); nil when it can't, or nothing does.
	Playing *Playing
}

// Answered says which parts of a Status the TV answered.
type Answered struct{ Power, App, Volume bool }

// Volume is a TV's volume: the level (when it says) and whether it's muted.
type Volume struct {
	Level int
	Known bool // the TV said its level
	Muted bool
}

// VolumeChange is a new level (To), or steps up or down (Step: +1 or -1) when Step isn't 0.
type VolumeChange struct {
	To   int
	Step int
}

// Key is a remote key in the shared vocabulary: UP, DOWN, LEFT, RIGHT, ENTER, BACK,
// HOME, ... Each driver translates it into its TV's own.
type Key string

// App is an app a TV can open: its id on that TV, and its name.
type App struct{ ID, Name string }

// Params are what an app is opened with (a deep link, a video), as the driver passes them.
type Params map[string]any

// Input is one of a TV's inputs (HDMI 1, ...): its id on that TV, its label, and whether
// anything is plugged into it.
type Input struct {
	ID, Label string
	Connected bool
}

// Optional features: a driver's Driver or Session implements these when its TV can.

// Waker is a Driver that can turn its TV on without a session (Wake-on-LAN, say): a TV
// that's off doesn't answer a connection. It returns what to tell the user.
type Waker interface {
	Wake(ctx context.Context) (string, error)
}

// PowerOff is a Driver that turns its TV off its own way, without a session: one whose
// power key toggles (Samsung's), so it must first make sure the TV is on, and that says
// "already off" for one that isn't. It returns what to tell the user ("" for nothing).
// beam off uses it before Session.Power(false); it's Waker's mirror.
type PowerOff interface {
	TurnOff(ctx context.Context) (string, error)
}

// PairedPowerOff is a Driver whose off command can check the power state before
// opening a session, and must use existing pairing if a power key is needed.
type PairedPowerOff interface {
	TurnOffPaired(ctx context.Context) (string, error)
}

// ActiveSourcer is a Driver whose TV can be switched to one input only, this computer's,
// without a session (HDMI-CEC: it makes this computer the active source): beam input.
// args are beam input's own; one that names another input is an Error of kind
// ErrCantDo saying how input works. It returns what to tell the user.
type ActiveSourcer interface {
	ActiveSource(ctx context.Context, args []string) (string, error)
}

// KeyChecker is a Driver that can tell, before anything is sent, whether its TV has keys
// by these names: beam key checks them all first, so a bad one sends none. Its error
// names the bad key.
type KeyChecker interface {
	CheckKeys(keys []Key) error
}

// Identifier is a Driver that can ask the TV at its address which TV it is: the MAC address
// it gives, got the way its line's mac= was, so that the two compare. Beam setup tells by it
// a TV that got another's old address from that one. "" when the TV doesn't say.
type Identifier interface {
	Identity(ctx context.Context) string
}

// Recogniser is a Driver for a kind of TV that isn't paired, and tells its TV by an id it gives. Setup, where
// the user has said that it's the TV, has Learn save who is at its address, and asks with Is whether what it
// found at an address is the one saved, and whether that can be told. Anything can give an id, so it asks with
// SameCard, after that, whether the MAC address is the same too.
type Recogniser interface {
	Learn(ctx context.Context)
	Is(ctx context.Context, host string) (same, told bool)
	SameCard(host string) (same, told bool)
}

// KeyHolder is a Driver that can hold a key down until the duration elapses or
// ctx ends, then release it on the same connection.
type KeyHolder interface {
	HoldKey(ctx context.Context, key Key, duration time.Duration) error
}

// Leveler is a Session whose volume is set a step at a time (an HDMI-CEC audio system):
// it may stop short of to (a level it can't reach, or a volume that doesn't move), and
// returns the level it got to, which beam vol N prints.
type Leveler interface {
	SetLevel(ctx context.Context, to int) (int, error)
}

// Prompter is a Driver that tells the user something while it connects (LG's "Accept
// the pairing prompt on the TV..."): beam says where that goes before Connect.
type Prompter interface {
	PromptTo(w io.Writer)
}

// Knocker is a Driver that can tell at once, without connecting, that its TV doesn't
// answer: beam pipe then says {"power": "off"} first, as connecting to a TV that's off
// takes long to give up. Off is true only when the driver knows where the TV is and it
// didn't answer.
type Knocker interface {
	Off(ctx context.Context) bool
}

// Piper is a Session that runs beam pipe, the bar's live connection: commands from in,
// one a line (keys, pointer, text, wake), and what changes on the TV (power, app,
// keyboard, playing, grid typing, and LG's own volume and mute) to out as JSON lines. It
// ends when in closes (nil), when ctx is done (at once, whatever it waits on), or when the
// TV goes away (an error).
// A key press in in is dropped once it has waited too long (keypress): the
// driver does a line in its Press's context, and asks keypress.Go before it sends the key.
// LG's pipe is its driver's own, until its pointer and keyboard move onto Events, Pointer
// and Typer; every other kind gets beam's own pipe, which needs a PowerPoller.
type Piper interface {
	Pipe(ctx context.Context, in <-chan keypress.Line, out io.Writer) error
}

// EndpointReporter identifies the actual connected remote endpoint. It can
// differ from the address in the user's saved settings.
type EndpointReporter interface {
	ConnectedEndpoint() string
}

// WakeTargetReporter fingerprints the driver's wake-relevant settings and,
// when available, its established endpoint. A desktop may ask for an automatic
// wake only if the pipe still matches a prior status snapshot.
type WakeTargetReporter interface {
	WakeTarget(endpoint string) string
}

// OpenWakePiper can wake the initial standby TV from the same session used by
// the pipe. It preserves the settings snapshot and does so only once.
type OpenWakePiper interface {
	PipeWithWakeOnOpen(ctx context.Context, in <-chan keypress.Line, out io.Writer) error
}

// PowerPoller is a Session that can say quickly whether its TV is on (HDMI-CEC's `pow`),
// for beam's own pipe (a session that isn't a Piper): the pipe asks every PollEvery, and
// says {"power": "Active"} or {"power": "Standby"} each time that changes. An error of
// kind ErrBusy is asked again at the next poll; any other ends the pipe.
type PowerPoller interface {
	PowerOn(ctx context.Context) (bool, error)
	PollEvery() time.Duration
}

// StandbyTeller is a Driver whose TV tells a computer that isn't paired whether it's in standby
// (Samsung). InStandby asks it once, at the address set up, and is false for any other answer.
type StandbyTeller interface {
	InStandby(ctx context.Context) bool
}

// StatusConnector is a Driver that gives a TV less time to answer when all it's asked for is
// its status: the bar asks every few seconds, and a TV that's off answers nothing.
type StatusConnector interface {
	ConnectForStatus(ctx context.Context) (Session, error)
}

// Idler is a Session that holds what only one command may use at a time (HDMI-CEC's
// adapter) while it's open: beam's pipe lets it go (Release) once it has been unused for
// IdleAfter, so other commands (the bar's status) get it between bursts of keys. The
// session's next call takes it again.
type Idler interface {
	IdleAfter() time.Duration
	Release()
}

// SettingsWarner is a Session that keeps its volume limits while config.toml can't be read: beam's
// pipe has it say so on w, once each time, with prefix in front.
type SettingsWarner interface {
	WarnOnInvalidConfig(w io.Writer, prefix string)
}

// InfoKeyer is a Session that says whether its TV acts on beam's INFO key, the remotes'
// (i). One that doesn't (HDMI-CEC: no TV is documented to act on DISPLAY_INFORMATION) has
// beam's pipe say "info": false, and the remotes grey theirs; INFO is still sent when asked.
type InfoKeyer interface {
	InfoKey() bool
}

// Supporter is a Driver that works on some systems only (HDMI-CEC: Linux): Supported is nil,
// or why it can't here, said before anything else about the command.
type Supporter interface {
	Supported() error
}

// ToolCommander is a Driver whose TV's tool had commands of its own that beam has no word
// for (cec's find and host): beam tv <verb> runs them as the tool did, without a
// session, with their arguments as given, what they print to out. Its errors are said in
// the kind's voice.
type ToolCommander interface {
	ToolCommand(ctx context.Context, verb string, args []string, out io.Writer) error
}

// Remoter is a Session (or a Driver, which connects itself) that runs beam remote, the remote in a terminal: keys from term
// (in raw mode while it runs), what it shows to out. It ends on the user's quit (nil),
// when ctx is done, or when the TV goes away (an error), and leaves the terminal as it
// found it.
type Remoter interface {
	Remote(ctx context.Context, term *os.File, out io.Writer) error
}

// DevModer is a Driver with a developer mode whose session needs renewing, without a
// connection to the TV (LG's goes to LG's server): beam devmode, its arguments as given,
// what it says to out. Its errors are said as they are.
type DevModer interface {
	DevMode(ctx context.Context, args []string, out io.Writer) error
}

// Recaller is a Session that remembers what was on screen before each app Launch opened,
// so beam close can go back there once the app has closed. Recall forgets and returns it
// (an app's or input's ID), "" when there's nowhere to go back to; Reopen opens it again,
// noting nothing.
type Recaller interface {
	Recall(app App) string
	Reopen(ctx context.Context, id string) error
}

// AppResolver is a Session that finds the app the user's words name its own way (Samsung:
// the TV's list, then the known apps' IDs the TV says it has, then the words as an ID),
// rather than beam's match on the Apps list. words are as given, at least one of them not
// blank (beam says "no app named" itself). Its errors are said in the kind's voice, exit 1:
// an app it can't find is an Error of kind ErrRefused (or ErrCantDo) whose Msg is the
// sentence to say.
type AppResolver interface {
	Resolve(ctx context.Context, words []string) (App, error)
}

// Pairer is a Driver that pairs in its own way (Samsung: the TV checked first, the
// token replaced only once the TV lets Beam in): beam pair runs Pair, which may tell the
// user something on out first, and prints the line it returns ("paired."). Its errors
// are said as they are.
type Pairer interface {
	Pair(ctx context.Context, out io.Writer) (string, error)
}

// AddressPairer is a Pairer that also pairs with the TV at an address (beam pair
// <address>), whichever TV it was opened for: only once that TV has paired, it's added to
// the config (or found there) and becomes the current one. A pairing that fails leaves the
// config as it was.
type AddressPairer interface {
	PairAt(ctx context.Context, addr string, out io.Writer) (string, error)
}

// SetupPairer is a Pairer that setup pairs in its own way (Samsung): PairForSetup pairs with
// the TV setup found, at addr.
type SetupPairer interface {
	PairForSetup(ctx context.Context, addr string, out io.Writer) (string, error)
}

// CodePairer is a Driver whose pairing reads a code the TV shows (Android TV): beam pair
// [address] runs PairWithCode with the address given ("" for the TV set up), which says
// what it's doing on out, asks for the code there and reads it from in, and returns the
// line to print after ("paired."). Its errors are said as they are. ctx ending (Ctrl-C)
// ends it with ctx's error, and beam then ends by the signal.
type CodePairer interface {
	PairWithCode(ctx context.Context, address string, in io.Reader, out io.Writer) (string, error)
}

// The next few are Drivers that do a command whole, rather than through a Session: each
// decides itself whether it needs a connection, so what can be said without one (a bad
// argument, a feature that isn't set up) is, and what goes another way than the session's
// (an Android TV's network debugging) opens no session. Their errors are said in the
// kind's voice, exit 1.

// ShowOpener runs a saved title on a Driver (Android) or an open Session.
// The CLI checks the title and the kind's TitleLink before connecting.
type ShowOpener interface {
	OpenShow(context.Context, shows.Title) error
}

// PreparedShowOpener can select a transport before applying the same
// startup volume as a normal app launch.
type PreparedShowOpener interface {
	OpenShowPrepared(context.Context, shows.Title, func(context.Context, Session, App, func(context.Context) error) error) error
}

// AppOpener is a Driver that opens the app the user's words name: beam app. words are as
// given, at least one of them.
type AppOpener interface {
	OpenApp(ctx context.Context, words []string) error
}

// PreparedAppOpener calls prepare after resolving an explicit app, allowing it
// to wrap launching the app. Its session may be nil when another transport opens the app.
type PreparedAppOpener interface {
	OpenAppPrepared(ctx context.Context, words []string, prepare func(context.Context, Session, App, func(context.Context) error) error) error
}

// AppIDOpener is an AppOpener that also opens an app by its ID (Kind.AppID) alone: what another TV said,
// say. Anything else is refused, and never read as a name or a link. prepare is as OpenAppPrepared's.
type AppIDOpener interface {
	OpenAppID(ctx context.Context, id string, prepare func(context.Context, Session, App, func(context.Context) error) error) error
}

// AppLaunchPreparer wakes a TV, if needed, before beam app looks up and launches an app.
type AppLaunchPreparer interface {
	PrepareAppLaunch(ctx context.Context, say func(string)) error
}

// AppCloser is a Driver that closes the app the user's words name, at least one of them:
// beam close. It returns what it closed, which beam says ("closed com.example.app").
// Nothing is opened in its place.
type AppCloser interface {
	CloseApp(ctx context.Context, words []string) (string, error)
}

// AppLister is a Driver that lists its TV's apps: beam apps --all. When its TV can't say
// what's installed the way it's set up now, it gives the apps Beam knows by name, and a
// note for the user saying so; or, with installed, an error.
type AppLister interface {
	ListApps(ctx context.Context, installed bool) (apps []App, note string, err error)
}

// TextTyper is a Driver that types text into its TV, then presses Enter when enter is
// true: beam type. asKeys (beam type --adb) sends it as key presses, for a field the TV's
// keyboard can't reach.
type TextTyper interface {
	TypeText(ctx context.Context, text string, enter, asKeys bool) error
}

// NoQuit is a Session that can't close an app (Samsung): beam close says so before it
// asks the TV anything.
type NoQuit interface{ NoQuit() }

// KeyPacer is a Session that spaces key presses itself (Samsung's keyGap, before each key
// but the first): beam key adds no wait of its own, so nothing waits after the last key.
type KeyPacer interface{ PacesKeys() }

// NoLaunchParams is a TV that can't open an app with parameters (Samsung): beam app
// --params says so before it looks the app up, so nothing reaches the TV.
type NoLaunchParams interface{ NoLaunchParams() }

// FallbackApps is a Session whose TV may not list its apps (Apps is ErrUnsupported then)
// but whose kind has apps Beam knows the IDs of (shared/apps): beam app with no name lists
// those instead, as samsungtv did. beam apps --all still says the TV can't list its apps,
// as these are guesses, not what's installed.
type FallbackApps interface {
	FallbackApps() []App
}

// InputMenu is a Session whose TV can't list its inputs (Inputs is ErrUnsupported) but
// shows its own menu of them (Samsung's source menu): beam input with no argument opens
// it. (On a TV that can't list its inputs, beam input <n> asks SetInput for HDMI n by
// number, an Input whose ID is "HDMI_<n>", <n> as typed.)
type InputMenu interface {
	InputMenu(ctx context.Context) error
}

// AppLabeler is a Session that names apps and inputs its own way (HDMI 1, Live TV), not
// only by the names Apps gives: the name to show the user for id, apps being Apps' list.
type AppLabeler interface {
	AppLabel(id string, apps []App) string
}

// Pointer is a Session that moves an on-screen pointer.
type Pointer interface {
	Move(ctx context.Context, dx, dy int) error
	Click(ctx context.Context) error
	Scroll(ctx context.Context, dy int) error
}

// Typer is a Session that types text into the TV: text (when there's any) into the box
// that has focus, then Enter when enter is true.
type Typer interface {
	Type(ctx context.Context, text string, enter bool) error
}

// Keyboarder is a Typer that can tell whether the TV's own keyboard is open, that is,
// whether typing would reach anything: beam type warns when it isn't, and types anyway.
type Keyboarder interface {
	KeyboardOpen(ctx context.Context) (bool, error)
}

// GridTyper is a Session that types on the letter grid an app draws for its search (Plex,
// Prime Video, ...), which takes only arrow keys: beam gridtype. With replace, it clears
// the search box first. An app on screen whose grid it doesn't know, or a grid not on the
// screen, is an error saying so.
type GridTyper interface {
	GridType(ctx context.Context, text string, replace bool) error
}

// Opener is a Session that opens a link in the TV's web browser.
type Opener interface {
	Open(ctx context.Context, url string) error
}

// YouTubePlayer is a Driver that plays a YouTube video in the TV's YouTube app without a
// session, as a phone's cast button does (LG: DIAL and YouTube's lounge), waking the TV
// first when it's off. link is a YouTube link or a video's id; say hears how it's going,
// a line at a time. It returns once the app says the video plays. Its errors are said
// as they are. ctx stops the initial power check and wake. Once those finish, playback
// runs to its own deadlines (LG: the DIAL launch and the lounge loop).
type YouTubePlayer interface {
	PlayYouTube(ctx context.Context, link string, say func(string)) error
}

// YouTubeFollower is a Driver of a TV whose YouTube app says which video it plays, and where: rimokon
// move opens that video on another TV.
type YouTubeFollower interface {
	FollowYouTube(ctx context.Context) (YouTubeApp, error)
}

// YouTubeApp is a link to the YouTube app on a TV's screen.
type YouTubeApp interface {
	// Now is the video it's on, by its ID, and where it is by now. Its State is playing, paused,
	// buffering or ad. Nil for none.
	Now(ctx context.Context) (*Playing, error)
	Pause(ctx context.Context) error
	Close() error
}

// AwaitOner is a Driver that, before a session, turns on a TV that is off and waits for
// it to wake (saying so with say first). Its errors are said as they are; ctx's end
// stops the wait.
type AwaitOner interface {
	AwaitOn(ctx context.Context, say func(string)) error
}

// YouTubeSearcher is a Session that shows a YouTube search's results on the TV's own
// screen (the TV's YouTube app). It returns the line to tell the user: the results are
// on screen, or the TV didn't say. A TV it finds off is woken first (LG: Quick Start+
// standby), saying so with say. ctx's end stops its waits.
type YouTubeSearcher interface {
	SearchYouTube(ctx context.Context, query string, say func(string)) (string, error)
}

// MediaKeys is a Session with media controls apart from its remote keys: play, pause,
// stop, ff and rew.
type MediaKeys interface {
	Media(ctx context.Context, action string) error
}

// Screenshotter is a Session that takes a picture of the TV's screen: the file as the TV
// sent it, and its pixels. Or it's a Driver, when that needs no session (Android TV's
// network debugging): then the file alone, always a PNG, which beam shot saves as it came.
type Screenshotter interface {
	Shot(ctx context.Context) (*image.Shot, error)
}

// PeekChecker is a Driver with a Screenshotter that can tell, before beam peek opens its
// window, that there'd be nothing to show in it: why.
type PeekChecker interface {
	CheckPeek(ctx context.Context) error
}

// Notifier is a Driver that shows a message on the TV.
type Notifier interface {
	Notify(ctx context.Context, msg string) error
	NotifyDirect(ctx context.Context, msg string) error // the exact saved address only
}

// Alerter shows a small window with one button, which only closes it, on a paired TV.
// The driver accepts a fixed localized label and owns the remote alert ID.
type Alerter interface {
	Alert(ctx context.Context, msg, label string, duration time.Duration) error
}

// MessageWaker is a Notifier or an Alerter that can turn its TV on for a message. WakeForMessage
// returns once the TV can show one, or says why it can't; say tells the user what it does. direct
// is the exact saved address only, as an alert and NotifyDirect use.
type MessageWaker interface {
	WakeForMessage(ctx context.Context, direct bool, say func(string)) error
}

// Event is something that changed on the TV: one of the fields is set.
type Event struct {
	Power    string
	App      string
	Keyboard *bool
	Playing  *Playing
}

// Events is a Session that says what changes on the TV as it happens.
type Events interface {
	Subscribe(ctx context.Context) (<-chan Event, error)
}

// Playing is what an app on the TV plays.
type Playing struct {
	App, ID, Title, Channel, State string
	Package                        string // the app's id on the TV
	Position, Duration             time.Duration
}

// PlayingJSON is p as beam's JSON gives what plays (beam tv playing --json, and the pipe's
// playing), null for nothing.
func PlayingJSON(p *Playing) any {
	if p == nil {
		return nil
	}
	secs := func(d time.Duration) py.Number { return py.Number(fmt.Sprint(int64(d / time.Second))) }
	return py.NewObject().Set("app", p.App).Set("package", p.Package).Set("id", p.ID).Set("title", p.Title).
		Set("channel", p.Channel).Set("state", p.State).Set("position", secs(p.Position)).Set("duration", secs(p.Duration))
}

// Clock is a time in what plays, as the remotes show it: 1:02:03, or 4:05.
func Clock(d time.Duration) string {
	s := int64(d / time.Second)
	if h := s / 3600; h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// Seeker is a Driver that knows what plays on its TV and can seek in it: beam tv playing
// and seek. Playing is nil when nothing plays, or the app doesn't say. Seek goes to to, or
// with relative, that far from where it is now (back when to is negative), and returns
// where it got to. When that isn't close to where it was going, it's an error as well; an
// error with nowhere got to returns less than 0.
type Seeker interface {
	Playing(ctx context.Context) (*Playing, error)
	Seek(ctx context.Context, to time.Duration, relative bool) (landed time.Duration, err error)
}

// Locator is a Driver that says where its TV is, as a connection finds it (beam tv host).
type Locator interface {
	Host(ctx context.Context) (string, error)
}

// Blanker is a Session that turns the TV's panel off while the sound plays on, and back
// on (beam tv screen off|on).
type Blanker interface {
	Screen(ctx context.Context, on bool) error
}
