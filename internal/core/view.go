package core

import (
	"fmt"
	"sort"
	"strings"
)

// FilterKey selects one Risk bucket; FilterAll keeps every row. The panel
// chips and `status --filter` use the same names.
type FilterKey string

const (
	FilterAll        FilterKey = "all"
	FilterConflict   FilterKey = "conflict"
	FilterCIFailing  FilterKey = "ci-failing"
	FilterChanges    FilterKey = "changes-requested"
	FilterBehind     FilterKey = "behind"
	FilterWaiting    FilterKey = "waiting"
	FilterUnverified FilterKey = "unverified"
)

// ParseFilterKey accepts the table form ("ci-failing") and the chip form
// ("ci_failing").
func ParseFilterKey(s string) (FilterKey, error) {
	k := FilterKey(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "_", "-"))
	switch k {
	case FilterAll, FilterConflict, FilterCIFailing, FilterChanges, FilterBehind, FilterWaiting, FilterUnverified:
		return k, nil
	}
	return FilterAll, fmt.Errorf("unknown filter %q: want one of %s, %s, %s, %s, %s, %s, %s",
		s, FilterAll, FilterConflict, FilterCIFailing, FilterChanges, FilterBehind, FilterWaiting, FilterUnverified)
}

// RiskKey names the bucket a row falls into. It is RiskOf's stable name, so
// filtering and the table's summary can never disagree.
func RiskKey(r Row) FilterKey { return FilterKey(RiskOf(r).String()) }

// FilterRows keeps the rows in one bucket; FilterAll keeps them all, in order.
func FilterRows(rows []Row, key FilterKey) []Row {
	if key == "" || key == FilterAll {
		return rows
	}
	out := make([]Row, 0, len(rows))
	for _, r := range rows {
		if RiskKey(r) == key {
			out = append(out, r)
		}
	}
	return out
}

// SortColumn is a table column the rows can be ordered by.
type SortColumn string

const (
	// SortRisk is the default: the risk order SortRows produces.
	SortRisk    SortColumn = "risk"
	SortRepo    SortColumn = "repo"
	SortNumber  SortColumn = "number"
	SortUpdated SortColumn = "updated"
	SortBehind  SortColumn = "behind"
)

// ParseSortColumn accepts a column name; empty means the default order.
func ParseSortColumn(s string) (SortColumn, error) {
	c := SortColumn(strings.ToLower(strings.TrimSpace(s)))
	switch c {
	case "", SortRisk, SortRepo, SortNumber, SortUpdated, SortBehind:
		return c, nil
	}
	return "", fmt.Errorf("unknown sort column %q: want one of %s, %s, %s, %s, %s",
		s, SortRepo, SortNumber, SortUpdated, SortBehind, SortRisk)
}

// columnValue extracts one row's sortable value; ok is false for a value the
// row does not know (empty update time, behind == -1).
func columnValue(r Row, col SortColumn) (num int64, str string, ok bool) {
	switch col {
	case SortRepo:
		return 0, strings.ToLower(r.Repo), r.Repo != ""
	case SortNumber:
		return int64(r.Number), "", r.Number > 0
	case SortUpdated:
		if r.Updated.IsZero() {
			return 0, "", false
		}
		return r.Updated.Unix(), "", true
	case SortBehind:
		if r.Behind < 0 {
			return 0, "", false
		}
		return int64(r.Behind), "", true
	}
	return 0, "", false
}

// SortRowsBy orders rows by one column, ascending unless desc is set. Unknown
// values sink to the bottom in both directions, and ref names break ties, so
// the same data always renders the same way.
func SortRowsBy(rows []Row, col SortColumn, desc bool) {
	if col == "" || col == SortRisk {
		SortRows(rows)
		return
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		an, as, aok := columnValue(a, col)
		bn, bs, bok := columnValue(b, col)
		if aok != bok {
			return aok
		}
		if aok {
			var c int
			if col == SortRepo {
				c = strings.Compare(as, bs)
			} else {
				switch {
				case an < bn:
					c = -1
				case an > bn:
					c = 1
				}
			}
			if c != 0 {
				if desc {
					return c > 0
				}
				return c < 0
			}
		}
		return a.Ref.String() < b.Ref.String()
	})
}
