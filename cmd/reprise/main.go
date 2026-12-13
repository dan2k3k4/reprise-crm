// Command reprise keeps track of people you meet, drafts follow-ups in your voice with your own AI
// tool, and helps you send them by hand.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/dan2k3k4/reprise-crm/internal/desktop"
	"github.com/dan2k3k4/reprise-crm/internal/store"
)

// version is set at release time (-ldflags "-X main.version=...").
var version = "dev"

const usage = `reprise: keep in touch with the people you meet.

Usage: reprise [command] [arguments]

  app                        open reprise in its own window (the default with no command)
  serve                      open the web app in your browser (http://localhost:8765)
  import FILE [--event E]    import a CSV (badge scans, LinkedIn Connections.csv, ...)
  add [--first-name ...]     add a contact by hand (--event is repeatable)
  edit ID [--notes ...]      change a contact's fields
  tag ID... --event E        tag contacts with an event (--remove to untag)
  events                     list events and how many people you met at each
  list [--campaign C]        list contacts (--event, --status, --search)
  show ID [--campaign C]     show a contact and its draft
  campaign [NAME]            create or edit a campaign (--brief, --event, --since, --channel); no NAME lists them
  draft [ID...] [--campaign C]   draft with your AI tool (default: everyone new in the campaign)
  send ID [--campaign C]     copy the draft and open LinkedIn or Gmail; you press send
  config [KEY [VALUE]]       show or set agent, samples, instructions, gmail_account (@file reads a file)
  mcp [--full]               serve Claude over MCP (stdio); --full also lets it import, tag and edit
  version                    print the version

Data lives in %s (set REPRISE_HOME to move it).
`

func main() {
	desktop.Version = version
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:], os.Stdin, os.Stdout)
	stop()
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "reprise:", err)
		os.Exit(1)
	}
}

// dataDir is where the database lives.
func dataDir() (string, error) {
	if dir := os.Getenv("REPRISE_HOME"); dir != "" {
		return dir, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find a data folder (set REPRISE_HOME): %w", err)
	}
	return filepath.Join(base, "reprise-crm"), nil
}

type command func(ctx context.Context, a *app, args []string) error

var commands = map[string]command{
	"serve": cmdServe, "import": cmdImport, "add": cmdAdd, "edit": cmdEdit, "tag": cmdTag,
	"events": cmdEvents, "list": cmdList, "show": cmdShow, "campaign": cmdCampaign, "draft": cmdDraft,
	"send": cmdSend, "config": cmdConfig, "mcp": cmdMCP, "app": cmdWindow,
}

// app is what every command gets: the store and the terminal.
type app struct {
	st  *store.Store
	in  io.Reader
	out io.Writer
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	dir, err := dataDir()
	if err != nil {
		return err
	}
	if len(args) == 1 && strings.HasPrefix(args[0], "-psn_") {
		args = nil // older macOS adds a process number when the app is opened from Finder
	}
	if len(args) == 0 {
		args = []string{"app"} // double-clicked, or run with no command: open the window
	}
	if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		_, err := fmt.Fprintf(out, usage, dir)
		return err
	}
	if args[0] == "version" {
		_, err := fmt.Fprintln(out, "reprise", version)
		return err
	}
	cmd, ok := commands[args[0]]
	if !ok {
		return fmt.Errorf("unknown command %q (run `reprise help`)", args[0])
	}
	st, err := store.Open(ctx, filepath.Join(dir, "reprise.db"))
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }() // read-mostly; writes are committed per call
	return cmd(ctx, &app{st: st, in: in, out: out}, args[1:])
}
