// Package titlematch scores how well two anime titles match. It is used to
// rank search results and to pick the right title when one provider has to
// stand in for another.
package titlematch

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	// Provider-only qualifiers appended to otherwise identical titles.
	qualifierRe = regexp.MustCompile(`(?i)\((?:dub|sub|tv|uncensored|uncut|english|japanese|multi\s*sub|multi\s*dub)\)`)
	ordinalRe   = regexp.MustCompile(`\b([0-9]+)(?:st|nd|rd|th)\s+(season|part|cour)\b`)
	shortSRe    = regexp.MustCompile(`\bs([0-9]{1,2})\b`)
	zeroPadRe   = regexp.MustCompile(`\b(season|part|cour)\s+0+([0-9]+)\b`)
	romanPartRe = regexp.MustCompile(`\b(part|season|cour|chapter|volume|stage|phase|act|book)\s+(vi{1,3}|iv|ix|i{1,3}|v|x)\b`)
	romanValues = map[string]int{
		"i": 1, "ii": 2, "iii": 3, "iv": 4, "v": 5,
		"vi": 6, "vii": 7, "viii": 8, "ix": 9, "x": 10,
	}
)

// Norm lowercases and reduces a title to space-separated alphanumeric tokens.
func Norm(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte(' ')
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// GroupKey returns the canonical dedupe key for unified search/catalog rows.
// On top of Norm it ignores common provider-only qualifiers ("(Dub)", "(TV)")
// and canonicalizes season/part spellings ("2nd Season", "S2" → "season 2",
// "Part II" → "part 2", "&" → "and") so differently worded listings of one
// show share a group.
func GroupKey(s string) string {
	s = strings.ReplaceAll(s, "&", " and ")
	s = qualifierRe.ReplaceAllString(s, " ")
	n := Norm(s)
	n = ordinalRe.ReplaceAllString(n, "$2 $1")
	n = shortSRe.ReplaceAllString(n, "season $1")
	n = romanPartRe.ReplaceAllStringFunc(n, func(match string) string {
		parts := strings.Fields(match)
		if len(parts) != 2 {
			return match
		}
		v, ok := romanValues[parts[1]]
		if !ok {
			return match
		}
		return parts[0] + " " + strconv.Itoa(v)
	})
	n = zeroPadRe.ReplaceAllString(n, "$1 $2")
	// Re-run Norm so the substituted tokens are cleaned up consistently.
	return Norm(n)
}

// LooseKey extends GroupKey with plural-insensitive tokens so near-identical
// listings ("Titan Arc" / "Titans Arc") still merge. Callers use it only for
// grouping/matching, never for strict equality checks.
func LooseKey(s string) string {
	n := GroupKey(s)
	if n == "" {
		return ""
	}
	tokens := strings.Fields(n)
	for i, t := range tokens {
		tokens[i] = singular(t)
	}
	return strings.Join(tokens, " ")
}

func singular(t string) string {
	if len(t) <= 3 || !strings.HasSuffix(t, "s") {
		return t
	}
	if strings.HasSuffix(t, "ss") || strings.HasSuffix(t, "us") || strings.HasSuffix(t, "is") || t == "news" || t == "series" {
		return t
	}
	return t[:len(t)-1]
}

// Same reports whether two titles belong to the same unified group.
func Same(a, b string) bool {
	ka, kb := GroupKey(a), GroupKey(b)
	if ka == "" || kb == "" {
		return false
	}
	if ka == kb {
		return true
	}
	return LooseKey(a) == LooseKey(b)
}

// PrefixScore is a low-priority match for titles that start with the query
// followed by a qualifier, e.g. "Doraemon" → "Doraemon (2005)". It is below
// the 50 match threshold so exact/near-exact titles always win, but callers
// can use it as a last-resort fallback when nothing stricter exists.
func PrefixScore(query, title string) int {
	nq, nt := Norm(query), Norm(title)
	if nq == "" || nt == "" {
		return 0
	}
	if strings.HasPrefix(nt, nq+" ") {
		return 45
	}
	return 0
}

// Rank is Score plus a prefix bonus for search ordering: a title that starts
// with the query ranks above one that merely mentions it later. Use Rank for
// sorting results; use Score when deciding whether two titles are the same show.
func Rank(query, title string) int {
	nq, nt := Norm(query), Norm(title)
	if nq == "" || nt == "" {
		return 0
	}
	if nq == nt {
		return 150
	}
	if qk := GroupKey(query); qk != "" && qk == GroupKey(title) {
		return 150
	}
	sc := Score(query, title)
	if strings.HasPrefix(nt, nq+" ") {
		sc += 50
	}
	return sc
}

// RankAny returns the best Rank across a title and its aliases.
func RankAny(query string, candidates ...string) int {
	best := 0
	for _, c := range candidates {
		if sc := Rank(query, c); sc > best {
			best = sc
		}
	}
	return best
}

// ScoreAny returns the best strict Score across a title and its aliases.
func ScoreAny(a string, candidates ...string) int {
	best := 0
	for _, c := range candidates {
		if sc := Score(a, c); sc > best {
			best = sc
		}
	}
	return best
}

// MatchScore scores a query against a title/alias set for unified match
// selection: canonical (or loose plural) equality scores 100/95, then strict
// Score, then PrefixScore as a last-resort fallback.
func MatchScore(query string, candidates ...string) int {
	qk, lk := GroupKey(query), LooseKey(query)
	best := 0
	for _, c := range candidates {
		sc := 0
		switch {
		case qk != "" && GroupKey(c) == qk:
			sc = 100
		case lk != "" && LooseKey(c) == lk:
			sc = 95
		default:
			if s := Score(query, c); s >= 50 {
				sc = s
			} else {
				sc = PrefixScore(query, c)
			}
		}
		if sc > best {
			best = sc
		}
	}
	return best
}

// Score rates a against b: 100 exact (after normalization), 60-89 near-equal
// containment, 0-55 token overlap. Callers that need a real match require
// >= 50, so spin-offs and sequels with extra words do not qualify.
func Score(a, b string) int {
	na, nb := Norm(a), Norm(b)
	if na == "" || nb == "" {
		return 0
	}
	if na == nb {
		return 100
	}
	if strings.Contains(na, nb) || strings.Contains(nb, na) {
		lmin, lmax := len(na), len(nb)
		if lmin > lmax {
			lmin, lmax = lmax, lmin
		}
		if lmin*5 >= lmax*4 {
			return 60 + 29*lmin/lmax
		}
	}
	ta, tb := strings.Fields(na), strings.Fields(nb)
	set := make(map[string]bool, len(ta))
	for _, t := range ta {
		set[t] = true
	}
	common := 0
	for _, t := range tb {
		if set[t] {
			common++
			delete(set, t)
		}
	}
	max := len(ta)
	if len(tb) > max {
		max = len(tb)
	}
	if max == 0 {
		return 0
	}
	return 55 * common / max
}
