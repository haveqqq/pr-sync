package core_test

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/haveqqq/pr-sync/internal/core"
)

// fakeGH answers the gh commands pr-sync issues, keyed by a short command key:
//
//	"user"                         -> gh api user
//	"search prs"                   -> gh search prs ...
//	"pr view"                      -> gh pr view ...
//	"repos/o/r"                    -> gh api repos/o/r
//	"repos/o/r/compare/main...head" -> gh api repos/o/r/compare/...
type fakeGH struct {
	json     map[string]string
	handlers map[string]func(args []string) ([]byte, error)
	errs     map[string]error
	calls    [][]string
}

func newFakeGH() *fakeGH {
	return &fakeGH{
		json:     map[string]string{},
		handlers: map[string]func(args []string) ([]byte, error){},
		errs:     map[string]error{},
	}
}

func ghKey(args []string) string {
	if len(args) == 0 {
		return ""
	}
	if args[0] == "api" && len(args) > 1 {
		return args[1]
	}
	if len(args) > 1 {
		return args[0] + " " + args[1]
	}
	return args[0]
}

var errUnhandled = errors.New("unhandled gh command in test")

func (f *fakeGH) Out(_ context.Context, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	k := ghKey(args)
	if h, ok := f.handlers[k]; ok {
		return h(args)
	}
	if err, ok := f.errs[k]; ok {
		return nil, err
	}
	if s, ok := f.json[k]; ok {
		return []byte(s), nil
	}
	return nil, fmt.Errorf("%w: %s", errUnhandled, strings.Join(args, " "))
}

// called reports whether the given command key was invoked.
func (f *fakeGH) called(k string) bool {
	for _, c := range f.calls {
		if ghKey(c) == k {
			return true
		}
	}
	return false
}

// prViewJSON is the shape `gh pr view --json` returns for the fixture PR.
func prViewJSON(author, state, base, head, headOwner string) string {
	return prViewJSONFor(author, state, base, head, headOwner, "")
}

// prViewJSONFor adds the head repository slug (a fork clone has it as origin).
func prViewJSONFor(author, state, base, head, headOwner, headRepo string) string {
	return fmt.Sprintf(`{"number":7,"title":"fixture pr","state":%q,
		"author":{"login":%q},"baseRefName":%q,"headRefName":%q,
		"headRepositoryOwner":{"login":%q},"headRepository":{"nameWithOwner":%q}}`,
		state, author, base, head, headOwner, headRepo)
}

var _ core.Runner = (*fakeGH)(nil)
