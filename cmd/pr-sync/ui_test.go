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
}

func TestParseUIFlagsCustom(t *testing.T) {
	var errOut bytes.Buffer
	opts, err := parseUIFlags([]string{"--host", "0.0.0.0", "--port", "9000", "--limit", "7", "--interval", "5s"}, &errOut)
	if err != nil {
		t.Fatalf("parseUIFlags: %v\n%s", err, errOut.String())
	}
	if opts.Host != "0.0.0.0" || opts.Port != 9000 || opts.Limit != 7 || opts.Interval != 5*time.Second {
		t.Fatalf("opts = %+v", opts)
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
