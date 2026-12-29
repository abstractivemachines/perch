# Perch

**See what's changing across all your Git repos, as it happens.**

Perch is a terminal dashboard that sits above your Git repos and worktrees and shows live diffs as you, your editor or your coding agents make changes. Running several agents, each in its own worktree? Leave Perch open in a spare terminal and you'll see which ones are busy, which files they've touched, and how long ago.

It only watches. Perch never commits, pushes, fetches or changes your files, and it doesn't plug into your agents. Apart from an optional read-only GitHub check through `gh`, it just reads what's on disk.

## Why you might like it

- **It finds your repos for you.** Repos under your home folder show up automatically, each with its extra worktrees tucked underneath. (A worktree is another checkout of the same repo in its own folder, so you can have several branches open at once.)
- **The diff is one long scroll.** Pick a worktree and scroll straight through every changed file, split or unified, with syntax highlighting.
- **You can see what's active.** Dots and timers ("12s ago", "2h 15m ago") show which worktrees, files and individual changes moved recently. Press `T` to choose how far back they reach, from the last hour to the last 48.
- **It remembers what it saw.** Press `H` to see what changed over the last 12, 24 or 48 hours, grouped by repo and folder. It only knows about changes made while it was running.
- **It stays out of the way.** There's no polling: Perch updates a moment after files stop changing and sits idle otherwise.

## Try it

Perch is tested on macOS and Linux and needs **Git 2.45+**. Choose either installation option below.

### Install with Go

With **Go 1.26+** installed:

```sh
go install github.com/abstractivemachines/perch/cmd/perch@latest
```

Make sure Go's binary directory is on your `PATH`: `$(go env GOPATH)/bin` (usually `~/go/bin`), or the directory in `go env GOBIN` if you've set one.

### Install with Homebrew

```sh
brew install abstractivemachines/tap/perch
```

Homebrew installs Go to build Perch and Git to run it.

Check your installed version with `perch --version`.

### Run it

Two optional extras: a [Nerd Font](https://www.nerdfonts.com/) in your terminal (without one, the icons show up as boxes), and the GitHub CLI (`gh`), signed in, so Perch can tell your repos apart from everyone else's.

```sh
perch
```

Perch opens right away and scans your home folder, with a progress bar at the top while it searches. Now edit a file in one of your repos: a moment later that repo jumps to the top of the list with a fresh dot. Select it and your change is right there in the diff.

Don't see a repo, or it shows up without a diff? Press `a` to show everything, or `o` to switch between the *Yours*, *Uncertain* and *Other* lists. Perch doesn't read diffs for repos it files under *Other* (more on that [below](#good-to-know)). Press `?` any time for help, and `q` to quit (hit Esc first if you're typing in the search box).

Want a quicker start or a narrower view? Point Perch at just the folders you care about:

```sh
perch --root ~/src                          # only look under ~/src
perch --repo ~/src/app --repo ~/src/api      # just these repos
```

## Finding your way around

The screen has three panes: **worktrees**, **files**, and the **diff**. The mouse works everywhere: click, scroll, drag the dividers, or click `m menu` in the top-right corner for a list of actions and their keys. In a narrow window (under 60 columns, such as a split beside your editor) the panes stack on top of each other instead, and the one you're in gets the most room. These keys cover most of what you'll do:

| Key | What it does |
| --- | --- |
| `↑` `↓` or `j` `k` | Move or scroll |
| `←` `→` or `h` `l` | Switch panes (`Tab` works too) |
| `/` | Search repos, branches and changed files |
| `[` `]` | Previous / next file in the diff |
| `n` `p` | Next / previous change |
| `s` | Switch between staged and unstaged changes |
| `v` | Switch between split and unified diff |
| `f` | Make the diff full screen |
| `T` | Change how far back the dots and timers reach: 1, 4, 12, 24 or 48 hours |
| `H` | Open activity history |
| `o` | Switch lists: Yours, Other, Uncertain, Excluded, All |
| `a` | Show everything and clear filters |
| `r` | Refresh now (`Space` pauses automatic updates) |
| `?` / `q` | Help / quit |

Your layout, filters, sort order and time scale are remembered between runs.

## Using it from scripts

Perch also has a plain mode for scripts and quick checks:

```sh
perch status          # a table of worktrees and their state
perch status --json   # the same, as JSON
perch watch --json    # a snapshot now, then a new one whenever something changes
```

Run inside a repo, these look at just that repo and its worktrees; anywhere else, they scan your home folder like the dashboard does. If you pipe `perch` somewhere without a command, you get the `status` table instead of the dashboard.

Two flags worth knowing:

- `--offline` skips the GitHub check.
- `--interval 30s` adds a full rescan every 30 seconds, which helps on network drives where file events don't arrive.

## Good to know

- **What it saves.** Settings and a 48-hour activity log go in `~/.local/state/perch`, and a throwaway cache in `~/.cache/perch` (or wherever `XDG_STATE_HOME` and `XDG_CACHE_HOME` point). It keeps file paths, times, repo and branch names, and fingerprints of changed lines (plus, if you use `gh`, your GitHub login, org roles, and your permission on the org repos you have checked out), but never file contents or diffs.
- **Other people's repos are just listed.** For repos filed under *Other*, Perch shows branches and worktrees but doesn't read their files. Pass one with `--repo` if you want its diffs.
- **It's careful with repos you don't trust.** Perch switches off Git hooks, external diff tools and clean/smudge filters while it reads a repo, so reading a repo doesn't run the programs its settings point to.
- **Ignored and dependency folders are skipped.** Anything a repo's `.gitignore` ignores isn't watched, so builds and test runs don't keep Perch busy, and `node_modules`, `target`, `.venv` and friends aren't searched for repos or watched either. On a Mac, `~/Music`, `~/Movies` and `~/Pictures` aren't searched; to include a repo kept there, run `perch --root ~ --repo <path>`. If something isn't updating, press `r`.

Want the full details on every view, key, flag and limit? See the [reference](docs/reference.md).

## Contributing

To build from a checkout, you'll need **Go 1.26+**, **Git 2.45+** and `make`:

```sh
mkdir -p "$HOME/src/abstractivemachines"
git clone https://github.com/abstractivemachines/perch.git "$HOME/src/abstractivemachines/perch"
cd "$HOME/src/abstractivemachines/perch"
make check   # tests with the race detector, plus go vet
make build   # builds ./bin/perch
./bin/perch
```

The code is split in two: `internal/monitor` talks to Git and the filesystem, and `internal/ui` is the terminal app, built on Bubble Tea.

## License

Perch is MIT licensed. See [LICENSE](LICENSE).
