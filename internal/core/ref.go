package core

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Ref identifies one pull request.
type Ref struct {
	Owner  string
	Repo   string
	Number int
}

var refPattern = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*)/([A-Za-z0-9._-]+)#([1-9][0-9]*)$`)

// prURLPattern matches a GitHub pull request URL.
var prURLPattern = regexp.MustCompile(`^https?://(?:www\.)?github\.com/([^/]+)/([^/]+)/pull/([1-9][0-9]*)/?(?:[?#].*)?$`)

// ParsePRURL parses "https://github.com/owner/repo/pull/123".
func ParsePRURL(s string) (Ref, bool) {
	m := prURLPattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Ref{}, false
	}
	n, err := strconv.Atoi(m[3])
	if err != nil {
		return Ref{}, false
	}
	return Ref{Owner: m[1], Repo: m[2], Number: n}, true
}

// ParseRefOrURL accepts either "owner/repo#123" or a GitHub PR URL, so a pasted
// browser address works. Everything else is still rejected.
func ParseRefOrURL(s string) (Ref, error) {
	if r, ok := ParsePRURL(s); ok {
		return r, nil
	}
	return ParseRef(s)
}

// ParseRef parses "owner/repo#123".
func ParseRef(s string) (Ref, error) {
	m := refPattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Ref{}, fmt.Errorf("invalid PR reference %q: want owner/repo#123", s)
	}
	n, err := strconv.Atoi(m[3])
	if err != nil || n <= 0 {
		return Ref{}, fmt.Errorf("invalid PR number in %q", s)
	}
	return Ref{Owner: m[1], Repo: m[2], Number: n}, nil
}

func (r Ref) String() string { return fmt.Sprintf("%s/%s#%d", r.Owner, r.Repo, r.Number) }

// Slug is "owner/repo".
func (r Ref) Slug() string { return r.Owner + "/" + r.Repo }

// Short is "repo#123" — the form shown in the status table.
func (r Ref) Short() string { return fmt.Sprintf("%s#%d", r.Repo, r.Number) }

// MarshalJSON renders a Ref as "owner/repo#123".
func (r Ref) MarshalJSON() ([]byte, error) { return json.Marshal(r.String()) }

// remoteSlugPatterns match the remote URL forms git actually stores.
var remoteSlugPatterns = []*regexp.Regexp{
	regexp.MustCompile(`^(?:https?|git)://(?:[^@/]*@)?github\.com/([^/]+)/([^/]+?)(?:\.git)?/?$`),
	regexp.MustCompile(`^(?:ssh://)?git@github\.com[:/]([^/]+)/([^/]+?)(?:\.git)?/?$`),
}

// ParseRemoteSlug extracts "owner/repo" from a GitHub remote URL.
func ParseRemoteSlug(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	for _, p := range remoteSlugPatterns {
		if m := p.FindStringSubmatch(raw); m != nil {
			return m[1] + "/" + m[2], true
		}
	}
	return "", false
}
