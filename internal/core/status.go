package core

import (
	"encoding/json"
	"fmt"
	"sort"
	"time"
)

// CIState is the rolled-up CI verdict for one PR.
type CIState string

const (
	CIGreen   CIState = "green"
	CIFailing CIState = "failing"
	CIPending CIState = "pending"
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
}

// CIFromChecks folds individual checks into one verdict. Failing wins over
// pending, pending over green; an empty rollup is CINone.
func CIFromChecks(checks []Check) CIState {
	if len(checks) == 0 {
		return CINone
	}
	var pending bool
	for _, c := range checks {
		if c.TypeName == "StatusContext" {
			switch c.State {
			case "FAILURE", "ERROR":
				return CIFailing
			case "PENDING", "":
				pending = true
			}
			continue
		}
		switch c.Conclusion {
		case "FAILURE", "TIMED_OUT", "CANCELLED", "ACTION_REQUIRED", "STARTUP_FAILURE":
			return CIFailing
		case "SUCCESS", "NEUTRAL", "SKIPPED":
			// nothing to do
		default:
			// empty conclusion, or an in-flight run
			pending = true
		}
		if c.Status != "" && c.Status != "COMPLETED" {
			pending = true
		}
	}
	if pending {
		return CIPending
	}
	return CIGreen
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
	Checks     []Check       `json:"checks,omitempty"`
	Error      string        `json:"error,omitempty"`
}

// Summary counts rows per risk bucket. The buckets add up to Open.
type Summary struct {
	Open       int `json:"open"`
	Conflict   int `json:"conflict"`
	CIFailing  int `json:"ci_failing"`
	Changes    int `json:"changes_requested"`
	Behind     int `json:"behind"`
	Waiting    int `json:"waiting"`
	Unverified int `json:"unverified"`
}

// Summarize buckets every row by RiskOf.
func Summarize(rows []Row) Summary {
	s := Summary{Open: len(rows)}
	for _, r := range rows {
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
