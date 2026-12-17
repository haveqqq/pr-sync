package core_test

import (
	"encoding/json"
	"testing"

	"github.com/haveqqq/pr-sync/internal/core"
)

func TestParseRef(t *testing.T) {
	good := map[string]core.Ref{
		"owner/repo#1":                 {Owner: "owner", Repo: "repo", Number: 1},
		"  Zukun/desktop-cc-gui#1628 ": {Owner: "Zukun", Repo: "desktop-cc-gui", Number: 1628},
		"a_b/c.d#42":                   {Owner: "a_b", Repo: "c.d", Number: 42},
		"my-org/my_repo#1000":          {Owner: "my-org", Repo: "my_repo", Number: 1000},
	}
	for in, want := range good {
		got, err := core.ParseRef(in)
		if err != nil {
			t.Fatalf("ParseRef(%q) error: %v", in, err)
		}
		if got != want {
			t.Errorf("ParseRef(%q) = %+v, want %+v", in, got, want)
		}
		if got.String() != want.Owner+"/"+want.Repo+"#"+itoa(want.Number) {
			t.Errorf("String() = %q", got.String())
		}
	}

	bad := []string{
		"", "owner/repo", "owner/repo#", "owner/repo#0", "owner/repo#abc",
		"owner#12", "/repo#12", "owner/repo#12/extra", "owner/repo#-1",
		"https://github.com/owner/repo/pull/12",
	}
	for _, in := range bad {
		if got, err := core.ParseRef(in); err == nil {
			t.Errorf("ParseRef(%q) = %+v, want error", in, got)
		}
	}
}

func TestParseRefOrURL(t *testing.T) {
	urls := map[string]core.Ref{
		"https://github.com/owner/repo/pull/12":        {Owner: "owner", Repo: "repo", Number: 12},
		"http://github.com/my-org/my_repo/pull/3/":     {Owner: "my-org", Repo: "my_repo", Number: 3},
		"https://www.github.com/o/r/pull/7?diff=split": {Owner: "o", Repo: "r", Number: 7},
	}
	for in, want := range urls {
		got, err := core.ParseRefOrURL(in)
		if err != nil {
			t.Fatalf("ParseRefOrURL(%q): %v", in, err)
		}
		if got != want {
			t.Errorf("ParseRefOrURL(%q) = %+v, want %+v", in, got, want)
		}
	}
	if got, err := core.ParseRefOrURL("owner/repo#9"); err != nil || got.Number != 9 {
		t.Errorf("plain ref through ParseRefOrURL = %+v, %v", got, err)
	}
	for _, in := range []string{"", "https://github.com/owner/repo/pull/0", "https://gitlab.com/o/r/pull/1", "owner/repo"} {
		if got, err := core.ParseRefOrURL(in); err == nil {
			t.Errorf("ParseRefOrURL(%q) = %+v, want error", in, got)
		}
	}
}

func TestRefJSONShape(t *testing.T) {
	ref := core.Ref{Owner: "o", Repo: "r", Number: 5}
	b, err := json.Marshal(ref)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `"o/r#5"` {
		t.Fatalf("ref JSON = %s", b)
	}
	if ref.Short() != "r#5" {
		t.Fatalf("Short() = %q", ref.Short())
	}
	if ref.Slug() != "o/r" {
		t.Fatalf("Slug() = %q", ref.Slug())
	}
}

func TestParseRemoteSlug(t *testing.T) {
	good := map[string]string{
		"https://github.com/owner/repo.git":      "owner/repo",
		"https://github.com/owner/repo":          "owner/repo",
		"https://user@github.com/owner/repo.git": "owner/repo",
		"git@github.com:owner/repo.git":          "owner/repo",
		"git@github.com:owner/repo":              "owner/repo",
		"ssh://git@github.com/owner/repo.git":    "owner/repo",
	}
	for in, want := range good {
		got, ok := core.ParseRemoteSlug(in)
		if !ok || got != want {
			t.Errorf("ParseRemoteSlug(%q) = %q,%v want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "D:/tmp/repo.git", "file:///tmp/repo.git", "https://gitlab.com/o/r.git"} {
		if got, ok := core.ParseRemoteSlug(in); ok {
			t.Errorf("ParseRemoteSlug(%q) = %q, want failure", in, got)
		}
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
