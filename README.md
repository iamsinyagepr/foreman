# Foreman

A small terminal UI for running several Claude Code agents side by side, each one in its own tab.
It is one Go binary (about 6 MB) with no browser, no Electron or Tauri, and no daemon.

```
 ◆ foreman                                ⠋ 2 running · today $3.12 · 5h 38% · 7d 16%
 1 ⠋ backend 2/5  2 ● manager  3 ○ docs  + ctrl+n
❯ add a slug column to businesses               │ STAGE  Building  ●●●○○  ctrl+s
● Plan:                                          │
  - [x] read the migrations                      │ STATUS  esc stops
  - [~] write 0012_slugs.sql                     │  ⠋ running 1m12s
  ▸ Edit internal/db/migrations/0012_slugs.sql   │  Edit internal/db/migrations/…
    ⎿ The file has been updated                  │
                                                 │ PLAN  2/5
                                                 │  ━━━━━━━━━━━━━━──────────────
```

## Run

```sh
go build -o foreman.exe .
foreman.cmd                   # double-click: opens maximized in Command Prompt
./foreman.exe                 # first tab opens in the current directory
./foreman.exe -dir ../upskale-backend
```

Flags: `-dir` (or just `foreman <folder>`), `-fresh` (ignore saved tabs), `-no-plan` (don't add
the plan system prompt), and `-claude <path>` (use a specific CLI binary). It needs the `claude`
CLI on PATH and signed in.

### From any folder

The first time foreman runs it puts itself on your PATH: it copies itself to
`%LOCALAPPDATA%\Programsoremanoreman.exe` and adds that folder to the user `Path` (no admin
needed). After that, open a new terminal anywhere and type `foreman` (or `foreman <folder>`); the
first tab opens in that folder. Running a newer build or download refreshes the copy on PATH.

- `foreman -install` does it now, or updates the copy (close other foreman windows first).
- `foreman -uninstall` takes it off PATH, deletes the copy, and stops the first-launch install
  (`-install` turns it back on).

Builds run with `go run` or from a temp folder never install themselves. If another `foreman`
earlier on PATH would run instead of the installed one (an old `go build -o` somewhere), the
launch note and `-install` name it, since that copy won't update.

### Updates

Foreman checks GitHub for a newer release when it starts and every 6 hours after that. When one
exists, an **`↑ update vX.Y.Z`** button shows next to the name in the header. Click it, or type
`/update`. Foreman then downloads the new .exe for your machine and checks it against the
release's `SHA256SUMS.txt`. If it matches, Foreman swaps it in for the running one and refreshes
the copy on PATH. The button then reads **`↻ restart for vX.Y.Z`**. Clicking that saves your tabs
and restarts the new version in the same window. It waits until no agent is running and every
file is saved.

- `foreman -update` does the same from the command line, and `foreman -version` prints the
  version.
- `FOREMAN_NO_UPDATE=1` turns the check off.
- Builds from a temp folder never update themselves.

## How it works

Each tab is one Claude Code session. Every message you send starts one
`claude -p --input-format stream-json --output-format stream-json --verbose --permission-prompt-tool stdio --resume <session>` process in that tab's
directory. The tool reads the JSON event stream and shows text, tool calls and tool results. When
the turn ends, the process exits. Because of that:

- **Esc stops a turn.** It kills that turn's process tree, and the session stays resumable.
- **A message sent while the agent is busy is queued.** It runs when the current turn finishes.
- **Agents ask for permission on a card.** When a tool needs approval that the tab's permission
  mode doesn't give (a shell command in `acceptEdits`, an edit in `default`, a file outside the
  project), the turn waits and the message box becomes a **permission card** showing the command
  or the edit:
  `y`/`enter` allow once · `a` always allow (Claude Code's own suggestion, e.g. `Bash(go test *)`,
  saved to the project's `.claude/settings.local.json`, or a mode switch the tab keeps) ·
  `n` deny and let the agent carry on · `esc` deny and stop the turn.
  A tab waiting on you shows `?` in the tab bar, and a note names it if it isn't on screen.
  New tabs default to `acceptEdits`.
- **Agents can ask you questions.** When Claude asks a multiple-choice question (its
  AskUserQuestion tool, often while planning), the message box becomes a **question card**:
  `1`–`9` or a click picks an option (ticks it, for a pick-any question, then `enter`),
  `↑`/`↓` and `enter` work too, `o` types your own answer, and `esc` skips the question so the
  agent carries on with its best guess. Several questions come one after another, and the
  answers go back together.
- **MCP servers can ask you for input too.** When an MCP tool needs something from you mid-turn
  (an MCP "elicitation"), the same card shows it as **MCP · server**, one field at a time: choices
  and yes/no are picked like options, text and numbers are typed straight into the message box
  (numbers are checked), optional fields can be left blank, and `esc` declines. A server that
  wants you to finish something on a web page (signing in, say) gets "open it in the browser"
  and "I've finished there".
- **Closed tabs can still be resumed** in plain Claude Code with `claude --resume <id>`.

## Plan first, then implement

Every task follows one rule, set by the app rather than asked of the agent:

1. **Planning**: a new task (a new tab, `/new`, `/cd`, or `/plan`) runs in Claude Code's **plan
   mode** (`--permission-mode plan`). Plan mode is read-only.
2. **Implementing**: when the planning turn ends, the tab switches to **its own permission mode**
   (accept edits unless you chose another with shift+tab or `/mode`). Press enter on its own to
   implement the plan, or reply to change it first.

Both run at the tab's **effort**: medium unless you set another with `/effort low|medium|high|max`
(`/effort` alone steps to the next level). The message box shows what the next turn runs with,
e.g. `plan · medium effort` while planning, then `acceptEdits · medium effort`. The status line
always ends with the model, mode and effort, each with its key (`alt+m`, `shift+tab`, `alt+e`),
its command and what it is set to now.

## Parallel workers

When a task has parts that don't touch the same code, such as the header, the footer and the nav,
Foreman can run them **at the same time** instead of one after another. In a git repo it offers to
on a **parallel card** that lists the parts. `p` runs them in parallel workers, `enter` does it all
in this tab, and `esc` means not now. The card comes up in two cases:

- **After planning.** Each planning turn is also asked to mark the parts of its plan that could run
  side by side. When it marks them, the card appears as soon as the plan is ready, at no extra cost.
- **While implementing.** When you send a message that looks like several things at once (a list,
  or "update X, and add Y"), a short read-only turn first decides whether the parts really are
  independent. If they aren't, your message runs as usual. If they are, you get the card.

`/parallel` splits on demand, whatever the card would have said. `/parallel off` stops the cards,
and `/parallel on` brings them back.

How a split runs:

1. **Split.** One read-only turn asks the agent to group the plan into up to 4 tasks (`/parallel 6`
   for more, up to 8). Steps that touch the same code or depend on each other stay together. Each
   task gets a title, the files it will change, and a prompt that stands on its own.
2. **Workers.** Each task gets its own **worker tab** in its own **git worktree**, a private copy
   of the folder that includes your uncommitted and untracked files. One worker's half-finished
   edit never breaks another worker's build, and your own folder and git index are left alone. The
   panes switch to show the main tab beside its workers. Workers use the main tab's model,
   permissions and effort, and go straight to implementing.
3. **Reports.** Each worker reports back to the main tab when it finishes, with its summary or
   "failed". The sidebar's Workers card shows each worker's state and the files locked so far. If
   a second worker edits a file another worker already holds, the main tab says so straight away.
4. **Merge and lock.** Once every worker is done, their changes are merged into your folder, one
   worker at a time, with `git merge-file`. Each is compared against the snapshot the workers
   started from, so edits you made in the meantime are kept.
   - Different files, or different parts of one file, combine on their own.
   - A **section two workers both changed** is locked, and nothing is written until you choose.
     The main tab shows a **pick card** with both versions:
     - `1` keeps the first worker's version.
     - `2` keeps the second worker's version.
     - `b` keeps both.
     - `e` keeps both with conflict markers and opens the file so you can edit it.
   - The version you pick owns that section. A third worker that changed it too gets another card
     against what you kept, so the section is never silently overwritten.
5. **Check.** The worktrees are deleted. Worker tabs stay open so you can read their transcripts.
   Press enter on its own in the main tab to have it check that the combined change builds and fits
   together.

`/merge` merges right away and stops any worker still going. `/parallel cancel` (or closing the
main tab) drops the workers and their copies without merging anything. Worktrees live in the data
folder under `worktrees/`. Git work runs in the background, so the screen never freezes while
copies are made or merged.

## What it tracks

| | Where it comes from |
|---|---|
| **Status**: running, idle or error, the current tool, elapsed time | The live event stream |
| **Plan**: checklist with progress, shown in the sidebar and as `2/5` on the tab | Agents are told (through `--append-system-prompt`) to post and update a `- [ ]` checklist. A `TodoWrite` call is read as well if the CLI offers that tool |
| **Stage**: Backlog → Planning → Building → Review → Done | Set by you (`ctrl+s`, `/stage`). The first message moves a tab from Backlog to Building |
| **Usage**: cost, tokens, cache, context size per tab | Each turn's `result` event |
| **Plan limits**: 5-hour and 7-day utilization with reset times | The CLI's `rate_limit_event` |

Every finished turn is appended to `~/.foreman/usage.jsonl`. The usage view (`ctrl+u`)
totals that file by day, model and directory. Tabs, transcripts (the last 600 lines of each) and
the latest limit reading are saved in `~/.foreman/state.json` and restored on the next
launch. Set `FOREMAN_HOME` to store them somewhere else. (Before the app was called foreman it kept them in
`~/.upskale-agents`: the first launch moves that folder, and `UPSKALE_AGENTS_HOME` still works.) Costs are stored as integer
micro-dollars. On a Pro or Max plan the dollar figure is the API-equivalent cost, and the plan-limit
bars are what you are actually using up.

### Sleeping on the limits

Agents don't run your plan into the wall. While a turn runs, every limit reading is checked: once
the 5-hour or weekly limit reaches **98%** (or the CLI reports it as rejected), the running turns are
stopped and their tabs **sleep** until that window resets (plus a minute), shown as `z` on the tab
with the wake time and a countdown in the sidebar. At the reset each tab resumes its own session
with a prompt to carry on from where it stopped, then runs anything you queued while it slept. A
message sent while the limit is spent waits for the reset the same way, and a turn that fails on
the limit sleeps instead of ending in an error. The wake time is saved, so it survives restarting
the app or the computer sleeping. `esc` cancels a sleep; `/wake` continues now.

## Panes

The transcript area shows **1–4 agents at once** (ctrl+g cycles 1 → 2 → 3 → 4, or `/split N`).
Every pane streams live; the focused one has its agent's colored border, and the message box
sends to it. Tab moves focus between panes (or click one), ctrl+t / ctrl+r show the next /
previous tab in the focused pane, alt+1…9 jumps to a tab. The layout is saved with the profile.
On narrow screens 2 panes stack, and the sidebar steps aside at 3–4 panes.

## Select and copy

Foreman uses the mouse for clicks, scrolling and folding, which stops the terminal selecting text
itself, so foreman does the selecting. **Drag** across an agent's transcript or an open file and the text
is highlighted and **copied to the clipboard when you let go**. Dragging past the top or bottom of a
pane scrolls it. A plain click, or any key, clears the selection. From a file you get the file's
own text, with its own line endings. From a transcript you get what's on screen, one line per row.

## Editing files

Files open as tabs next to agents, so an agent and the code it's changing can share the screen.

- **ctrl+f** finds a file in the focused tab's folder (fuzzy match; a path that doesn't exist yet
  creates the file on save). `/open <path>` and `-open <path>` do the same.
- Syntax highlighting for most languages, plus Duet (`.duet`, `.flx`, `.cdsl`).
- **Completion** pops up as you type (↑↓ choose, tab or enter accepts, esc dismisses,
  ctrl+space asks). It comes from the language's server when one is installed (`duet lsp` for
  Duet, `gopls`, `dart language-server`, `typescript-language-server`, `pyright`/`pylsp`), and
  from the file's own words otherwise.
- **Problems** from the language server: a ● in the gutter, the code underlined, a list in the
  sidebar, and the current line's message under the editor.
- **Folding**: ctrl+b folds or unfolds the block at the cursor, F9 folds every inner block (again to
  unfold), and the ▼ / ► beside a line number does the same with a click. A block is a line plus
  the lines indented under it and its closing bracket, so it works for Duet, brace languages and
  Python alike; a folded block shows as `Page( … 12 lines )`, and problems inside it mark its line.
- **Themes**: F12 (or `/theme [name]`) picks the editor's colours: Upskale, Dracula, Monokai,
  One Dark, GitHub Dark, Nord, Tokyo Night, Catppuccin Mocha, Gruvbox, Solarized Dark, Rosé Pine,
  Kanagawa, Doom One or Xcode Dark, each on its own background. The choice is saved.
- **Formatting**: alt+f (or F10) formats the file as one undo step, with the language server's
  formatter (gopls, `duet lsp`), else an installed one (gofmt, prettier, ruff/black, rustfmt),
  else the built-in JSON one.
- Keys in a file: ctrl+s save · ctrl+z / ctrl+y undo / redo · ctrl+k cut line · ctrl+d duplicate ·
  tab / shift+tab indent · home / end · pgup / pgdn · click to place the cursor, wheel to scroll.
  Brackets and quotes close themselves and enter keeps the indentation. ctrl+l moves to the next
  pane (tab indents here). Line endings (LF or CRLF) are kept as the file had them.

From a Duet project, `duet code [file]` opens all of this in a new window at the project's root
(`--here` runs in the current terminal), and `duet dev`'s "Open in a terminal" does the same.
`-project` (which `duet code` passes) keeps each project's tabs in their own profile.

## Prompts from other programs

Another program can hand a running foreman a file or a prompt by writing
`inbox-<profile>.json` in foreman's data folder (`%FOREMAN_HOME%`, else `~/.foreman`). It is read
within a second, deleted, and the window comes to the front. `{"open": "<file>", "line": 12}`
opens a file. A prompt goes to the agent tab already working in `dir`, or to a new tab there:

```json
{ "prompt": "make this bold", "dir": "<folder>", "name": "Storefront",
  "mcpConfig": "<folder>/.claude/studio-mcp.json", "settings": "<folder>/.claude/settings.json",
  "systemPromptFile": "<file>", "build": true }
```

`mcpConfig`, `settings` (passed explicitly, since a folder's own settings aren't read until it is
trusted) and `systemPromptFile` (appended to the system prompt, read again every turn) stay on that
tab for its later turns. `build` skips the plan step, for a small edit that is already pointed at
one place. Upskale Studio's "Prompt at…" menu item uses this: each Studio project has its own
profile (`studio-<project id>`), and if no foreman takes the request within a couple of seconds,
Studio starts one on that profile, which reads the request as it starts.

## Model and permissions

- **ctrl+e** opens a model picker for the focused agent (opus, sonnet, haiku, or a pinned id;
  `/model <id>` for anything else). It applies from the next turn; the conversation carries on.
- The **model, mode and effort chips** on the message box, on each pane's footer and on the status
  line can be **clicked** to step them, as their keys do.
- **shift+tab** cycles permissions: default → acceptEdits → plan (read-only) → bypassPermissions.
  The current model and mode show as chips on the message box and on each pane.
- Anything the mode doesn't allow comes up as a **permission card** (see above) instead of
  failing: `y` once, `a` always, `n` deny, `esc` deny and stop.

## Keys

Chosen to work in the plain Windows console, which drops Ctrl/Alt + arrow keys.

| Key | Action |
|---|---|
| `enter` / `ctrl+j` | send / newline |
| `y` / `a` / `n` | on a permission card: allow once / always allow / deny |
| `1`–`9` / `o` / `esc` | on a question card: pick an option / type your own answer / skip |
| `1` / `2` / `b` / `e` | on a pick card: keep one worker's version / both / both with markers to edit |
| `esc` | stop the focused agent's turn |
| `ctrl+n` / `ctrl+w` | new agent / close tab |
| `ctrl+g` (F4) | number of panes, 1–4 |
| `tab` | next pane (one pane: next tab) |
| `ctrl+t` / `ctrl+r` (F8 / F7) | next / previous tab in the focused pane |
| `alt+1…9` | jump to tab |
| `ctrl+e` (F5) | model picker |
| `alt+m` | next model: default → opus → sonnet → haiku |
| `shift+tab` (F6) | cycle permission mode |
| `alt+e` | next effort: low → medium → high → max |
| `ctrl+s` | advance stage |
| `ctrl+o` (F3) | board: every agent's stage, status, plan and limit use |
| `ctrl+u` (F2) | usage and plan limits |
| `ctrl+p` | toggle sidebar |
| `pgup` / `pgdn`, mouse wheel, `ctrl+b` | scroll / back to bottom |
| click | focus a pane · a tab shows it · `+ new` opens the new-agent form · a model, mode or effort chip steps it (like `alt+m`, `shift+tab`, `alt+e`) |
| drag | select text in a transcript or file: it's copied to the clipboard when you let go |
| F1 | help |
| `ctrl+c` | quit (twice if agents are running); state is saved |

Commands typed into the input: `/name`, `/cd <dir>` (new session), `/model [id]`,
`/mode <default|acceptEdits|plan|bypassPermissions>`, `/effort [low|medium|high|max]`, `/split <1-4>`, `/stage <name|n>`, `/new`,
`/parallel [n|cancel]`, `/merge`, `/clear`, `/plan clear`, `/wake`, `/usage`, `/board`, `/quit`. Any other `/…` is passed to Claude.

Set `FOREMAN_DEBUG=1` to log every key the app receives to `debug.log` in the data folder.

## Icon

`assets/icon.ico` (16–256 px, transparent) and `assets/icon.png` are drawn by
`assets/make-icon.ps1` from the Upskale colour tokens; run it again after changing the design.
The app sets the icon on its console window while it runs, so the title bar and taskbar show it.
It is also built into the Windows `.exe` (for Explorer and shortcuts) from
`rsrc_windows_amd64.syso` and `rsrc_windows_arm64.syso`, which are committed so a plain
`go build` includes it; after changing the icon, run `go generate` to remake them.

## Website

`site/` is the public site: one static `index.html` with its screenshots and icon, nothing to
build. `.github/workflows/pages.yml` publishes it to GitHub Pages on every push to `main` that
changes `site/`: https://iamsinyagepr.github.io/foreman/

## Releases

Bump `appVersion` in `update.go` first: running apps compare it with the latest release's tag.
`powershell -ExecutionPolicy Bypass -File scripts\release.ps1 -Version X.Y.Z` checks the two
match, runs the tests, then builds `dist/foreman-windows-amd64.exe` and
`dist/foreman-windows-arm64.exe` (both with the icon) and `dist/SHA256SUMS.txt`. Upload
them to a GitHub release; the site's download buttons point at the latest one:
`https://github.com/iamsinyagepr/foreman/releases/latest/download/foreman-windows-amd64.exe`.
The .exe isn't code-signed, so Windows SmartScreen warns the first time it runs.

## Tests

```sh
go test ./...                       # parsing, money, and rendering from recorded events
LIVE=1 go test -run Live -v         # drives the real CLI on haiku: resume, ledger, interrupt,
                                    # a permission card, a question card, an MCP input request (with
                                    # FAKE_MCP set), and a plan split into parallel workers
```
