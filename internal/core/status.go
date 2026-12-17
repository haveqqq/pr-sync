package core

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// CIState is the rolled-up CI verdict for one PR.
type CIState string

const (
	CIGreen   CIState = "green"
	CIFailing CIState = "failing"
	CIPending CIState = "pending"
	// CIBlocked means the only thing standing in the way is somebody else's
	// action: a maintainer approval gate (ACTION_REQUIRED) or a third-party
	// authorization page (e.g. a Vercel team invite). It is not our code.
	CIBlocked CIState = "blocked_by_owner"
	CINone    CIState = "none"
	CIUnknown CIState = "unknown"
)

// ReviewState is the review verdict for one PR.
type ReviewState string

const (
	ReviewApproved ReviewState = "approved"
	ReviewChanges  ReviewState = "changes"
	ReviewRequired ReviewState = "required"
	ReviewNone     ReviewState = "none"
	ReviewUnknown  ReviewState = "unknown"
)

// ConflictState reports whether the PR's branch conflicts with its base.
type ConflictState string

const (
	ConflictNo      ConflictState = "ok"
	ConflictYes     ConflictState = "conflict"
	ConflictUnknown ConflictState = "unknown"
)

// Check is one entry of gh's statusCheckRollup: a CheckRun or a StatusContext.
// CheckRun entries carry Name; StatusContext entries carry Context.
type Check struct {
	TypeName   string `json:"__typename,omitempty"`
	Name       string `json:"name,omitempty"`
	Context    string `json:"context,omitempty"`
	Status     string `json:"status,omitempty"`
	Conclusion string `json:"conclusion,omitempty"`
	State      string `json:"state,omitempty"`
	DetailsURL string `json:"detailsUrl,omitempty"`
	TargetURL  string `json:"targetUrl,omitempty"`
	// StartedAt/CompletedAt are what gh returns for a CheckRun; they decide
	// which run of a re-run check is the newest. Absent is fine.
	StartedAt   time.Time `json:"startedAt,omitempty"`
	CompletedAt time.Time `json:"completedAt,omitempty"`
}

// ciVerdict is one check's contribution to the rolled-up state.
type ciVerdict int

const (
	verdictOK ciVerdict = iota
	verdictPending
	verdictBlocked
	verdictRed
)

// CIFromChecks folds individual checks into one verdict.
//
// Checks are grouped by name (StatusContext entries group by context, entries
// with neither are kept apart) and only the newest run of each name counts, so
// a re-run replaces the run it supersedes. Superseded runs — CANCELLED, STALE
// — never make a PR red. Red outranks "needs an owner/third party", which
// outranks "still running", which outranks green; an empty rollup is CINone.
func CIFromChecks(checks []Check) CIState {
	if len(checks) == 0 {
		return CINone
	}
	latest := latestPerName(checks)
	var red, blocked, pending bool
	for _, c := range latest {
		switch verdictOf(c) {
		case verdictRed:
			red = true
		case verdictBlocked:
			blocked = true
		case verdictPending:
			pending = true
		}
	}
	switch {
	case red:
		return CIFailing
	case blocked:
		return CIBlocked
	case pending:
		return CIPending
	case len(latest) == 0:
		// Every run was cancelled or stale: there is no verdict to report.
		return CIPending
	}
	return CIGreen
}

// checkKey is the name a check is grouped under. StatusContext entries use
// their context; entries with neither name nor context get no key and are
// therefore never merged with another entry.
func checkKey(c Check) (string, bool) {
	if name := strings.TrimSpace(c.Name); name != "" {
		return name, true
	}
	if ctx := strings.TrimSpace(c.Context); ctx != "" {
		return ctx, true
	}
	return "", false
}

// superseded reports a run that lost to a newer one and must not be judged.
func superseded(c Check) bool {
	return c.Conclusion == "CANCELLED" || c.Conclusion == "STALE"
}

// checkTime is the best timestamp a check carries.
func checkTime(c Check) time.Time {
	if !c.CompletedAt.IsZero() {
		return c.CompletedAt
	}
	return c.StartedAt
}

// newerCheck reports whether a (at index ai) is newer than b (at index bi).
// Timestamps decide when both entries have one; otherwise the later entry in
// the rollup wins, which is how gh lists a re-run after the run it replaced.
func newerCheck(a Check, ai int, b Check, bi int) bool {
	ta, tb := checkTime(a), checkTime(b)
	if !ta.IsZero() || !tb.IsZero() {
		if tb.IsZero() {
			return true
		}
		if ta.IsZero() {
			return false
		}
		if !ta.Equal(tb) {
			return ta.After(tb)
		}
	}
	return ai > bi
}

// latestPerName keeps the newest run of every check name, dropping the runs
// they superseded. Order follows the first appearance of each name.
func latestPerName(checks []Check) []Check {
	keys := make([]string, 0, len(checks))
	best := make(map[string]Check, len(checks))
	bestAt := make(map[string]int, len(checks))
	for i, c := range checks {
		if superseded(c) {
			continue
		}
		key, ok := checkKey(c)
		if !ok {
			// Nameless entry: its own group, so it still counts but never
			// displaces a named check.
			key = fmt.Sprintf("\x00%d", i)
		}
		prev, seen := best[key]
		if !seen {
			keys = append(keys, key)
			best[key], bestAt[key] = c, i
			continue
		}
		if newerCheck(c, i, prev, bestAt[key]) {
			best[key], bestAt[key] = c, i
		}
	}
	out := make([]Check, 0, len(keys))
	for _, k := range keys {
		out = append(out, best[k])
	}
	return out
}

// thirdPartyBlocked reports a failing check that really is a third-party
// authorization gate: a Vercel check whose link points at the team-invite
// page. The build itself never ran, so it says nothing about our code.
func thirdPartyBlocked(c Check) bool {
	url := strings.ToLower(c.DetailsURL + " " + c.TargetURL)
	if !strings.Contains(url, "vercel.com") {
		return false
	}
	name := strings.ToLower(c.Name + " " + c.Context)
	if !strings.Contains(name, "vercel") {
		return false
	}
	return strings.Contains(url, "authoriz") || strings.Contains(url, "team=")
}

// verdictOf judges one check. Missing fields are normal in real rollups: a
// check without a name, without a conclusion or without a link must not panic
// and must not be counted as a failure.
func verdictOf(c Check) ciVerdict {
	if c.TypeName == "StatusContext" || (c.TypeName == "" && c.State != "") {
		switch c.State {
		case "FAILURE", "ERROR":
			if thirdPartyBlocked(c) {
				return verdictBlocked
			}
			return verdictRed
		case "SUCCESS":
			return verdictOK
		}
		// PENDING, EXPECTED, empty or an unknown state: no verdict yet.
		return verdictPending
	}
	switch c.Conclusion {
	case "FAILURE", "TIMED_OUT", "STARTUP_FAILURE":
		if thirdPartyBlocked(c) {
			return verdictBlocked
		}
		return verdictRed
	case "ACTION_REQUIRED":
		return verdictBlocked
	case "SUCCESS", "NEUTRAL", "SKIPPED":
		return verdictOK
	}
	// Empty/null conclusion, or a run that has not completed.
	return verdictPending
}

// FailedChecks lists the checks that make a rollup red, newest run per name,
// with pending and owner-gated entries removed. It feeds the panel's inline
// "failed: …" list, so the page and the table never disagree about red.
func FailedChecks(checks []Check) []Check {
	latest := latestPerName(checks)
	out := make([]Check, 0, len(latest))
	for _, c := range latest {
		if verdictOf(c) == verdictRed {
			out = append(out, c)
		}
	}
	return out
}

// ParseRollup decodes gh's statusCheckRollup field (which may be null) into
// the individual checks. An empty or null rollup yields no checks.
func ParseRollup(raw json.RawMessage) ([]Check, error) {
	trimmed := string(raw)
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var checks []Check
	if err := json.Unmarshal(raw, &checks); err != nil {
		return nil, err
	}
	return checks, nil
}

// CIFromRollup decodes gh's statusCheckRollup field (which may be null).
func CIFromRollup(raw json.RawMessage) (CIState, error) {
	checks, err := ParseRollup(raw)
	if err != nil {
		return CIUnknown, err
	}
	return CIFromChecks(checks), nil
}

// ReviewFromDecision maps gh's reviewDecision to a ReviewState.
func ReviewFromDecision(d string) ReviewState {
	switch d {
	case "APPROVED":
		return ReviewApproved
	case "CHANGES_REQUESTED":
		return ReviewChanges
	case "REVIEW_REQUIRED":
		return ReviewRequired
	case "":
		return ReviewNone
	}
	return ReviewUnknown
}

// ConflictFrom maps mergeable/mergeStateStatus to a ConflictState.
func ConflictFrom(mergeable, mergeState string) ConflictState {
	if mergeable == "CONFLICTING" || mergeState == "DIRTY" || mergeState == "CONFLICTING" {
		return ConflictYes
	}
	if mergeable == "UNKNOWN" || mergeable == "" {
		return ConflictUnknown
	}
	return ConflictNo
}

// WaitingOn names who has to act next on a PR.
type WaitingOn string

const (
	// WaitAuthor means the next move is ours: a conflict, red CI, or review
	// changes on our own PR.
	WaitAuthor WaitingOn = "author"
	// WaitMaintainer means we are waiting for a maintainer: a review, plus
	// approval or third-party authorization gates (CIBlocked).
	WaitMaintainer WaitingOn = "maintainer"
	// WaitCI means the checks are still running.
	WaitCI      WaitingOn = "ci"
	WaitNobody  WaitingOn = "nobody"
	WaitUnknown WaitingOn = "unknown"
)

// WaitingOf decides who the PR is waiting for, from what is already known
// about its row. Our own action outranks everything, because it is the only
// thing we can actually do something about.
func WaitingOf(r Row) WaitingOn {
	switch {
	case r.Conflict == ConflictYes, r.CI == CIFailing, r.Review == ReviewChanges:
		return WaitAuthor
	case r.CI == CIBlocked:
		return WaitMaintainer
	case r.CI == CIPending:
		return WaitCI
	case r.Review == ReviewRequired:
		return WaitMaintainer
	case r.CI == CIUnknown, r.Conflict == ConflictUnknown, r.Review == ReviewUnknown:
		return WaitUnknown
	}
	return WaitNobody
}

// Label is the short form the status table shows.
func (w WaitingOn) Label() string {
	switch w {
	case WaitAuthor:
		return "you"
	case WaitMaintainer:
		return "maintainer"
	case WaitCI:
		return "ci"
	case WaitNobody:
		return "nobody"
	}
	return "?"
}

// FailedCheck is one red check, as the panel lists it.
type FailedCheck struct {
	Name string `json:"name"`
	URL  string `json:"url,omitempty"`
}

// Row is one PR's status line.
type Row struct {
	Ref        Ref           `json:"ref"`
	Repo       string        `json:"repo"`
	Number     int           `json:"number"`
	Title      string        `json:"title"`
	URL        string        `json:"url"`
	HeadBranch string        `json:"head_branch,omitempty"`
	Conflict   ConflictState `json:"conflict"`
	CI         CIState       `json:"ci"`
	Review     ReviewState   `json:"review"`
	Behind     int           `json:"behind"` // -1 when unknown
	Updated    time.Time     `json:"updated_at"`
	// Risk is the bucket this row sorts into, as RiskOf names it; the panel
	// filters and colours rows with it. Empty when the row was built without
	// a collection (the page then falls back to its own mapping).
	Risk         string        `json:"risk,omitempty"`
	WaitingOn    WaitingOn     `json:"waiting_on"`
	LastActor    string        `json:"last_actor,omitempty"`
	LastEvent    string        `json:"last_event,omitempty"` // "comment" or "review"
	LastActivity *time.Time    `json:"last_activity_at,omitempty"`
	Checks       []Check       `json:"checks,omitempty"`
	FailedChecks []FailedCheck `json:"failed_checks,omitempty"`
	Error        string        `json:"error,omitempty"`
}

// Summary counts rows per risk bucket. The buckets add up to Open; CIBlocked
// is an extra, overlapping count of rows nobody on our side can unblock.
type Summary struct {
	Open       int `json:"open"`
	Conflict   int `json:"conflict"`
	CIFailing  int `json:"ci_failing"`
	CIBlocked  int `json:"ci_blocked"`
	Changes    int `json:"changes_requested"`
	Behind     int `json:"behind"`
	Waiting    int `json:"waiting"`
	Unverified int `json:"unverified"`
}

// Summarize buckets every row by RiskOf.
func Summarize(rows []Row) Summary {
	s := Summary{Open: len(rows)}
	for _, r := range rows {
		if r.CI == CIBlocked {
			s.CIBlocked++
		}
		switch RiskOf(r) {
		case RiskConflict:
			s.Conflict++
		case RiskCIFailing:
			s.CIFailing++
		case RiskChanges:
			s.Changes++
		case RiskBehind:
			s.Behind++
		case RiskFailed:
			s.Unverified++
		default:
			s.Waiting++
		}
	}
	return s
}

// Risk buckets, most urgent first.
type Risk int

const (
	RiskConflict Risk = iota
	RiskCIFailing
	RiskChanges
	RiskBehind
	RiskWaiting
	// RiskFailed covers rows whose query failed: we cannot rank them.
	RiskFailed
)

func (r Risk) String() string {
	switch r {
	case RiskConflict:
		return "conflict"
	case RiskCIFailing:
		return "ci-failing"
	case RiskChanges:
		return "changes-requested"
	case RiskBehind:
		return "behind"
	case RiskWaiting:
		return "waiting"
	}
	return "unverified"
}

// RiskOf classifies one row: conflict > CI failure > changes requested >
// behind base > waiting. A row whose PR lookup failed outright carries no
// usable signal and sorts last; a row that merely lost its "behind" count
// still ranks by what is known.
func RiskOf(r Row) Risk {
	if r.Conflict == ConflictUnknown && r.CI == CIUnknown {
		return RiskFailed
	}
	switch {
	case r.Conflict == ConflictYes:
		return RiskConflict
	case r.CI == CIFailing:
		return RiskCIFailing
	case r.Review == ReviewChanges:
		return RiskChanges
	case r.Behind > 0:
		return RiskBehind
	}
	return RiskWaiting
}

// SortRows orders rows by risk; ties break on more commits behind, then most
// recently updated, then ref, so output is deterministic.
func SortRows(rows []Row) {
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if ra, rb := RiskOf(a), RiskOf(b); ra != rb {
			return ra < rb
		}
		if a.Behind != b.Behind {
			return a.Behind > b.Behind
		}
		if !a.Updated.Equal(b.Updated) {
			return a.Updated.After(b.Updated)
		}
		return a.Ref.String() < b.Ref.String()
	})
}

// HumanAgo renders t relative to now: "now", "7m", "3h", "5d".
func HumanAgo(now, t time.Time) string {
	if t.IsZero() {
		return "?"
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// Compare is the subset of the compare API we need.
type Compare struct {
	AheadBy  int `json:"ahead_by"`
	BehindBy int `json:"behind_by"`
}

// ParseCompare decodes a repos/{owner}/{repo}/compare/{base}...{head} payload.
// Extra fields (commits, files, …) are ignored.
func ParseCompare(raw []byte) (Compare, error) {
	var c Compare
	if err := json.Unmarshal(raw, &c); err != nil {
		return Compare{}, fmt.Errorf("decode compare payload: %w", err)
	}
	if c.BehindBy < 0 || c.AheadBy < 0 {
		return Compare{}, fmt.Errorf("compare payload has negative counts")
	}
	return c, nil
}

// Text labels used by the table and by --json consumers.
func (c CIState) Label() string {
	switch c {
	case CIGreen:
		return "pass"
	case CIFailing:
		return "fail"
	case CIPending:
		return "run"
	case CIBlocked:
		return "blocked"
	case CINone:
		return "none"
	}
	return "?"
}

func (r ReviewState) Label() string {
	switch r {
	case ReviewApproved:
		return "approved"
	case ReviewChanges:
		return "changes"
	case ReviewRequired:
		return "required"
	case ReviewNone:
		return "none"
	}
	return "?"
}

func (c ConflictState) Label() string {
	switch c {
	case ConflictNo:
		return "ok"
	case ConflictYes:
		return "CONFLICT"
	}
	return "?"
}
