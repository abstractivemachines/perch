package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/abstractivemachines/perch/internal/monitor"
	"github.com/abstractivemachines/perch/internal/ui"
	"github.com/charmbracelet/x/term"
)

type paths []string

func (p *paths) String() string     { return fmt.Sprint([]string(*p)) }
func (p *paths) Set(s string) error { *p = append(*p, s); return nil }

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, out, errOut io.Writer) int {
	command := ""
	if len(args) > 0 && len(args[0]) > 0 && args[0][0] != '-' {
		command, args = args[0], args[1:]
	}
	if command == "help" {
		command, args = "", []string{"--help"}
	}
	if command != "" && command != "status" && command != "watch" {
		fmt.Fprintf(errOut, "Unknown command %q. Use perch --help.\n", command)
		return 2
	}
	flags := flag.NewFlagSet("perch", flag.ContinueOnError)
	flags.SetOutput(errOut)
	showVersion := flags.Bool("version", false, "print the version and exit")
	var repos paths
	var roots paths
	flags.Var(&repos, "repo", "select a repository explicitly; repeat for multiple repositories")
	flags.Var(&roots, "root", "limit discovery to this directory instead of automatic selection; repeat for multiple roots")
	jsonOutput := flags.Bool("json", false, "emit JSON snapshots (watch: newline-delimited JSON)")
	offline := flags.Bool("offline", false, "skip GitHub account checks; infer ownership only for local repositories")
	interval := flags.Duration("interval", 0, "optional reconciliation interval; 0 disables polling (default)")
	workers := flags.Int("workers", 4, "maximum concurrent worktree inspections (1–32)")
	flags.Usage = func() {
		fmt.Fprint(errOut, "Perch — watch branches, worktrees, and file diffs.\n\nUsage: perch [watch|status] [flags]\n\nDashboard: discover repositories under home, regardless of launch directory.\nStatus/JSON: current repository when inside one; discover under home otherwise.\nUse --repo or --root to limit either view.\nInteractive dashboard in a terminal, status when piped.\n\n")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(errOut, "Unexpected arguments; pass paths with --repo.")
		return 2
	}
	if *showVersion {
		if _, err := fmt.Fprintf(out, "perch %s\n", version); err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		return 0
	}
	if *workers < 1 || *workers > 32 || (*interval != 0 && (*interval < 250*time.Millisecond || *interval > time.Hour)) {
		fmt.Fprintln(errOut, "Use --workers 1–32 and --interval 0 (no polling), or between 250ms and 1h.")
		return 2
	}
	interactive := term.IsTerminal(os.Stdout.Fd()) && term.IsTerminal(os.Stdin.Fd())
	if command == "" {
		if interactive && !*jsonOutput {
			command = "watch"
		} else {
			command = "status"
		}
	}
	if len(repos) == 0 && len(roots) == 0 {
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		home, _ := os.UserHomeDir()
		targets := monitor.DefaultTargets
		if command == "watch" && !*jsonOutput {
			targets = monitor.DashboardTargets
		}
		repos, roots, err = targets(ctx, cwd, home)
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
	}
	if command == "watch" && !*jsonOutput {
		if !interactive {
			fmt.Fprintln(errOut, "Interactive watch requires a terminal. Use status or watch --json.")
			return 2
		}
		if err := ui.Run(ctx, ui.Options{Paths: repos, Roots: roots, Interval: *interval, Workers: *workers, Offline: *offline}); err != nil {
			fmt.Fprintln(errOut, err)
			if errors.Is(err, ui.ErrNotSaved) {
				return 0
			}
			return 1
		}
		return 0
	}
	var watcher *monitor.Watcher
	var notices <-chan monitor.Notice
	watchWarning := ""
	if command == "watch" {
		var err error
		watcher, err = monitor.NewWatcher(ctx)
		if err != nil {
			watchWarning = err.Error()
		} else {
			notices = watcher.Events
		}
	}
	identityProvider := &monitor.IdentityProvider{}
	identity := monitor.Identity{}
	previous := monitor.Snapshot{}
	request := monitor.RefreshRequest{Full: true}
	for {
		if !*offline && (request.Full || request.Configuration || request.Identity || len(request.Repositories)+len(request.Discovery) > 0) {
			if request.Identity {
				identityProvider.Invalidate()
			}
			identity = identityProvider.Get(ctx)
		}
		result := monitor.RefreshIncremental(ctx, previous, request, repos, roots, *workers, identity, nil, nil)
		snapshot := result.Snapshot
		previous = snapshot
		if ctx.Err() == nil && result.SaveInventory {
			if err := monitor.SaveInventory("", repos, roots, snapshot); err != nil {
				snapshot.Warnings = append(snapshot.Warnings, "Inventory cache: "+err.Error())
			}
		}
		if watcher != nil && result.UpdateWatches {
			watcher.UpdateResult(result, roots)
		}
		if watchWarning != "" {
			snapshot.Warnings = append(snapshot.Warnings, watchWarning)
		}
		if ctx.Err() != nil {
			// An interrupted one-shot scan is partial; watch ends normally on a signal.
			if command == "status" {
				return 1
			}
			return 0
		}
		var err error
		if *jsonOutput {
			err = json.NewEncoder(out).Encode(snapshot)
		} else {
			err = printStatus(out, snapshot)
		}
		if err != nil {
			fmt.Fprintln(errOut, err)
			return 1
		}
		if command == "status" {
			if !snapshot.Complete {
				return 1
			}
			return 0
		}
		var timer *time.Timer
		var tick <-chan time.Time
		if *interval > 0 {
			timer = time.NewTimer(*interval)
			tick = timer.C
		}
		waiting := true
		request = monitor.RefreshRequest{}
		for waiting {
			select {
			case <-ctx.Done():
				if timer != nil {
					timer.Stop()
				}
				return 0
			case <-tick:
				request.Full = true
				waiting = false
			case notice, ok := <-notices:
				if !ok {
					request.Full = true
					notices = nil
					watchWarning = "Filesystem watcher stopped; restart monitoring or enable --interval"
					waiting = false
				} else {
					if notice.HealthChanged {
						watchWarning = notice.Error
					}
					waiting = !notice.Refresh
					if notice.Refresh {
						request = request.Merge(notice.Request)
						if request.Empty() {
							request.Full = true
						}
					}
				}
			}
		}
		if timer != nil {
			timer.Stop()
		}
	}
}

func printStatus(out io.Writer, snapshot monitor.Snapshot) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "BRANCH\tSTATE\tSTAGED\tEDITED\tNEW\tWORKTREE")
	for _, warning := range snapshot.Warnings {
		fmt.Fprintf(w, "warning: %q\n", warning)
	}
	for _, repo := range snapshot.Repositories {
		for _, tree := range repo.Worktrees {
			branch := tree.Branch
			if tree.Detached {
				branch = "(detached)"
			}
			staged, unstaged, untracked := "—", "—", "—"
			if tree.Status != nil {
				staged, unstaged, untracked = fmt.Sprint(tree.Status.Staged), fmt.Sprint(tree.Status.Unstaged), fmt.Sprint(tree.Status.Untracked)
			}
			state := tree.State()
			if repo.InventoryOnly {
				state = "inventory only"
			}
			fmt.Fprintf(w, "%q\t%s\t%s\t%s\t%s\t%q\n", branch, state, staged, unstaged, untracked, tree.Path)
			if tree.Error != "" {
				fmt.Fprintf(w, "error: %q\n", tree.Error)
			}
		}
		for _, err := range repo.Errors {
			fmt.Fprintf(w, "error: %q\n", err)
		}
	}
	return w.Flush()
}
