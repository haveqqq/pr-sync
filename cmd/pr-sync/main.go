// Command pr-sync keeps many open pull requests healthy from one terminal.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/haveqqq/pr-sync/internal/core"
	"github.com/haveqqq/pr-sync/internal/ui"
)

const usage = `pr-sync — keep your open pull requests healthy

usage:
  pr-sync status   [--json] [--limit N] [--no-color]
  pr-sync discover [--repos FILE] [--label L1,L2] [--limit N] [--json] [--no-color]
  pr-sync ui       [--port N] [--host HOST] [--limit N] [--interval 30s] [--repos FILE]
  pr-sync checkout <owner/repo#n> [--repos-root DIR] [--path DIR] [--json]
  pr-sync rebase   <owner/repo#n> [--repo PATH] [--dry-run] [--yes]
  pr-sync sync-fork [--repo PATH] [--branch BRANCH] [--dry-run] [--yes]

exit codes: 0 ok, 1 refused/failed, 2 usage, 3 rebase conflict (aborted)
`

// Exit codes shared with the shell.
const (
	exitOK       = 0
	exitFailed   = 1
	exitUsage    = 2
	exitConflict = 3
)

// ghRunner is the seam tests replace to run the CLI without network access.
var ghRunner core.Runner = core.ExecRunner{Name: "gh"}

// configPath is the seam tests replace to read a throwaway config file.
var configPath = core.DefaultConfigPath()

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return exitUsage
	}
	ctx := context.Background()
	switch args[0] {
	case "status":
		return runStatus(ctx, args[1:], stdout, stderr)
	case "discover":
		return runDiscover(ctx, args[1:], stdout, stderr)
	case "ui":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		return runUI(ctx, args[1:], stdout, stderr)
	case "checkout":
		return runCheckout(ctx, args[1:], stdout, stderr)
	case "rebase":
		return runRebase(ctx, args[1:], stdout, stderr)
	case "sync-fork":
		return runSyncFork(ctx, args[1:], stdout, stderr)
	case "-h", "--help", "help":
		fmt.Fprint(stdout, usage)
		return exitOK
	}
	fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
	return exitUsage
}

// ---------- status ----------

func runStatus(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "emit structured JSON")
	limit := fs.Int("limit", 50, "maximum number of open PRs to inspect")
	noColor := fs.Bool("no-color", false, "disable ANSI colors")
	filter := fs.String("filter", "all", "only show one risk bucket: all, conflict, ci-failing, changes-requested, behind, waiting, unverified")
	sortCol := fs.String("sort", "", "sort column: repo, number, updated, behind (default: risk order)")
	desc := fs.Bool("desc", false, "reverse the --sort column")
	pos, err := parsePermuted(fs, args)
	if err != nil {
		return exitUsage
	}
	if len(pos) > 0 {
		fmt.Fprintf(stderr, "status takes no positional arguments, got %q\n", pos[0])
		return exitUsage
	}
	key, err := core.ParseFilterKey(*filter)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return exitUsage
	}
	col, err := core.ParseSortColumn(*sortCol)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return exitUsage
	}

	coll, err := core.Collect(ctx, ghRunner, core.CollectOptions{Limit: *limit, Now: time.Now()})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return exitFailed
	}
	coll.Rows = core.FilterRows(coll.Rows, key)
	if !*asJSON {
		core.SortRowsBy(coll.Rows, col, *desc)
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(coll); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return exitFailed
		}
		return exitOK
	}
	renderTable(stdout, coll, !*noColor && colorAllowed(stdout))
	return exitOK
}

func renderTable(w io.Writer, coll core.Collection, color bool) {
	ui := painter{on: color}
	now := time.Now()

	refW := len("REF")
	for _, r := range coll.Rows {
		if n := displayWidth(r.Ref.Short()); n > refW {
			refW = n
		}
	}
	if refW > 32 {
		refW = 32
	}
	const (
		titleW  = 40
		confW   = 8
		ciW     = 7
		revW    = 8
		behindW = 6
		waitW   = 10
		lastW   = 16
	)

	fmt.Fprintf(w, "%s  %s  %s  %s  %s  %s  %s  %s  %s\n",
		pad("REF", refW), pad("TITLE", titleW), pad("CONFLICT", confW),
		pad("CI", ciW), pad("REVIEW", revW), pad("BEHIND", behindW),
		pad("WAITING", waitW), pad("LAST", lastW), "UPDATED")

	for _, r := range coll.Rows {
		title := truncate(r.Title, titleW)
		if r.Error != "" {
			title = truncate(r.Title, titleW)
		}
		behind := "?"
		if r.Behind >= 0 {
			behind = fmt.Sprint(r.Behind)
		}
		fmt.Fprintf(w, "%s  %s  %s  %s  %s  %s  %s  %s  %s\n",
			pad(r.Ref.Short(), refW),
			pad(title, titleW),
			ui.padConf(pad(r.Conflict.Label(), confW), r.Conflict),
			ui.padCI(pad(r.CI.Label(), ciW), r.CI),
			ui.padReview(pad(r.Review.Label(), revW), r.Review),
			ui.padBehind(pad(behind, behindW), r.Behind),
			ui.padWaiting(pad(r.WaitingOn.Label(), waitW), r.WaitingOn),
			pad(lastActivity(r, now), lastW),
			core.HumanAgo(now, r.Updated))
	}

	fmt.Fprintf(w, "\n%s\n", summary(coll))
	if len(coll.Errors) > 0 {
		fmt.Fprintf(w, "\n%s\n", ui.red(fmt.Sprintf("%d PR(s) could not be fully checked:", len(coll.Errors))))
		for _, e := range coll.Errors {
			fmt.Fprintf(w, "  %s: %s\n", e.Ref, e.Error)
		}
	}
}

func summary(coll core.Collection) string {
	s := core.Summarize(coll.Rows)
	label := "PRs"
	if s.Open == 1 {
		label = "PR"
	}
	line := fmt.Sprintf("%d open %s: %d conflict · %d CI failing · %d changes requested · %d behind · %d waiting",
		s.Open, label, s.Conflict, s.CIFailing, s.Changes, s.Behind, s.Waiting)
	if s.CIBlocked > 0 {
		line += fmt.Sprintf(" · %d CI blocked on someone else", s.CIBlocked)
	}
	return line
}

// lastActivity renders the newest comment/review author and how long ago it
// was, or "-" when gh has not reported any activity. The login is clipped so
// the age stays visible.
func lastActivity(r core.Row, now time.Time) string {
	if r.LastActivity == nil || r.LastActor == "" {
		return "-"
	}
	return truncate(r.LastActor, 11) + " " + core.HumanAgo(now, *r.LastActivity)
}

// ---------- ui ----------

type uiOptions struct {
	Host          string
	Port          int
	Limit         int
	Interval      time.Duration
	ReposPath     string
	Labels        labelList
	DiscoverLimit int
}

func parseUIFlags(args []string, stderr io.Writer) (uiOptions, error) {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	fs.SetOutput(stderr)
	host := fs.String("host", "127.0.0.1", "address to bind")
	port := fs.Int("port", 8787, "port to listen on (0 picks a free port)")
	limit := fs.Int("limit", 50, "maximum number of open PRs to inspect")
	interval := fs.Duration("interval", 30*time.Second, "cache lifetime and page auto-refresh interval")
	reposPath := fs.String("repos", "repos.txt", "repository list for the discover view (missing file disables it)")
	var labels labelList
	fs.Var(&labels, "label", "comma-separated labels for the discover view; an issue matches if it has ANY of them")
	discoverLimit := fs.Int("discover-limit", 30, "max open issues per repository in the discover view")
	pos, err := parsePermuted(fs, args)
	if err != nil {
		return uiOptions{}, err
	}
	if len(pos) > 0 {
		fmt.Fprintf(stderr, "ui takes no positional arguments, got %q\n", pos[0])
		return uiOptions{}, fmt.Errorf("unexpected positional argument %q", pos[0])
	}
	if strings.TrimSpace(*host) == "" {
		fmt.Fprintln(stderr, "error: --host must not be empty")
		return uiOptions{}, errors.New("empty host")
	}
	if *port < 0 || *port > 65535 {
		fmt.Fprintf(stderr, "error: --port must be between 0 and 65535, got %d\n", *port)
		return uiOptions{}, errors.New("port out of range")
	}
	if *limit <= 0 {
		fmt.Fprintf(stderr, "error: --limit must be positive, got %d\n", *limit)
		return uiOptions{}, errors.New("non-positive limit")
	}
	if *interval <= 0 {
		fmt.Fprintf(stderr, "error: --interval must be positive, got %s\n", *interval)
		return uiOptions{}, errors.New("non-positive interval")
	}
	if *discoverLimit < 1 {
		fmt.Fprintf(stderr, "error: --discover-limit must be >= 1, got %d\n", *discoverLimit)
		return uiOptions{}, errors.New("non-positive discover limit")
	}
	return uiOptions{
		Host: *host, Port: *port, Limit: *limit, Interval: *interval,
		ReposPath: *reposPath, Labels: labels, DiscoverLimit: *discoverLimit,
	}, nil
}

func runUI(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	opts, err := parseUIFlags(args, stderr)
	if err != nil {
		return exitUsage
	}
	addr := net.JoinHostPort(opts.Host, fmt.Sprint(opts.Port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		fmt.Fprintf(stderr, "error: cannot listen on %s: %v\n", addr, err)
		return exitFailed
	}

	// The discover view needs a repository list; a missing one only disables
	// that view, so `pr-sync ui` keeps working exactly as before. The startup
	// line says which happened, keeping stderr for real failures.
	var discover ui.Discoverer
	repos, reposErr := core.LoadRepos(opts.ReposPath)
	if reposErr == nil {
		discover = func(ctx context.Context) core.Report {
			return core.Discover(ctx, ghRunner, repos, core.DiscoverOptions{
				Labels: []string(opts.Labels),
				Limit:  opts.DiscoverLimit,
				Now:    time.Now(),
			})
		}
	}

	srv := ui.NewServer(ui.Options{
		Collect: func(ctx context.Context) (core.Collection, error) {
			return core.Collect(ctx, ghRunner, core.CollectOptions{Limit: opts.Limit, Now: time.Now()})
		},
		Discover: discover,
		Interval: opts.Interval,
	})
	httpSrv := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      2 * time.Minute, // one collection may take up to the UI request timeout
		IdleTimeout:       2 * time.Minute,
	}

	url := "http://" + clickableAddr(opts.Host, ln.Addr())
	discoverLine := "discover off"
	if discover != nil {
		discoverLine = fmt.Sprintf("discover %s (limit %d)", opts.ReposPath, opts.DiscoverLimit)
	}
	fmt.Fprintf(stdout, "pr-sync ui: %s (limit %d, interval %s, %s) - Ctrl+C to stop\n", url, opts.Limit, opts.Interval, discoverLine)

	serveErr := make(chan error, 1)
	go func() { serveErr <- httpSrv.Serve(ln) }()

	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return exitFailed
		}
		return exitOK
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutdownCtx); err != nil {
			_ = httpSrv.Close()
		}
		<-serveErr
		return exitOK
	}
}

// clickableAddr renders the listener address as a host a local browser can
// open: wildcard bind addresses are shown as loopback.
func clickableAddr(bindHost string, addr net.Addr) string {
	host, port, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String()
	}
	switch bindHost {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// ---------- checkout ----------

func runCheckout(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("checkout", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var roots stringList
	fs.Var(&roots, "repos-root", "directory holding your clones, repeatable (default: config repos_root, else "+core.DefaultReposRoot+")")
	path := fs.String("path", "", "explicit path to the local clone (skips the search)")
	asJSON := fs.Bool("json", false, "emit structured JSON")
	pos, err := parsePermuted(fs, args)
	if err != nil {
		return exitUsage
	}
	if len(pos) != 1 {
		fmt.Fprintf(stderr, "usage: pr-sync checkout <owner/repo#n> [--repos-root DIR] [--path DIR] [--json]\n")
		return exitUsage
	}
	ref, err := core.ParseRefOrURL(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "error: %v (also accepts https://github.com/owner/repo/pull/N)\n", err)
		return exitUsage
	}
	out := stdout
	if *asJSON {
		out = io.Discard
	}
	c := &core.Checkout{Out: out, Path: *path}
	if *path == "" {
		c.Roots = reposRoots(roots, stderr)
	}
	res, err := c.Run(ctx, ref)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return exitFailed
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(res); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return exitFailed
		}
	}
	return exitOK
}

// reposRoots resolves where to look for clones when --path is absent:
// --repos-root wins, then the config file, then the built-in default.
func reposRoots(flags stringList, stderr io.Writer) []string {
	if len(flags) > 0 {
		return flags
	}
	cfg, err := core.LoadConfig(configPath)
	if err != nil {
		fmt.Fprintf(stderr, "warning: %v; falling back to %s\n", err, core.DefaultReposRoot)
	}
	if cfg.ReposRoot != "" {
		return []string{cfg.ReposRoot}
	}
	return []string{core.DefaultReposRoot}
}

// stringList collects a repeatable string flag (--repos-root A --repos-root B).
type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// ---------- rebase ----------

func runRebase(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("rebase", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", ".", "path to the local clone of the PR's repository")
	dryRun := fs.Bool("dry-run", false, "print the commands without changing anything")
	yes := fs.Bool("yes", false, "skip the confirmation before the force-with-lease push")
	pos, err := parsePermuted(fs, args)
	if err != nil {
		return exitUsage
	}
	if len(pos) != 1 {
		fmt.Fprintf(stderr, "usage: pr-sync rebase <owner/repo#n> [--repo PATH] [--dry-run] [--yes]\n")
		return exitUsage
	}
	ref, err := core.ParseRef(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return exitUsage
	}

	r := &core.Rebaser{
		Git:      core.ExecRunner{Name: "git", Dir: *repo},
		GH:       ghRunner,
		Out:      stdout,
		Me:       currentLogin(ctx, stderr),
		RepoPath: *repo,
		DryRun:   *dryRun,
		Confirm:  confirmer(*yes, stderr),
	}
	if err := r.Run(ctx, ref); err != nil {
		var ce *core.ConflictError
		if errors.As(err, &ce) {
			fmt.Fprintf(stderr, "\n%s\n", ce.Error())
			if len(ce.Files) == 0 {
				fmt.Fprintf(stderr, "  (git reported no unmerged paths)\n")
			}
			for _, f := range ce.Files {
				fmt.Fprintf(stderr, "  conflict: %s\n", f)
			}
			fmt.Fprintf(stderr, "\nresolve by hand, then re-run: pr-sync rebase %s\n", ref)
			return exitConflict
		}
		fmt.Fprintf(stderr, "error: %v\n", err)
		return exitFailed
	}
	return exitOK
}

// ---------- sync-fork ----------

func runSyncFork(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sync-fork", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", ".", "path to the local clone of the fork")
	branch := fs.String("branch", "", "branch to sync (default: the fork's default branch)")
	dryRun := fs.Bool("dry-run", false, "print the commands without changing anything (default: on unless --yes)")
	yes := fs.Bool("yes", false, "apply: update the branch and force-with-lease push")
	pos, err := parsePermuted(fs, args)
	if err != nil {
		return exitUsage
	}
	if len(pos) > 0 {
		fmt.Fprintf(stderr, "sync-fork takes no positional arguments, got %q\n", pos[0])
		return exitUsage
	}
	// sync-fork is dry unless --yes says otherwise; --dry-run still wins.
	apply := *yes && !*dryRun

	f := &core.ForkSyncer{
		Git:      core.ExecRunner{Name: "git", Dir: *repo},
		GH:       ghRunner,
		Out:      stdout,
		RepoPath: *repo,
		Branch:   *branch,
		DryRun:   !apply,
		Confirm:  confirmer(*yes, stderr),
	}
	if err := f.Run(ctx); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return exitFailed
	}
	if !apply {
		fmt.Fprintf(stderr, "\nre-run with --yes to apply\n")
	}
	return exitOK
}

// ---------- helpers ----------

// parsePermuted parses flags that may appear before, between or after
// positional arguments (the stdlib stops at the first non-flag).
func parsePermuted(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func currentLogin(ctx context.Context, stderr io.Writer) string {
	out, err := ghRunner.Out(ctx, "api", "user", "--jq", ".login")
	if err != nil {
		fmt.Fprintf(stderr, "warning: cannot determine current gh user (%v); the ownership check is skipped\n", err)
		return ""
	}
	return strings.TrimSpace(string(out))
}

// confirmer returns a ConfirmFunc: nil when consent can never be obtained
// (no --yes and no terminal), which makes the caller refuse the push.
func confirmer(yes bool, stderr io.Writer) core.ConfirmFunc {
	if yes {
		return func(string) (bool, error) { return true, nil }
	}
	if !isTerminal(os.Stdin) {
		return nil
	}
	return func(prompt string) (bool, error) {
		fmt.Fprintf(stderr, "%s [y/N] ", prompt)
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && line == "" {
			return false, nil
		}
		answer := strings.ToLower(strings.TrimSpace(line))
		return answer == "y" || answer == "yes", nil
	}
}

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

func colorAllowed(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	if w != os.Stdout {
		return false
	}
	return isTerminal(os.Stdout)
}

// ---------- ANSI + width-aware padding ----------

type painter struct{ on bool }

func (p painter) wrap(code, s string) string {
	if !p.on {
		return s
	}
	return code + s + "\x1b[0m"
}
func (p painter) red(s string) string    { return p.wrap("\x1b[31m", s) }
func (p painter) green(s string) string  { return p.wrap("\x1b[32m", s) }
func (p painter) yellow(s string) string { return p.wrap("\x1b[33m", s) }
func (p painter) dim(s string) string    { return p.wrap("\x1b[2m", s) }

func (p painter) padConf(s string, c core.ConflictState) string {
	switch c {
	case core.ConflictYes:
		return p.red(s)
	case core.ConflictUnknown:
		return p.dim(s)
	}
	return p.green(s)
}

func (p painter) padCI(s string, c core.CIState) string {
	switch c {
	case core.CIFailing:
		return p.red(s)
	case core.CIPending:
		return p.yellow(s)
	case core.CIGreen:
		return p.green(s)
	}
	return p.dim(s)
}

func (p painter) padReview(s string, r core.ReviewState) string {
	switch r {
	case core.ReviewChanges:
		return p.red(s)
	case core.ReviewApproved:
		return p.green(s)
	case core.ReviewRequired:
		return p.yellow(s)
	}
	return p.dim(s)
}

func (p painter) padWaiting(s string, w core.WaitingOn) string {
	switch w {
	case core.WaitAuthor:
		return p.yellow(s)
	case core.WaitMaintainer:
		return p.dim(s)
	}
	return p.dim(s)
}

func (p painter) padBehind(s string, behind int) string {
	if behind > 0 {
		return p.yellow(s)
	}
	return p.dim(s)
}

// displayWidth counts terminal columns, treating CJK/emoji as double width.
func displayWidth(s string) int {
	w := 0
	for _, r := range s {
		if isWide(r) {
			w += 2
		} else {
			w++
		}
	}
	return w
}

func isWide(r rune) bool {
	switch {
	case r >= 0x1100 && r <= 0x115F, // Hangul Jamo
		r >= 0x2E80 && r <= 0xA4CF, // CJK + Yi
		r >= 0xAC00 && r <= 0xD7A3, // Hangul syllables
		r >= 0xF900 && r <= 0xFAFF, // CJK compatibility ideographs
		r >= 0xFE30 && r <= 0xFE6F, // CJK compatibility forms
		r >= 0xFF00 && r <= 0xFF60, // fullwidth forms
		r >= 0xFFE0 && r <= 0xFFE6,
		r >= 0x1F300 && r <= 0x1FAFF, // emoji
		r >= 0x20000 && r <= 0x3FFFD:
		return true
	}
	return false
}

// pad right-fills s to width columns.
func pad(s string, width int) string {
	if d := displayWidth(s); d < width {
		return s + strings.Repeat(" ", width-d)
	}
	return s
}

// truncate clips s to at most width columns, ending with "…" when it cut.
func truncate(s string, width int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if displayWidth(s) <= width {
		return s
	}
	var b strings.Builder
	used := 0
	for _, r := range s {
		rw := 1
		if isWide(r) {
			rw = 2
		}
		if used+rw > width-1 {
			break
		}
		b.WriteRune(r)
		used += rw
	}
	return b.String() + "…"
}
