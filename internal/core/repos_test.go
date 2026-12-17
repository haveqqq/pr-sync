package core

import (
	"strings"
	"testing"
)

func TestParseRepos(t *testing.T) {
	in := `# watched repositories
acme/widgets

  foo/bar   # inline comment
ACME/Widgets
baz/qux
`
	got, err := ParseRepos(strings.NewReader(in))
	if err != nil {
		t.Fatalf("ParseRepos: %v", err)
	}
	want := []string{"acme/widgets", "foo/bar", "baz/qux"}
	if len(got) != len(want) {
		t.Fatalf("ParseRepos = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("repos[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestParseReposRejectsBadLines(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"missing slash", "acme\n", "line 1"},
		{"empty owner", "/widgets\n", "line 1"},
		{"empty name", "acme/\n", "line 1"},
		{"too many slashes", "a/b/c\n", "line 1"},
		{"bad char", "acme/wid gets\n", "line 1"},
		{"error line number", "# ok\n\nnot-a-repo\n", "line 3"},
		{"empty file", "# only comments\n\n", "no repositories"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseRepos(strings.NewReader(tc.in))
			if err == nil {
				t.Fatalf("ParseRepos(%q) succeeded, want error", tc.in)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q, want it to contain %q", err, tc.want)
			}
		})
	}
}
