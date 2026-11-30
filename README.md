# Branchwatch

A terminal dashboard for watching Git repositories, branches, worktrees, and live file diffs. It observes the files and Git state that any editor, developer, or coding tool changes. It does not connect to agents or infer their progress.

## Run

Build with Go 1.26 or later and Git 2.45 or later available on `PATH`:

```sh
make build
./bin/branchwatch                         # dashboard: automatic discovery under home
./bin/branchwatch --root "$HOME/src"       # restrict discovery to src
./bin/branchwatch --repo /path/to/repo --repo /path/to/another
```

The dashboard opens when stdin and stdout are terminals. Piped output defaults to a plain status table. `status --json` emits a versioned snapshot; `watch --json` emits one JSON object per refresh. Errors remain visible, and a failed worktree inspection has a null status rather than appearing clean. A one-shot partial scan exits with status 1; invalid arguments exit with status 2.

## View and navigate

Repositories are collapsible groups. Each checkout is labeled **main** or **linked**, following [Git's documented worktree terminology](https://git-scm.com/docs/git-worktree): the original checkout created by `git init` or `git clone` is the **main worktree**, and additional checkouts registered with `git worktree add` are **linked worktrees**. A **bare repository** is labeled separately. These labels come from Git's worktree inventory, not directory naming or the presence of a `.git` directory. Discovery can start at either kind of worktree and still enumerate all registered worktrees, including ones outside the discovery root.

The repository row also represents its main worktree, showing the repository name, parent directory, `[main]`, checked-out branch, and status on one line. This avoids repeating both the main checkout row and the directory name at the end of its path. Linked worktrees remain indented beneath it with explicit `[linked]` labels. Branch and status take priority over location in narrow panes. A compact main header omits `[main]` and may shorten the repository name to keep its branch and status visible; the selection breadcrumb still names the main worktree explicitly. Select the repository row to view the main worktree’s files and diff; click its `+`/`−` marker or press `z` to expand or collapse linked worktrees. The main row stays first within each group; repository groups and linked children follow the chosen sort order. If a filter hides the main worktree, a plain repository heading supplies context without making that hidden checkout selectable. Collapsing a group retains the selected worktree and shows its kind, branch, and status in the header. Locations are shortened from the left or middle to fit the pane. Long paths retain nearby parent directories; cache paths retain the containing project and `.cache` where space permits. Press `i` to see the full main and selected worktree paths, wrapped to fit the terminal, alongside ownership evidence. The selection breadcrumb shows the repository, kind, checkout path, branch, and selected file. Repository headings show the linked-worktree count when space permits; the status line shows how many linked worktrees are visible out of the total discovered. Ownership or change filters can hide entries. Press `w` to toggle linked worktrees only within your current ownership and change filters. Pressing it again shows main and linked worktrees with those same filters. Use `a` to clear all filters and expand every repository. Empty parent directories under `.worktrees` are not Git worktrees.

Selection uses a solid `▌` marker as well as highlighting. Repository headings use the Nerd Fonts repo Codicon (`nf-cod-repo`). The main worktree shares that repository row; linked worktrees use the worktree Codicon (`nf-cod-worktree`), and bare repositories use the repo icon with a `[bare]` label. The `[linked]` and `[bare]` labels remain explicit; `[main]` appears when there is room, and the main kind is always identified in the selection breadcrumb. Branch names use the branch Codicon (`nf-cod-git_branch`). Repository groups show `−` when expanded and `+` when collapsed; press `z` to toggle them. The navigation icons require a recent Nerd Font; a Mono variant keeps their width to one terminal cell. Files are grouped by directory, with glyphs in index/worktree order, rename paths, and addition/deletion counts for the selected staged or unstaged view. File status uses Nerd Fonts’ Material Design icons: a question circle for untracked, plus circle for added, pencil for modified, minus circle for deleted, a moving file for renamed, overlapping pages for copied, opposing arrows for type changes, and a warning triangle for conflicts. A short minus marks an unchanged side. The index and worktree symbols have separate fixed-width slots; conflicts use a combined warning indicator. Press `?` for the legend. A colored Devicons/Seti/Material icon before the filename identifies the file type; selected rows keep the icon monochrome to preserve the selection highlight. Language files, manifests such as `go.mod` and `Cargo.toml`, configuration, Git files, Dockerfiles, documents, images, archives, and databases have distinct icons. Unknown types use a generic document. Icons come from filename/extension matching without reading file contents. The diff heading repeats the selected file’s type icon, and directory groups use folder icons. Narrow panes prioritize filenames over addition/deletion counts. Counts load asynchronously for the selected worktree; new-file counts appear when its bounded preview is opened. Binary files show a binary label. A missing count means it has not been measured in this view. Search with `/` across all discovered repositories, worktrees, local branches, and **changed files**, including entries hidden by filters. Choosing a result reveals it; a branch without a worktree opens the branch inventory.

| Key | Action |
| --- | --- |
| ← / → or h / l | Move to the adjacent pane; stop at the first and last pane |
| Tab / Shift+Tab | Cycle focused pane |
| 1 / 2 / 3 | Focus worktrees / files / diff |
| ↑ / ↓ or k / j | Move selection or scroll |
| [ / ] | Previous / next file |
| s | Switch staged and unstaged changes |
| v | Switch split and unified diff |
| L (Shift+l) | Toggle columns and navigation above the diff |
| f | Expand the diff to the full terminal |
| n / p | Next / previous diff hunk |
| Shift+Left / Shift+Right | Scroll long diff lines horizontally |
| PageUp / PageDown, g / G | Page or jump to first / last row |
| Space | Pause / resume automatic refresh |
| o | Switch lists: Yours / Other / Uncertain / Excluded / All |
| a | Reset all filters, expand repository groups, and focus worktrees |
| w | Toggle linked worktrees only; preserve ownership and change filters |
| S | Cycle sort: newest updated first / name / path |
| x | In column 1, exclude a Yours worktree or restore an excluded worktree |
| y | In column 1, mark an uncertain repository Yours or undo your manual choice |
| z | Collapse / expand the selected repository group |
| t | Cycle change filters: all / dirty worktrees / conflicts / staged / untracked |
| / | Fuzzy search; type or paste, Up/Down selects, Enter jumps, Esc closes |
| e | Expand / collapse unchanged context in the current diff |
| Ctrl+Left / Ctrl+Right | Resize the focused navigation pane |
| Ctrl+Up / Ctrl+Down | Resize navigation height in the top-navigation layout |
| 0 | Reset pane proportions |
| Mouse | Click tabs, filters, sort, pane titles, entries, and footer actions; wheel scrolls the view under the pointer; drag dividers |
| m / right-click / Menu | Open the action menu; scroll and click an action |
| Shift + wheel / horizontal wheel | Scroll the diff horizontally |
| i | Inspect the selected repository's ownership evidence |
| b | Open branch inventory |
| c | Show the selected worktree's Git configuration and sources |
| r | Refresh now |
| ? / Esc | Show help / return to dashboard |
| q | Quit |

Press `L` (Shift+l) to place worktrees and files side by side across the top, with a full-width diff below. Press it again to return to columns. The selected worktree, file, and focused pane stay selected; Left/Right or `h`/`l` and Tab keep moving through worktrees, files, and diff. Use Up/Down or `k`/`j` to move within a pane. Search accepts these letters as query text; use Up/Down or Ctrl+p/Ctrl+n to select search results. Expanding with `f` and returning preserves the chosen layout.

Split diffs use line numbers on both sides and align adjacent additions and deletions. Chroma highlights code syntax; stronger backgrounds mark changed spans within paired lines in split and unified modes. Syntax is inferred from the filename and available hunk fragments, so missing surrounding source can limit lexical context. Git supplies up to 12 context lines around edits; longer unchanged runs are folded until `e` or a click on the fold row expands them. This expands the loaded patch context, not the entire file. The filename stays in the pane heading and the current hunk header stays pinned when the pane has at least two content rows. Narrow panes use unified layout; `L` or `f` provides more room. New files have addition previews, binary files have a binary indicator, and merge conflicts are compared with the merge base. Renames retain their original paths. Preview input is capped at 512 KiB, with a visible truncation notice.

Submodule entries show commit changes and a dirty-worktree summary. Select the submodule explicitly with `--repo` to inspect its individual files; inline submodule diffs are disabled because child Git processes can otherwise invoke configured diff helpers.

Column 1 defaults to **newest updated first**. Repository groups are ranked by their newest visible worktree, and worktrees are sorted within each group. `S` cycles updated / name / path; name and path sort alphabetically. Initial update times combine the checked-out commit date, checkout-directory and HEAD/index modification times, and timestamps of files already reported as changed by Git. Deleted files use the nearest surviving parent directory. This adds no recursive timestamp scan. Live source events also contribute to recency. Inventory-only repositories use available commit dates without file inspection. Unknown times sort last; equal times retain Git/discovery order. The main checkout remains the group header; this order applies to repository groups and linked children.

The Menu button remains visible at the top right, including in narrow terminals and overlays. It provides mouse access to layout, diff mode, filters, exclusion/ownership, branches, configuration, refresh/pause, help, and quit. Search results open with a click; its footer provides navigation, clearing, and closing. In the branch inventory, click a repository or checked-out branch to open its checkout; unattached branches remain read-only inventory entries. Information views have clickable return titles and scrolling/return footer actions. Diff stage and split/unified labels are clickable; folded context expands when clicked. Click blank space on the separator above the diff to resize stacked navigation. Hold Shift for your terminal’s own text selection where the terminal supports that override. Clipped controls do not activate; the menu keeps those actions reachable.

Selection and diff scroll position survive background refreshes and sort changes, even when the selected entry moves in the list. Both navigation columns have a fixed activity gutter: **●** means observed within 10 seconds, **◐** within one minute, and **○** within five minutes. It becomes blank afterward. Repository headings include activity in visible main/linked worktrees plus repository Git changes, even when collapsed. Linked rows show their own activity; directory headings aggregate their visible files. Selection rails, Git status glyphs, and indentation stay in their existing positions. The selected file's activity age also appears in the status line when space permits.

Activity comes from relevant source filesystem events and differences between live Git observations: staging/status, HEAD/branch, operation/configuration changes, and newly observed or removed worktrees. Startup inventory, cached data, old modification times, and raw Git lock/bookkeeping writes do not mark everything active. Markers report observed activity without identifying which person or tool caused it. Activity is session-local and bounded; Other repositories remain inventory-only. The presentation clock only fades markers and updates ages; it stops when all activity has cooled, never scans Git, and never reorders rows. Updated sorting is reapplied when a fresh snapshot arrives. Mouse scrolling leaves the focused pane and selected worktree/file unchanged; keyboard navigation brings the selection back into view. Switching files invalidates older pending diff results. Pausing stops automatic refresh; explicitly navigating to another file still reads its current contents.

Ordinary source edits refresh only the affected worktrees. They do not rediscover repositories, reassess ownership, rewrite the inventory cache, or rebuild directory watches. The selected diff reloads only when its file or Git context is affected; file statistics refresh for an affected selected worktree. Git metadata and repository configuration changes refresh their dependent repositories, while shared/global configuration and account changes recheck all dependent repositories. Discovery events inspect the affected directory and merge additions/removals into the existing inventory. Directory, configuration, and inventory changes reconcile watch coverage; newly added watches trigger a follow-up observation to close the registration gap.

Startup, manual refresh, resume after pausing, optional reconciliation intervals, and lost/ambiguous event coverage retain full scans. Events received during a scan are merged for the next refresh. Bounded event/request queues fall back to full reconciliation on overflow. Polling remains disabled by default. Automatic discovery retains its existing exclusions and shallow discovery watches; repositories initialized inside an existing unobserved directory may require manual refresh or an explicitly selected root.

In column 1, `x` moves the selected Yours worktree into **Excluded**, hiding it from the ordinary ownership lists. Its sibling worktrees stay visible. Use `o` to reach Excluded and `x` to restore it; **All**, `a`, and search still reveal excluded worktrees. Expand a collapsed repository before excluding a specific worktree. Exclusion changes visibility and does not stop monitoring. The Excluded count is worktrees; ownership-list counts are repositories with at least one non-excluded worktree.

Use `y` on an uncertain repository to mark the whole repository **Yours**. This keeps the current list selected, so it disappears from Uncertain and becomes available in Yours. Press `y` on a manually marked repository to return to automatic classification. The `i` view distinguishes your manual choice from inferred evidence. A manual Yours choice keeps that repository monitored if automatic inference later changes to Other. Exclusions and manual ownership choices survive filter resets and inventory-cache deletion; neither changes Git configuration or repository permissions.

Layout, pane proportions, split/unified mode, context expansion, the focused pane, ownership list, linked-only mode, change filter, sort order, worktree exclusions, and manual Yours choices are saved across restarts. Selection preferences use hashed local repository/worktree identities, so changing a branch name preserves them; moving the repository or worktree to a different path requires setting the preference again. Divider dragging saves on release; keyboard changes save immediately. `0` resets proportions and `a` resets filters. Repository group expansion, search, and activity history are session-local. UI state lives in `${XDG_STATE_HOME:-$HOME/.local/state}/branchwatch/ui.json`, separately from the disposable inventory cache. Writes are atomic and private. Missing state uses the defaults; invalid state or write failures appear in the status line. Pausing, expanded diff, and help/info panels are temporary. Help scrolls with Up/Down and PageUp/PageDown on smaller terminals.

## Startup, caching, and repository ownership

Startup displays a progress bar with separate phases for account verification, directory discovery, repository metadata, ownership checks, and worktree status. Unicode fractional blocks provide eight steps per terminal cell using the existing ANSI/Bubble Tea renderer. Discovery has no known total, so its bar is indeterminate and shows the number of directories inspected and repositories found. Later phases show actual completed/total counts. Progress uses a reserved header row, so background refreshes never shift the panes or change their viewport heights.

An inventory cache under `${XDG_CACHE_HOME:-$HOME/.cache}/branchwatch` makes previously discovered branches and worktrees visible immediately while a full live scan verifies them. Cached rows are labeled, and file changes and ownership are withheld until verified. Cache files are private, written atomically, keyed by the explicit repository/root selection, and expire after seven days. They contain repository/branch/worktree metadata, not working changes, file contents, credentials, or Git configuration. Corrupt or expired inventory is ignored and rebuilt. Cache reads reject special files and symlinks and are bounded to 8 MiB for inventory and 1 MiB for identity; Unix opens are nonblocking. Explicit `--root` and `--repo` selections do not reuse broader discovery caches.

The dashboard restores a repository list previously chosen with `o` or `a`. Otherwise it starts with **Yours** when ownership evidence identifies any repositories, or **All** when none are identified. Press `o` to switch lists, `w` to toggle linked worktrees only within the selected list, or `a` to show all discovered worktrees directly. Explicit `--repo` and `--root` limits still apply. Press `i` for the reasons and evidence behind the selected repository's classification.

- **Yours:** the primary remote belongs to the verified GitHub account, or to an organization where that account has an active administrator role. Repositories with no configured remotes are also inferred as yours when the checkout and shared Git metadata are owned by your current OS account. This local inference works without a hosting account or any commits and is explicitly explained in the ownership view. Filesystem ownership inference currently supports Unix systems.
- **Other:** the primary remote belongs to another namespace on the verified GitHub host, organization membership was checked, and there is no matching authorship or personal-remote evidence.
- **Uncertain:** organization membership without an administrator role; matching authorship without ownership evidence; ambiguous remotes or unconfirmed local filesystem ownership; a different/unverified host; an unavailable account; or conflicting remote evidence.

Evidence combines the primary and other remote URLs, the active GitHub account, organization roles, global/account/effective Git email identities, up to 100 commits across refs, and checkout-directory hints. The primary URL is Git's first fetch URL for `origin`, or for the only remote when there is one. Additional URLs remain supporting evidence. Authorship and directory names do not establish ownership. Remote URLs are local configuration, and the inference does not independently verify repository existence or per-repository permissions.

GitHub identity uses the installed `gh` CLI with its existing authentication. Read-only account and organization-membership queries have five-second timeouts; account results are cached for 15 minutes and invalidated when the active account changes. The watcher observes the exact `gh` account/config files so account switches trigger reassessment, honoring `GH_CONFIG_DIR` and XDG locations. Environment-token overrides do not reuse the disk identity cache. Tokens remain managed by `gh` and are never stored by Branchwatch. `--offline` disables these account queries and account-file watches. Local-only repositories can still be inferred as yours; remote ownership remains uncertain, and live Git monitoring continues for uncertain repositories.

Repositories classified **Other** are **inventory only** by default. Ownership is assessed before inspecting working files: these repositories get no `git status`, file-stat, or diff reads and no recursive source, refs, or index watches. Their lightweight repository/branch/worktree inventory and configuration are reread when a scan happens for another reason or you press `r`; their own file edits, directory creation, and ordinary branch changes do not trigger scans. Exact configuration sources and repository replacement/removal remain watched so ownership can be reassessed. When configuration uses `includeIf.onbranch`, the relevant `HEAD` is also watched because switching branches can change ownership settings. Once a config or account change makes a repository Yours or Uncertain, normal file monitoring resumes. The UI labels these entries and explains why the file/diff panes are inactive.

Use `--repo /path/to/repo` to explicitly monitor an Other repository, including a nested repository within an inventory-only checkout. Yours and Uncertain repositories remain monitored normally. Changing the visible ownership list with `o` changes the view; it does not turn monitoring on for Other repositories.

## Filesystem and Git discovery

With no `--root` or `--repo`, the interactive dashboard searches your home directory for checkouts even when launched inside a repository. This includes hidden source directories such as `.dotfiles` and `.config/nvim`; a current checkout outside home is also included. Status and JSON commands keep repository-local defaults: inside a repository they select it and its registered worktrees, and elsewhere they search home. Git errors other than being outside a repository are reported rather than silently expanding the search. `--root` restricts discovery to the supplied directory; `--repo` selects a repository directly. These explicit options take precedence over automatic selection.

Monitoring is event-driven by default: there is no periodic polling. Relevant filesystem events trigger a debounced refresh after approximately 150 ms of quiet, with a bounded delay during continuous writes. The monitor watches source directories, shared Git metadata, linked-worktree metadata, refs, indexes, and configuration sources, including symlink targets. Discovery-only watches react to directory and Git-marker changes; configuration watches react to the specific config/ignore files. Ordinary writes to unrelated home files, Codex databases, shell history, or sibling application settings do not trigger a refresh.

Startup scans once, then reconciles after establishing watch coverage to catch changes during registration. New watch coverage and watcher errors also trigger recovery scans; unchanged coverage stays idle. Press `r` for a manual refresh. Periodic reconciliation is available explicitly with `--interval 30s`; `--interval 0` disables it (the default).

Watch registration prioritizes known repositories and Git metadata. For discovering new repositories, it initially watches each search root two directory levels deep and the intermediate parents of known checkouts. Newly created directories receive discovery coverage too, so creating a directory and initializing Git later remains observable. Initializing a repository inside an already-existing directory beyond that coverage requires `r` or an explicit `--interval`; the app does not watch every directory under home.

`--root` recursively discovers ordinary repositories, linked worktrees, and bare repositories, stopping at repository boundaries. Git resolves the common directory and enumerates registered worktrees. Duplicate checkouts of the same repository are collapsed. Pass nested repositories explicitly with `--repo`, or use a separate discovery root for them. Discovery does not traverse directory symlinks beneath a root; an explicitly supplied symlink root is resolved.

Dependency/build directories named `node_modules`, `.cache`, `.venv`, `venv`, `target`, `dist`, `build`, `vendor`, or `__pycache__` are skipped during recursive discovery and watch registration. Manual or explicitly enabled periodic scans still detect tracked changes there. Git object and LFS stores are not recursively watched. Watch registration is limited to 16,384 directories; discovery is limited to 50,000 directories per root. Coverage errors remain visible; they do not silently enable polling.

Discovery also skips common package-manager caches and runtimes (`.npm`, `.pnpm-store`, `.rustup`, `.nvm`, `.gradle`, `.m2`, `.nuget`, `.tox`), Python tooling caches, trash, configured XDG cache/data/state roots, and known application storage under home (`.local/share`, `.local/state`, `.var`, `Library`, `AppData`, `snap`, `go/pkg`, Cargo caches, and Codex session/plugin caches). These discovery exclusions do not remove watches from an explicitly selected repository. An explicitly supplied root is searched even when that directory would normally be excluded. Repositories outside home require `--root` or `--repo`; there is no full-disk search.

Git reads system, global, local, included, and worktree configuration. The configuration view shows each entry's scope and source in precedence order. Common repository settings are shown; arbitrary commands, authentication values, and other non-allowlisted values are hidden. HTTP/SSH remote URLs have user information and query/fragment values removed. The application does not edit Git configuration.

## Observation boundaries

- Git commands inspect local state. The application does not fetch, push, stage, commit, create, or delete branches or worktrees. Remote divergence reflects the last fetch performed elsewhere.
- Snapshots have start and observation times; they are not atomic across worktrees. A branch/HEAD change detected during collection produces an explicit retry state. A diff is a subsequent read and may reflect a later filesystem state.
- The file pane shows staged, unstaged, conflicted, and untracked files. The branch inventory is informational; comparison between arbitrary committed revisions is not implemented.
- Git inspection disables external diff/text conversion, configured clean/smudge/process filters, hooks, and signature-verification helpers. Initialized nested submodule filter definitions are included before status/diff inspection; inspection fails if it cannot safely read them, finds a driver name containing `=`, or exceeds 32 levels or 256 repositories. Custom-filter files are compared using their raw working contents. Git 2.45's `--no-lazy-fetch` is required, so missing partial-clone objects produce a local error instead of downloading them.
- Git commands run with optional locks disabled. Terminal control characters from filenames, commits, and file content are escaped. New-file previews stay inside the worktree; symlinks show their target text. Unix previews open without blocking and validate the opened file, preventing a file replaced with a FIFO from hanging the UI. Configuration discovery and Git commands are separate reads; this observer is not a sandbox against another process changing configuration during inspection.
- Watch behavior depends on filesystem notification support. Use manual refresh or opt-in periodic reconciliation for network filesystems, skipped directories, or incomplete watch coverage. Validation has been performed on Linux.

## Development

```sh
make check
make build
```

`internal/monitor` owns Git subprocesses, NUL-delimited parsing, repository discovery, configuration, filesystem notifications, and diff loading. Concurrent worktree inspections are bounded by `--workers` (default 4). `internal/ui` owns terminal state in Bubble Tea's event loop. There are no agent integrations, network services, or persistent application database.

Tests create isolated Git repositories and worktrees to cover renames and unusual paths, staged/unstaged/new-file diffs, missing and detached worktrees, conflicts, unborn repositories, config includes and worktree scopes, filesystem notifications, read-only index behavior, disabled external commands, and terminal rendering.
