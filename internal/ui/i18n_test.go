package ui

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The page ships its translations as a JSON block so browsers can parse them
// with JSON.parse and tests can read the same table without a JS engine.
var (
	i18nBlockRE = regexp.MustCompile(`(?s)<script type="application/json" id="i18n">(.*?)</script>`)
	// Attribute-style markers and the chip label table capture the key directly.
	i18nAttrREs = []*regexp.Regexp{
		regexp.MustCompile(`data-i18n="([^"]+)"`),
		regexp.MustCompile(`data-i18n-title="([^"]+)"`),
		regexp.MustCompile(`data-i18n-aria="([^"]+)"`),
		regexp.MustCompile(`label:\s*'([^']+)'`),
	}
	// Calls that name a key in a string literal: t('key', params),
	// errKey('key', params) and showBanner('key', params).
	i18nCallREs = []*regexp.Regexp{
		regexp.MustCompile(`\bt\(([^)]*)\)`),
		regexp.MustCompile(`errKey\(([^)]*)\)`),
		regexp.MustCompile(`showBanner\(([^)]*)\)`),
	}
	i18nStringRE      = regexp.MustCompile(`'([^']*)'`)
	i18nPlaceholderRE = regexp.MustCompile(`\{([A-Za-z]+)\}`)
)

// sameTextAllowed lists keys whose English and Chinese text is intentionally
// identical (the language toggle labels name their own language).
var sameTextAllowed = map[string]bool{"langZh": true, "langEn": true}

// pageWithTable splits the embedded page into the parsed translation table and
// the rest of the page (stylesheet, markup, script).
func pageWithTable(t *testing.T) (map[string]map[string]string, string) {
	t.Helper()
	page := string(indexHTML)
	m := i18nBlockRE.FindStringSubmatchIndex(page)
	if m == nil {
		t.Fatal(`index.html has no <script type="application/json" id="i18n"> block`)
	}
	var table map[string]map[string]string
	if err := json.Unmarshal([]byte(page[m[2]:m[3]]), &table); err != nil {
		t.Fatalf("i18n block is not valid JSON: %v", err)
	}
	return table, page[:m[0]] + page[m[1]:]
}

func sortedKeys[M ~map[string]V, V any](m M) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func placeholders(s string) string {
	names := []string{}
	for _, m := range i18nPlaceholderRE.FindAllStringSubmatch(s, -1) {
		names = append(names, m[1])
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

// TestI18NTableKeysMatch pins the two languages to the same key set, with no
// empty and no untranslated value.
func TestI18NTableKeysMatch(t *testing.T) {
	table, _ := pageWithTable(t)
	en, zh := table["en"], table["zh"]
	if len(en) == 0 || len(zh) == 0 {
		t.Fatalf("i18n table needs en and zh, got %d and %d keys", len(en), len(zh))
	}
	onlyEn, onlyZh := []string{}, []string{}
	for _, k := range sortedKeys(en) {
		if _, ok := zh[k]; !ok {
			onlyEn = append(onlyEn, k)
		}
	}
	for _, k := range sortedKeys(zh) {
		if _, ok := en[k]; !ok {
			onlyZh = append(onlyZh, k)
		}
	}
	if len(onlyEn) > 0 || len(onlyZh) > 0 {
		t.Fatalf("language keys differ: only en %v, only zh %v", onlyEn, onlyZh)
	}
	for _, key := range sortedKeys(en) {
		if strings.TrimSpace(en[key]) == "" || strings.TrimSpace(zh[key]) == "" {
			t.Errorf("%q is empty in one language: en=%q zh=%q", key, en[key], zh[key])
		}
		if en[key] == zh[key] && !sameTextAllowed[key] {
			t.Errorf("%q is not translated: both languages say %q", key, en[key])
		}
		if want, got := placeholders(en[key]), placeholders(zh[key]); want != got {
			t.Errorf("%q placeholders differ: en has %q, zh has %q", key, want, got)
		}
	}
}

// TestI18NKeysAreUsed checks both directions: every key the page asks for is in
// the table, and every table key is actually rendered somewhere.
func TestI18NKeysAreUsed(t *testing.T) {
	table, outside := pageWithTable(t)
	used := map[string]bool{}
	for _, re := range i18nAttrREs {
		for _, m := range re.FindAllStringSubmatch(outside, -1) {
			used[m[1]] = true
		}
	}
	for _, re := range i18nCallREs {
		for _, m := range re.FindAllStringSubmatch(outside, -1) {
			for _, q := range i18nStringRE.FindAllStringSubmatch(m[1], -1) {
				used[q[1]] = true
			}
		}
	}
	if len(used) < 20 {
		t.Fatalf("found only %d translated strings in the page; the scan is broken", len(used))
	}
	for _, key := range sortedKeys(used) {
		if _, ok := table["en"][key]; !ok {
			t.Errorf("page uses %q, which is missing from the i18n table", key)
		}
	}
	for _, key := range sortedKeys(table["en"]) {
		if !used[key] {
			t.Errorf("i18n table key %q is never used by the page", key)
		}
	}
}

// TestI18NLanguageToggleWiring checks the switch exists in the header actions
// and that the persistence / first-visit / <html lang> wiring is present.
func TestI18NLanguageToggleWiring(t *testing.T) {
	_, page := pageWithTable(t)
	for _, want := range []string{
		`<html lang="en">`,
		`class="actions"`,
		`role="group"`,
		`data-lang="zh"`,
		`data-lang="en"`,
		`aria-pressed="false"`,
		"localStorage.getItem",
		"localStorage.setItem",
		"navigator.language",
		"document.documentElement.lang",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("page is missing %q", want)
		}
	}
	// The toggle sits in the header actions block (margin-left:auto, i.e. the
	// top-right corner), before the summary chips.
	actions := strings.Index(page, `class="actions"`)
	zh, en := strings.Index(page, `data-lang="zh"`), strings.Index(page, `data-lang="en"`)
	chips := strings.Index(page, `id="chips"`)
	if actions < 0 || zh < actions || en < zh || chips < en {
		t.Errorf("language toggle is not in the header actions: actions=%d zh=%d en=%d chips=%d", actions, zh, en, chips)
	}
}

// TestI18NNoHardcodedUIText guards against a new English or Chinese string
// being pasted into the markup or the script instead of the table.
func TestI18NNoHardcodedUIText(t *testing.T) {
	_, page := pageWithTable(t)
	if han := regexp.MustCompile(`\p{Han}`); han.MatchString(page) {
		t.Errorf("Chinese text outside the i18n table: %q", han.FindString(page))
	}
	for _, phrase := range []string{
		"No open pull requests", "Collect now", "just now", "m ago", "h ago", "d ago",
		"no conflict", "conflict ?", "CI pass", "CI running", "CI fail", "no CI", "CI ?",
		"changes requested", "review required", "no review", "review ?",
		"up to date", "behind ?", "CI checks (", "(no title)",
		"gh collection failed", "Cannot reach pr-sync", "invalid response (HTTP",
		"Switch to English", "Switch to Chinese", "Interface language", "Open pull requests",
	} {
		if strings.Contains(page, phrase) {
			t.Errorf("hardcoded UI text %q outside the i18n table", phrase)
		}
	}
}
