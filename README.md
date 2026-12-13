# reprise-crm

Keep the conversation going with the people you meet. Import the people you met at an event or on
LinkedIn. Your own AI tool drafts each follow-up in your voice, and you send it yourself. Nothing is
ever sent automatically.

- **Local and private.** One app, and your data stays on your computer in a SQLite file.
- **Works with Claude.** Connect Claude Desktop or Claude Code from Settings, then ask Claude to draft
  your follow-ups: the drafts appear in your queue as it writes them.
- **Or your own AI tool.** "Draft all" runs Claude Code, Codex, Gemini CLI, Antigravity (`agy`),
  OpenCode, or any command that reads a prompt and prints a reply.
- **Campaigns.** Write to a group with one shared brief, such as "great meeting you in Paris" or "happy
  holidays". Each person still gets a message written for them.
- **Within LinkedIn's terms.** Reprise copies the draft and opens their profile. You paste the message
  and press send. Email opens a prefilled Gmail window, with anyone in the contact's CC field copied.

## Install

On a Mac with Homebrew, this installs Reprise.app and the `reprise` command:

```sh
brew install --cask dan2k3k4/tap/reprise-crm
```

Had reprise 0.2 or older from Homebrew? Run `brew reinstall --cask dan2k3k4/tap/reprise-crm` once to get
the app; from then on it updates itself.

Or download it from the [Releases](https://github.com/dan2k3k4/reprise-crm/releases) page: the macOS
zip holds Reprise.app (macOS 13 or later); Windows and Linux get the program in an archive (on Linux
it needs GTK 4 and WebKitGTK 6.0). Reprise isn't signed by Apple or
Microsoft yet, so the first time you open it:

- **macOS:** open it, press Done, then go to System Settings, Privacy & Security, and press Open Anyway.
- **Windows:** press More info, then Run anyway.

The app keeps itself up to date: it downloads new versions in the background and installs them when
you quit (turn this off in Settings). Updates are checked against a signature from the release, so only
official builds install.

Or build it yourself (Go, Node.js, and on Linux the GTK and WebKitGTK dev packages):

```sh
make app          # → dist/Reprise.app on macOS
make build        # → bin/reprise
```

## Use

Open the app, or use the same program from a terminal:

```sh
reprise                                          # open the app
reprise serve                                    # or use it in your browser on http://localhost:8765
reprise import badge-scans.csv --event "Drupal AI Summit Paris"
reprise import Connections.csv                   # LinkedIn export; merges people you already have
reprise tag 7 12 --event "Drupal AI Summit Paris" # met them there too
reprise campaign "Christmas 2026" --since 2026-01-01 --brief "Happy holidays. Mention what we shipped this year."
reprise draft --campaign "Christmas 2026"        # everyone still new in the campaign, 4 at a time
reprise send 12 --campaign "Christmas 2026"      # copy and open LinkedIn, or open Gmail
reprise config agent codex                       # or claude, gemini, agy, opencode, or any command
reprise config samples @my-sent-messages.md      # your writing voice
```

### With Claude

In Settings, press **Connect to Claude Desktop** (Claude asks you to install the reprise extension) or
**Connect to Claude Code**. Then ask, for example, "draft follow-ups for everyone new in my Paris
campaign". Claude reads the same brief and writing voice the app uses and saves each draft to your
queue. It never sends anything, and it won't replace a draft you've edited unless you ask.

Claude Desktop can find people, read and save drafts, and add notes. Claude Code can also import CSVs,
tag people, and change contacts and campaigns. By hand: `claude mcp add reprise -- reprise mcp --full`.

To get your LinkedIn connections, go to Settings, then Data privacy, then Get a copy of your data, and
choose Connections. LinkedIn emails you a zip that contains `Connections.csv`.

Contacts save as you type. Every change keeps the value it replaced, whoever made it (you, Claude or an
import): open **Earlier values** on a contact to restore one. Skipping someone only skips them in that
campaign. The app works from the keyboard: press `?` to see the shortcuts.

Your data is stored in your system's config folder (`~/Library/Application Support/reprise-crm` on
macOS). Set `REPRISE_HOME` to store it somewhere else.

## Develop

```sh
make check   # lint (Go + TypeScript), tests with a coverage floor, vulnerability scans, browser tests
make e2e     # just the browser tests: the real app in Chrome (Playwright)
make fmt     # gofumpt/goimports and Biome
make run     # build and serve
```

| Layer | Tools |
|---|---|
| Go | `golangci-lint` v2 (see `.golangci.yml`): staticcheck, gocritic, revive, gosec, complexity and length limits, duplication, modernize, `//nolint` must give a reason. Formatting: gofumpt and goimports |
| TypeScript | `strict` and every extra strictness flag in `web/tsconfig.json`; Biome lint (recommended rules) and formatting |
| Tests | `go test -race`, coverage counted across packages; CI fails below 82% and runs the tests on Linux, macOS and Windows. Playwright drives the built app in Chrome (`web/e2e`) |
| Security | `govulncheck`, `npm audit`, Dependabot for Go, npm and the SHA-pinned GitHub Actions |

Releases: push a signed `v*` tag. The release workflow builds the app on macOS (universal), Linux and
Windows (amd64 and arm64) with `build/package.sh`, publishes the release, and updates the Homebrew cask.

```
cmd/reprise        CLI commands, `serve`, and the desktop window (Wails)
internal/mcpserver MCP tools for Claude Desktop and Claude Code
internal/desktop   opening links, the clipboard, connecting Claude
internal/update    signed automatic updates
internal/store     SQLite: contacts, event tags, campaigns, messages, settings
internal/importer  CSV import (badge scans, LinkedIn)
internal/compose   AI tool presets, prompt, send links
internal/server    JSON API and security checks (localhost only, same-origin, CSP)
web/               static HTML/CSS and the TypeScript app, embedded in the binary
build/             app icon, Info.plist and the packaging script
```

## License

MIT
