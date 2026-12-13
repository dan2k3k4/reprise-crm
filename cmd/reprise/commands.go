package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dan2k3k4/reprise-crm/internal/compose"
	"github.com/dan2k3k4/reprise-crm/internal/desktop"
	"github.com/dan2k3k4/reprise-crm/internal/importer"
	"github.com/dan2k3k4/reprise-crm/internal/mcpserver"
	"github.com/dan2k3k4/reprise-crm/internal/server"
	"github.com/dan2k3k4/reprise-crm/internal/store"
	"github.com/dan2k3k4/reprise-crm/web"
)

// workers is how many drafts run at once when drafting a whole campaign.
const workers = 4

// parse parses flags anywhere in args (the flag package stops at the first positional argument)
// and returns the positional arguments.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, fmt.Errorf("%s: %w", fs.Name(), err)
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func ids(args []string) ([]int64, error) {
	out := make([]int64, 0, len(args))
	for _, a := range args {
		id, err := strconv.ParseInt(a, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%q is not a contact id", a)
		}
		out = append(out, id)
	}
	return out, nil
}

func oneID(args []string) (int64, error) {
	if len(args) != 1 {
		return 0, errors.New("give exactly one contact id")
	}
	list, err := ids(args)
	if err != nil {
		return 0, err
	}
	return list[0], nil
}

// strings collects a repeatable flag.
type stringList []string

func (s *stringList) String() string     { return strings.Join(*s, ", ") }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

// fieldFlags registers --first-name, --email, ... and returns the ones that were set.
func fieldFlags(fs *flag.FlagSet) func() store.Fields {
	values := map[string]*string{}
	for _, name := range store.ContactFields {
		values[name] = fs.String(strings.ReplaceAll(name, "_", "-"), "", name)
	}
	return func() store.Fields {
		out := store.Fields{}
		fs.Visit(func(f *flag.Flag) {
			if v, ok := values[strings.ReplaceAll(f.Name, "-", "_")]; ok {
				out[strings.ReplaceAll(f.Name, "-", "_")] = *v
			}
		})
		return out
	}
}

func cmdServe(ctx context.Context, a *app, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	port := fs.Int("port", 8765, "port to listen on")
	noOpen := fs.Bool("no-open", false, "don't open the browser")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	handler, err := server.New(a.st, web.Files)
	if err != nil {
		return err
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(*port))
	// WriteTimeout outlasts the 5-minute draft limit in compose.Run.
	srv := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second, WriteTimeout: 6 * time.Minute}
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	listening := *port
	if a, ok := ln.Addr().(*net.TCPAddr); ok {
		listening = a.Port // the real port when --port 0
	}
	url := fmt.Sprintf("http://localhost:%d", listening)
	fmt.Fprintf(a.out, "reprise is running on %s (Ctrl+C to stop)\n", url)
	if !*noOpen {
		if err := desktop.OpenURL(ctx, url); err != nil {
			fmt.Fprintln(a.out, "open this link:", url)
		}
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdown) // best effort on Ctrl+C
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}

func cmdImport(ctx context.Context, a *app, args []string) error {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	event := fs.String("event", "", "tag everyone in the file with this event")
	files, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(files) != 1 {
		return errors.New("give one CSV file")
	}
	f, err := os.Open(files[0])
	if err != nil {
		return fmt.Errorf("open CSV: %w", err)
	}
	defer func() { _ = f.Close() }() // read-only
	res, err := importer.Import(ctx, a.st, f, *event)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(a.out, "added %d, merged into existing %d, skipped %d (no name or email)\n",
		res.Added, res.Merged, res.Skipped)
	return err
}

func cmdAdd(ctx context.Context, a *app, args []string) error {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fields := fieldFlags(fs)
	var events stringList
	fs.Var(&events, "event", "tag with an event (repeatable)")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	id, created, err := a.st.Add(ctx, fields(), events)
	if err != nil {
		return err
	}
	if created {
		_, err = fmt.Fprintf(a.out, "added #%d\n", id)
	} else {
		_, err = fmt.Fprintf(a.out, "merged into existing #%d\n", id)
	}
	return err
}

func cmdEdit(ctx context.Context, a *app, args []string) error {
	fs := flag.NewFlagSet("edit", flag.ContinueOnError)
	fields := fieldFlags(fs)
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	id, err := oneID(rest)
	if err != nil {
		return err
	}
	if err := a.st.Update(ctx, id, fields()); err != nil {
		return err
	}
	return a.show(ctx, id, "")
}

func cmdTag(ctx context.Context, a *app, args []string) error {
	fs := flag.NewFlagSet("tag", flag.ContinueOnError)
	event := fs.String("event", "", "event name (required)")
	remove := fs.Bool("remove", false, "remove the tag instead")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	list, err := ids(rest)
	if err != nil {
		return err
	}
	if err := a.st.Tag(ctx, list, *event, *remove); err != nil {
		return err
	}
	verb := "tagged"
	if *remove {
		verb = "untagged"
	}
	_, err = fmt.Fprintf(a.out, "%s %d contact(s): %s\n", verb, len(list), *event)
	return err
}

func cmdMCP(ctx context.Context, a *app, args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	full := fs.Bool("full", false, "also allow importing, tagging, and changing contacts and campaigns")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	return mcpserver.Run(ctx, a.st, version, *full, a.in, a.out)
}

func cmdEvents(ctx context.Context, a *app, _ []string) error {
	events, err := a.st.Events(ctx)
	if err != nil {
		return err
	}
	for _, e := range events {
		if _, err := fmt.Fprintf(a.out, "%5d  %s\n", e.Count, e.Name); err != nil {
			return err
		}
	}
	return nil
}

func cmdList(ctx context.Context, a *app, args []string) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	var f store.Filter
	fs.StringVar(&f.Campaign, "campaign", "", "a campaign's audience")
	fs.StringVar(&f.Event, "event", "", "only people tagged with this event")
	fs.StringVar(&f.Status, "status", "", "new, drafted, sent or skipped")
	fs.StringVar(&f.Search, "search", "", "match name, email, company, title or notes")
	if _, err := parse(fs, args); err != nil {
		return err
	}
	rows, _, err := a.st.Query(ctx, f)
	if err != nil {
		return err
	}
	for i := range rows {
		r := &rows[i]
		where := strings.Join(r.Events, ", ")
		if where == "" {
			where = r.ConnectedOn
		}
		if _, err := fmt.Fprintf(a.out, "%5d  %-8s %-28.28s %-24.24s %s\n", r.ID, r.Status, r.Name(), r.Company, where); err != nil {
			return err
		}
	}
	return nil
}

func cmdShow(ctx context.Context, a *app, args []string) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	campaign := fs.String("campaign", "", "show the message for this campaign")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	id, err := oneID(rest)
	if err != nil {
		return err
	}
	return a.show(ctx, id, *campaign)
}

func (a *app) show(ctx context.Context, id int64, campaign string) error {
	r, err := a.st.Get(ctx, id, campaign)
	if err != nil {
		return err
	}
	a.printRow(&r)
	return nil
}

func (a *app) printRow(r *store.Row) {
	header := fmt.Sprintf("#%d %s [%s]", r.ID, r.Name(), r.Status)
	if r.Campaign != "" {
		header += " in " + r.Campaign
	}
	lines := []string{header}
	for _, kv := range [][2]string{
		{"email", r.Email},
		{"also to", r.AlsoTo},
		{"cc", r.CC},
		{"title", r.Title},
		{"company", r.Company},
		{"linkedin", r.LinkedInURL},
		{"connected on", r.ConnectedOn},
		{"events", strings.Join(r.Events, ", ")},
		{"notes", r.Notes},
		{"context", r.Context},
		{"channel", r.Channel},
		{"last contacted", r.LastContacted},
	} {
		if kv[1] != "" {
			lines = append(lines, "  "+kv[0]+": "+kv[1])
		}
	}
	if r.Draft != "" {
		lines = append(lines, "", r.Draft, "")
	}
	_, _ = fmt.Fprintln(a.out, strings.Join(lines, "\n")) // terminal output; nothing useful to do on failure
}

func cmdCampaign(ctx context.Context, a *app, args []string) error {
	fs := flag.NewFlagSet("campaign", flag.ContinueOnError)
	brief := fs.String("brief", "", "what every message should say")
	event := fs.String("event", "", "audience: contacts tagged with this event")
	since := fs.String("since", "", "audience: connected (or added) on or after YYYY-MM-DD")
	channel := fs.String("channel", "", "default channel: linkedin or email")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return a.listCampaigns(ctx)
	}
	c, err := a.st.Campaign(ctx, rest[0])
	if err != nil {
		return err
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "brief":
			c.Brief = *brief
		case "event":
			c.Event = *event
		case "since":
			c.Since = *since
		case "channel":
			c.Channel = *channel
		}
	})
	if _, err := a.st.SaveCampaign(ctx, c); err != nil {
		return err
	}
	_, total, err := a.st.Query(ctx, store.Filter{Campaign: c.Name, Limit: 1})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(a.out, "%s: %d people in the audience\n", c.Name, total)
	return err
}

func (a *app) listCampaigns(ctx context.Context) error {
	camps, err := a.st.Campaigns(ctx)
	if err != nil {
		return err
	}
	for _, c := range camps {
		_, total, err := a.st.Query(ctx, store.Filter{Campaign: c.Name, Limit: 1})
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(a.out, "%s (%d people)\n  %s\n", c.Name, total, c.Brief); err != nil {
			return err
		}
	}
	return nil
}

func cmdDraft(ctx context.Context, a *app, args []string) error {
	fs := flag.NewFlagSet("draft", flag.ContinueOnError)
	campaign := fs.String("campaign", "", "campaign to draft for")
	channel := fs.String("channel", "", "linkedin or email (default: per contact)")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	list, err := ids(rest)
	if err != nil {
		return err
	}
	if len(list) == 0 && *campaign != "" {
		rows, _, err := a.st.Query(ctx, store.Filter{Campaign: *campaign, Status: "new"})
		if err != nil {
			return err
		}
		for i := range rows {
			list = append(list, rows[i].ID)
		}
	}
	if len(list) == 0 {
		return errors.New("give contact ids, or a --campaign with new contacts in it")
	}
	fmt.Fprintf(a.out, "drafting %d message(s), %d at a time...\n", len(list), workers)
	return a.draftAll(ctx, list, *campaign, *channel)
}

// draftAll drafts in parallel and prints each result as it lands; it returns the failures joined.
func (a *app) draftAll(ctx context.Context, list []int64, campaign, channel string) error {
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	queue := make(chan int64)
	for range workers {
		wg.Go(func() {
			for id := range queue {
				row, err := compose.Draft(ctx, a.st, id, campaign, channel)
				mu.Lock()
				if err != nil {
					errs = append(errs, fmt.Errorf("#%d: %w", id, err))
				} else {
					a.printRow(&row)
				}
				mu.Unlock()
			}
		})
	}
	for _, id := range list {
		queue <- id
	}
	close(queue)
	wg.Wait()
	return errors.Join(errs...)
}

func cmdSend(ctx context.Context, a *app, args []string) error {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	campaign := fs.String("campaign", "", "campaign the message belongs to")
	rest, err := parse(fs, args)
	if err != nil {
		return err
	}
	id, err := oneID(rest)
	if err != nil {
		return err
	}
	r, err := a.st.Get(ctx, id, *campaign)
	if err != nil {
		return err
	}
	if r.Draft == "" {
		return fmt.Errorf("no draft yet: run `reprise draft %d`", id)
	}
	settings, err := compose.LoadSettings(ctx, a.st)
	if err != nil {
		return err
	}
	target := compose.SendURL(&r, settings.GmailAccount)
	if target == "" {
		return errors.New("no email address or LinkedIn profile URL for this contact")
	}
	// with no clipboard or browser to hand it to (a server, say), print it instead
	if r.Channel != compose.ChannelEmail {
		if err := desktop.CopyText(ctx, r.Draft); err != nil {
			fmt.Fprintf(a.out, "copy this message:\n\n%s\n\n", r.Draft)
		} else {
			fmt.Fprintln(a.out, "draft copied: on their profile, click Message and paste")
		}
	}
	if err := desktop.OpenURL(ctx, target); err != nil {
		fmt.Fprintln(a.out, "open this link:", target)
	}
	fmt.Fprint(a.out, "sent? [y/N] ")
	answer, _ := bufio.NewReader(a.in).ReadString('\n') // EOF counts as "no"
	if strings.EqualFold(strings.TrimSpace(answer), "y") {
		_, err := a.st.MarkSent(ctx, id, *campaign, time.Now())
		return err
	}
	return nil
}

func cmdConfig(ctx context.Context, a *app, args []string) error {
	s, err := compose.LoadSettings(ctx, a.st)
	if err != nil {
		return err
	}
	fields := map[string]*string{
		"agent": &s.Agent, "samples": &s.Samples, "instructions": &s.Instructions, "gmail_account": &s.GmailAccount,
	}
	switch len(args) {
	case 0:
		fmt.Fprintf(a.out, "agent: %s (in use: %s)\ninstructions: %s\nsamples: %d characters\ngmail_account: %s\n",
			s.Agent, s.AgentCommand(), s.Instructions, len(s.Samples), s.GmailAccount)
		for _, p := range compose.Presets {
			fmt.Fprintf(a.out, "  preset %-9s %s\n", p.Name, p.Command)
		}
		return nil
	case 2:
		ptr, ok := fields[args[0]]
		if !ok {
			return fmt.Errorf("unknown setting %q: use agent, samples, instructions or gmail_account", args[0])
		}
		value, err := configValue(args[1])
		if err != nil {
			return err
		}
		*ptr = value
		return compose.SaveSettings(ctx, a.st, s)
	default:
		return errors.New("usage: reprise config [agent|samples|instructions|gmail_account VALUE]")
	}
}

// configValue reads @path values from a file; a preset name expands to its command.
func configValue(v string) (string, error) {
	if path, ok := strings.CutPrefix(v, "@"); ok {
		b, err := os.ReadFile(path) //nolint:gosec // G304: the user names their own file
		if err != nil {
			return "", fmt.Errorf("read %s: %w", path, err)
		}
		return string(b), nil
	}
	for _, p := range compose.Presets {
		if p.Name == v {
			return p.Command, nil
		}
	}
	return v, nil
}
