package cli

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/eyadsibai/rimokon/core/internal/mcp"
	"github.com/eyadsibai/rimokon/core/internal/shared/config"
	"github.com/eyadsibai/rimokon/core/internal/shared/naming"
	"github.com/eyadsibai/rimokon/core/internal/shared/pair"
	"github.com/eyadsibai/rimokon/core/internal/shared/rimokonlog"
	"github.com/eyadsibai/rimokon/core/internal/shared/term"
)

// beam mcp: the MCP server (internal/mcp), which an AI app starts. It reads no settings, so it
// starts with ones that are broken: each tool runs beam and answers with what that says.

const mcpHelp = `usage: rimokon mcp [-h]

A local MCP server over stdio, so an AI app (Claude Desktop, Cursor, VS Code,
Claude Code...) can control your TVs. Your MCP client starts it; you don't run
it yourself. Add it to the client as the command ` + "`rimokon` with the argument\n`mcp`" + `.

options:
  -h, --help  show this help message and exit

Tools: status, list_tvs, list_speakers, power_on, power_off, volume, open_app,
press_key, type_text, alert, run_scene, cast, cast_control, youtube_search,
youtube_play. Setup snippets:
https://github.com/eyadsibai/rimokon/blob/main/docs/using-beam.md#from-an-ai-agent
`

// mcpForm says whether the words are beam mcp, or beam <tv> mcp, which picks that TV. They're the
// command's words from here on.
func (b *beam) mcpForm(words []string) bool {
	if len(words) > 1 && words[1] == "mcp" && !isCommand(words[0]) && !isScene(words[0]) {
		// The TV's name is in the settings: when they can't be read, it isn't this form, and
		// settings validation says why, as for any command.
		s, err := config.Settings()
		if err != nil {
			return false
		}
		name, ok := config.TVNamed(words[0], s)
		if !ok {
			return false
		}
		b.wantTV, words = name, words[1:]
	}
	if len(words) == 0 || words[0] != "mcp" {
		return false
	}
	b.words, b.logAs = words, "beam"
	return true
}

func (b *beam) mcp(ctx context.Context) int {
	if args := b.words[1:]; len(args) > 0 {
		if args[0] == "-h" || args[0] == "--help" {
			fmt.Fprint(b.stdout, mcpHelp)
			return 0
		}
		fmt.Fprintf(b.stderr, "usage: rimokon mcp [-h]\n%s mcp: error: unrecognized arguments: %s\n", naming.Command(), strings.Join(args, " "))
		b.logErr = "unrecognized arguments"
		return 2
	}
	if _, err := term.Get(os.Stdin.Fd()); err == nil {
		fmt.Fprintln(b.stderr, naming.Command()+" mcp: this is an MCP server: an AI app starts it and talks to it on stdin. See rimokon mcp --help.")
		rimokonlog.LogSafe("mcp", "WARN", "started in a terminal", "")
	}
	b.serves = true
	return b.stoppably(ctx, func(ctx context.Context) int {
		// Made here, it replies to the stdout that stoppably watches: an app that stops reading it
		// ends the server, and no call goes on with nobody to hear it
		s := &mcp.Server{Out: b.stdout, Beam: mcp.Beam{Path: b.beamNow, TV: b.wantTV, Speaker: b.wantSp,
			Env: append(b.childEnv(), pair.NoAsking), IsCommand: isCommand}}
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			s.Serve(os.Stdin)
		}()
		select {
		case <-ended:
		case <-ctx.Done(): // what's running is let go: a command ends when it next prints something
		}
		return 0
	})
}

// childEnv is the environment for the beam that a server runs. The server may have been started
// with a short PATH (a Mac app's has no ~/.local/bin): beam's own folder goes last, and the one it
// was started from (beamNow), so that it finds its sibling tools when PATH doesn't. The
// server may run for days, and Beam be updated under it.
func (b *beam) childEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "PATH=") {
			env = append(env, kv)
		}
	}
	path := cmp.Or(os.Getenv("PATH"), "/bin:/usr/bin") + ":" + filepath.Dir(b.beamPath())
	if as := filepath.Dir(b.startedAs); b.startedAs != "" && !slices.Contains(filepath.SplitList(path), as) {
		path += ":" + as
	}
	return append(env, "PATH="+path)
}
