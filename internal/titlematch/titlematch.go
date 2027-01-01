// Package titlematch scores how well two anime titles match. It is used to
// rank search results and to pick the right title when one provider has to
// stand in for another.
package titlematch

import "strings"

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
	sc := Score(query, title)
	nq, nt := Norm(query), Norm(title)
	if nq != "" && (nt == nq || strings.HasPrefix(nt, nq+" ")) {
		sc += 50
	}
	return sc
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
