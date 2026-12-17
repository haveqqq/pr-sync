package core

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// activityBatch caps how many PRs one aliased GraphQL query asks for. One
// request per batch keeps a 50-PR run at three extra gh calls instead of fifty.
const activityBatch = 20

// Activity is the newest comment or review on one PR.
type Activity struct {
	Actor string    // author login
	Event string    // "comment" or "review"
	At    time.Time // when it was posted
}

// Empty reports a PR nobody has commented on or reviewed.
func (a Activity) Empty() bool { return a.At.IsZero() }

var slugPartRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// activityAlias is one aliased entity of the batch response.
type activityAlias struct {
	PullRequest *struct {
		Comments struct {
			Nodes []struct {
				Author    struct{ Login string } `json:"author"`
				CreatedAt time.Time              `json:"createdAt"`
			} `json:"nodes"`
		} `json:"comments"`
		Reviews struct {
			Nodes []struct {
				Author      struct{ Login string } `json:"author"`
				SubmittedAt time.Time              `json:"submittedAt"`
			} `json:"nodes"`
		} `json:"reviews"`
	} `json:"pullRequest"`
}

// activityQuery builds one aliased GraphQL query for the rows that name a
// usable repository, and maps each alias back to its row index.
func activityQuery(rows []Row) (string, map[string]int) {
	var b strings.Builder
	idx := map[string]int{}
	b.WriteString("query{")
	n := 0
	for i, r := range rows {
		if !slugPartRE.MatchString(r.Ref.Owner) || !slugPartRE.MatchString(r.Ref.Repo) || r.Ref.Number <= 0 {
			continue
		}
		alias := fmt.Sprintf("p%d", n)
		n++
		idx[alias] = i
		fmt.Fprintf(&b, `%s:repository(owner:%q,name:%q){pullRequest(number:%d){`+
			`comments(last:1){nodes{author{login} createdAt}}`+
			`reviews(last:1){nodes{author{login} submittedAt}}}}`,
			alias, r.Ref.Owner, r.Ref.Repo, r.Ref.Number)
	}
	b.WriteString("}")
	return b.String(), idx
}

// NewestActivity picks the later of the last comment and the last review.
func NewestActivity(alias *activityAlias) Activity {
	a := Activity{}
	if alias == nil || alias.PullRequest == nil {
		return a
	}
	add := func(actor string, at time.Time, event string) {
		if actor == "" || at.IsZero() || !at.After(a.At) {
			return
		}
		a = Activity{Actor: actor, Event: event, At: at}
	}
	for _, c := range alias.PullRequest.Comments.Nodes {
		add(c.Author.Login, c.CreatedAt, "comment")
	}
	for _, rv := range alias.PullRequest.Reviews.Nodes {
		add(rv.Author.Login, rv.SubmittedAt, "review")
	}
	return a
}

// parseActivity decodes the aliased batch response.
func parseActivity(raw []byte) map[string]*activityAlias {
	var resp struct {
		Data map[string]*activityAlias `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil
	}
	return resp.Data
}

// attachActivity fills every row's newest comment/review, one gh call per
// batch. It is enrichment: when a batch fails (no network, a renamed repo, a
// GraphQL schema change) the fields simply stay empty and the rows, the error
// list and the exit code are untouched.
func attachActivity(ctx context.Context, gh Runner, rows []Row) {
	for start := 0; start < len(rows); start += activityBatch {
		end := start + activityBatch
		if end > len(rows) {
			end = len(rows)
		}
		query, idx := activityQuery(rows[start:end])
		if len(idx) == 0 {
			continue
		}
		raw, err := gh.Out(ctx, "api", "graphql", "-f", "query="+query)
		if err != nil {
			continue
		}
		for alias, entity := range parseActivity(raw) {
			// activityQuery numbers aliases per batch, so add the batch offset.
			off, ok := idx[alias]
			if !ok || start+off >= len(rows) {
				continue
			}
			act := NewestActivity(entity)
			if act.Empty() {
				continue
			}
			at := act.At
			row := &rows[start+off]
			row.LastActor = act.Actor
			row.LastEvent = act.Event
			row.LastActivity = &at
		}
	}
}
