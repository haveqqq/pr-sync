package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestParseUIFlagsDefaults(t *testing.T) {
	var errOut bytes.Buffer
	opts, err := parseUIFlags(nil, &errOut)
	if err != nil {
		t.Fatalf("parseUIFlags(nil): %v\n%s", err, errOut.String())
	}
	if opts.Host != "127.0.0.1" || opts.Port != 8787 || opts.Limit != 50 || opts.Interval != 30*time.Second {
		t.Fatalf("defaults = %+v", opts)
	}
	// The discover view defaults to repos.txt; a missing file just disables it.
	if opts.ReposPath != "repos.txt" || opts.DiscoverLimit != 30 || len(opts.Labels) != 0 {
		t.Fatalf("discover defaults = %+v", opts)
	}
}

func TestParseUIFlagsCustom(t *testing.T) {
	var errOut bytes.Buffer
	opts, err := parseUIFlags([]string{"--host", "0.0.0.0", "--port", "9000", "--limit", "7", "--interval", "5s",
		"--repos", "watch.txt", "--label", "good-first-issue,help-wanted", "--discover-limit", "9"}, &errOut)
	if err != nil {
		t.Fatalf("parseUIFlags: %v\n%s", err, errOut.String())
	}
	if opts.Host != "0.0.0.0" || opts.Port != 9000 || opts.Limit != 7 || opts.Interval != 5*time.Second {
		t.Fatalf("opts = %+v", opts)
	}
	if opts.ReposPath != "watch.txt" || opts.DiscoverLimit != 9 {
		t.Fatalf("discover opts = %+v", opts)
	}
	if got := strings.Join(opts.Labels, ","); got != "good-first-issue,help-wanted" {
		t.Fatalf("labels = %q", got)
	}
}

func TestParseUIFlagsErrorsExitUsage(t *testing.T) {
	cases := [][]string{
		{"--port", "abc"},
		{"--port", "-1"},
		{"--port", "70000"},
		{"--limit", "0"},
		{"--limit", "-3"},
		{"--interval", "0s"},
		{"--interval", "-5s"},
		{"--host", ""},
		{"--discover-limit", "0"},
		{"--discover-limit", "-2"},
		{"extra"},
	}
	for _, args := range cases {
		var out, errOut bytes.Buffer
		code := run(append([]string{"ui"}, args...), &out, &errOut)
		if code != exitUsage {
			t.Errorf("run(ui %v) = %d, want %d\n%s", args, code, exitUsage, errOut.String())
		}
	}
}

func TestUsageMentionsUI(t *testing.T) {
	if !strings.Contains(usage, "pr-sync ui") {
		t.Fatalf("usage does not list the ui command:\n%s", usage)
	}
}

// TestRunUIServesCachesRefreshesAndShutsDown wires the real HTTP server to a
// fake gh and checks the full CLI path: startup line, page, cached status,
// forced refresh and graceful shutdown on context cancel.
func TestRunUIServesCachesRefreshesAndShutsDown(t *testing.T) {
	var searches atomic.Int32
	base := statusGH(t, []string{"1", "2"})
	swapGH(t, func(args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "search" {
			searches.Add(1)
		}
		return base(args...)
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pr, pw := io.Pipe()
	var errOut bytes.Buffer
	codeCh := make(chan int, 1)
	go func() { codeCh <- runUI(ctx, []string{"--port", "0", "--interval", "1m"}, pw, &errOut) }()

	line, err := bufio.NewReader(pr).ReadString('\n')
	if err != nil {
		t.Fatalf("read startup line: %v", err)
	}
	baseURL := regexp.MustCompile(`http://[^\s]+`).FindString(line)
	if baseURL == "" {
		t.Fatalf("startup line has no URL: %q", line)
	}
	if !strings.Contains(line, "Ctrl+C") {
		t.Fatalf("startup line has no stop hint: %q", line)
	}

	get := func(method, path string) (*http.Response, []byte) {
		t.Helper()
		req, err := http.NewRequest(method, baseURL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp, b
	}

	resp, html := get(http.MethodGet, "/")
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(html), "<!doctype html>") {
		t.Fatalf("GET / = %d, %d bytes", resp.StatusCode, len(html))
	}
	// The page ships its own bilingual switch and translation table, with no
	// extra assets for the CLI to serve.
	for _, want := range []string{`id="i18n"`, `data-lang="zh"`, `data-lang="en"`, "localStorage"} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("served page missing %q", want)
		}
	}

	decode := func(b []byte) struct {
		PRs []struct {
			Ref        string `json:"ref"`
			HeadBranch string `json:"head_branch"`
		} `json:"prs"`
		IntervalSeconds float64 `json:"interval_seconds"`
		Error           string  `json:"error"`
	} {
		t.Helper()
		var body struct {
			PRs []struct {
				Ref        string `json:"ref"`
				HeadBranch string `json:"head_branch"`
			} `json:"prs"`
			IntervalSeconds float64 `json:"interval_seconds"`
			Error           string  `json:"error"`
		}
		if err := json.Unmarshal(b, &body); err != nil {
			t.Fatalf("invalid JSON: %v\n%s", err, b)
		}
		return body
	}

	resp, raw := get(http.MethodGet, "/api/status")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/status = %d\n%s", resp.StatusCode, raw)
	}
	body := decode(raw)
	if len(body.PRs) != 2 || body.Error != "" {
		t.Fatalf("status body = %+v", body)
	}
	if body.PRs[0].Ref != "acme/widget#2" || body.PRs[0].HeadBranch != "b2" {
		t.Fatalf("first row = %+v", body.PRs[0])
	}
	if body.IntervalSeconds != 60 {
		t.Fatalf("interval_seconds = %v, want 60", body.IntervalSeconds)
	}
	if searches.Load() != 1 {
		t.Fatalf("search calls = %d, want 1", searches.Load())
	}

	// Cached inside --interval.
	_, raw = get(http.MethodGet, "/api/status")
	if len(decode(raw).PRs) != 2 || searches.Load() != 1 {
		t.Fatalf("second GET re-ran gh: searches=%d", searches.Load())
	}

	// Manual refresh goes through gh again.
	resp, raw = get(http.MethodPost, "/api/refresh")
	if resp.StatusCode != http.StatusOK || len(decode(raw).PRs) != 2 {
		t.Fatalf("POST /api/refresh = %d\n%s", resp.StatusCode, raw)
	}
	if searches.Load() != 2 {
		t.Fatalf("search calls after refresh = %d, want 2", searches.Load())
	}

	cancel()
	select {
	case code := <-codeCh:
		if code != exitOK {
			t.Fatalf("runUI exit = %d, stderr: %s", code, errOut.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runUI did not shut down after context cancel")
	}
	if errOut.Len() != 0 {
		t.Fatalf("stderr = %s", errOut.String())
	}
	pr.Close()
}

// TestRunUIWiresTheDiscoverView runs the real HTTP server with a repository
// list and a fake gh: the discover route serves issue-radar's report shape,
// caches it inside --interval, and refreshes on demand.
func TestRunUIWiresTheDiscoverView(t *testing.T) {
	disc := &fakeDiscoverGH{
		merged: map[string]int{"acme/widgets": 3},
		issues: map[string]string{"acme/widgets": issueListJSON(
			fxIssue{number: 5, title: "actionable issue", updatedAt: "2026-12-16T10:00:00Z"},
			fxIssue{number: 6, title: "claimed issue", assignees: []string{"alice"}, updatedAt: "2026-12-16T09:00:00Z"},
		)},
	}
	base := statusGH(t, []string{"1"})
	swapGH(t, func(args ...string) ([]byte, error) {
		joined := strings.Join(args, " ")
		if len(args) > 0 && args[0] == "issue" || strings.Contains(joined, "search/issues") || strings.Contains(joined, "/timeline?") {
			return disc.fn(args...)
		}
		return base(args...)
	})
	scans := func() int {
		n := 0
		for _, c := range disc.calls {
			if strings.Contains(c, "search/issues") {
				n++
			}
		}
		return n
	}

	reposPath := writeRepos(t, "acme/widgets")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pr, pw := io.Pipe()
	var errOut bytes.Buffer
	codeCh := make(chan int, 1)
	go func() {
		codeCh <- runUI(ctx, []string{"--port", "0", "--interval", "1m", "--repos", reposPath}, pw, &errOut)
	}()

	line, err := bufio.NewReader(pr).ReadString('\n')
	if err != nil {
		t.Fatalf("read startup line: %v", err)
	}
	if !strings.Contains(line, "discover "+reposPath) {
		t.Fatalf("startup line does not advertise the discover view: %q", line)
	}
	baseURL := regexp.MustCompile(`http://[^\s]+`).FindString(line)

	get := func(path string) (int, []byte) {
		t.Helper()
		resp, err := http.Get(baseURL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, b
	}

	code, raw := get("/api/discover")
	if code != http.StatusOK {
		t.Fatalf("GET /api/discover = %d\n%s", code, raw)
	}
	var body struct {
		GeneratedAt string `json:"generated_at"`
		Repos       []struct {
			Repo     string `json:"repo"`
			Merged30 int    `json:"merged30"`
		} `json:"repos"`
		Issues []struct {
			Number int `json:"number"`
			Rank   int `json:"rank"`
		} `json:"issues"`
		Skipped []struct {
			Number int `json:"number"`
		} `json:"skipped"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, raw)
	}
	if body.GeneratedAt == "" || len(body.Repos) != 1 || body.Repos[0].Merged30 != 3 {
		t.Fatalf("report = %+v", body)
	}
	if len(body.Issues) != 1 || body.Issues[0].Number != 5 || body.Issues[0].Rank != 1 {
		t.Fatalf("issues = %+v", body.Issues)
	}
	if len(body.Skipped) != 1 || body.Skipped[0].Number != 6 {
		t.Fatalf("skipped = %+v", body.Skipped)
	}
	if scans() != 1 {
		t.Fatalf("discover scanned %d times, want 1", scans())
	}

	// Cached inside --interval, refreshed on request.
	if code, _ := get("/api/discover"); code != http.StatusOK || scans() != 1 {
		t.Fatalf("cached GET rescanned: code=%d scans=%d", code, scans())
	}
	if code, _ := get("/api/discover?refresh=1"); code != http.StatusOK || scans() != 2 {
		t.Fatalf("forced refresh did not rescan: code=%d scans=%d", code, scans())
	}

	cancel()
	select {
	case code := <-codeCh:
		if code != exitOK {
			t.Fatalf("runUI exit = %d, stderr: %s", code, errOut.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runUI did not shut down after context cancel")
	}
	pr.Close()
}
