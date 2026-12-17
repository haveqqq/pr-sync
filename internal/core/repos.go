package core

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
)

// LoadRepos reads a repository list file: one owner/name per line, '#' starts
// a comment, blank lines and duplicates (case-insensitive) are ignored.
func LoadRepos(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	repos, err := ParseRepos(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return repos, nil
}

// ParseRepos parses the repository list format accepted by LoadRepos.
func ParseRepos(r io.Reader) ([]string, error) {
	var repos []string
	seen := map[string]bool{}
	sc := bufio.NewScanner(r)
	line := 0
	for sc.Scan() {
		line++
		text := sc.Text()
		if i := strings.IndexByte(text, '#'); i >= 0 {
			text = text[:i]
		}
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		if err := validateRepo(text); err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		key := strings.ToLower(text)
		if seen[key] {
			continue
		}
		seen[key] = true
		repos = append(repos, text)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(repos) == 0 {
		return nil, fmt.Errorf("no repositories found")
	}
	return repos, nil
}

// validateRepo checks for owner/name with GitHub-legal characters.
func validateRepo(s string) error {
	owner, name, ok := strings.Cut(s, "/")
	if !ok || strings.Contains(name, "/") {
		return fmt.Errorf("invalid repository %q (want owner/name)", s)
	}
	for _, part := range []string{owner, name} {
		if part == "" || part == "." || part == ".." {
			return fmt.Errorf("invalid repository %q (want owner/name)", s)
		}
		for _, r := range part {
			ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.'
			if !ok {
				return fmt.Errorf("invalid repository %q (want owner/name)", s)
			}
		}
	}
	return nil
}
