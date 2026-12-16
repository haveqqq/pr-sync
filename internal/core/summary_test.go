package core_test

import (
	"testing"

	"github.com/haveqqq/pr-sync/internal/core"
)

func TestSummarizeCountsEveryRowOnce(t *testing.T) {
	mk := func(repo string, conflict core.ConflictState, ci core.CIState, review core.ReviewState, behind int, errText string) core.Row {
		return core.Row{
			Ref:      core.Ref{Owner: "o", Repo: repo, Number: 1},
			Conflict: conflict, CI: ci, Review: review, Behind: behind, Error: errText,
		}
	}
	rows := []core.Row{
		mk("conflict", core.ConflictYes, core.CIGreen, core.ReviewNone, 0, ""),
		mk("cifail", core.ConflictNo, core.CIFailing, core.ReviewNone, 0, ""),
		// A row that only lost "behind" still counts by the risk it does know.
		mk("partial", core.ConflictNo, core.CIFailing, core.ReviewNone, -1, "compare failed"),
		mk("changes", core.ConflictNo, core.CIGreen, core.ReviewChanges, 0, ""),
		mk("behind", core.ConflictNo, core.CIGreen, core.ReviewApproved, 4, ""),
		mk("waiting", core.ConflictNo, core.CIGreen, core.ReviewRequired, 0, ""),
		mk("broken", core.ConflictUnknown, core.CIUnknown, core.ReviewUnknown, -1, "gh exploded"),
	}
	got := core.Summarize(rows)
	want := core.Summary{Open: 7, Conflict: 1, CIFailing: 2, Changes: 1, Behind: 1, Waiting: 1, Unverified: 1}
	if got != want {
		t.Fatalf("Summarize = %+v, want %+v", got, want)
	}
	if got.Open != got.Conflict+got.CIFailing+got.Changes+got.Behind+got.Waiting+got.Unverified {
		t.Fatalf("buckets do not add up to open: %+v", got)
	}
}

func TestSummarizeEmpty(t *testing.T) {
	if got := core.Summarize(nil); got != (core.Summary{}) {
		t.Fatalf("Summarize(nil) = %+v, want zero", got)
	}
}
