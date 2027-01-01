package titlematch

import "testing"

func TestScore(t *testing.T) {
	cases := []struct {
		a, b string
		ok   bool
	}{
		{"Naruto", "naruto", true},
		{"Naruto: Shippuden", "Naruto Shippuden", true},
		{"Black Clover", "Black Clover", true},
		{"Naruto", "Naruto OVA9: Sunny Side Battle", false},
		{"Naruto", "Boruto: Naruto Next Generations", false},
		{"Attack on Titan", "Attack on Titan Season 2", false},
		{"", "Naruto", false},
	}
	for _, c := range cases {
		sc := Score(c.a, c.b)
		if (sc >= 50) != c.ok {
			t.Errorf("Score(%q,%q) = %d, want match=%v", c.a, c.b, sc, c.ok)
		}
	}
	if Score("Naruto", "Naruto") != 100 {
		t.Error("exact match should be 100")
	}
}

func TestRank(t *testing.T) {
	// A title that starts with the query outranks one that only mentions it.
	if Rank("naruto", "Naruto OVA9: Sunny Side Battle") <= Rank("naruto", "Boruto: Naruto Next Generations") {
		t.Error("prefix title should rank above later mention")
	}
	if Rank("naruto", "Naruto") != 150 {
		t.Errorf("exact match Rank = %d, want 150", Rank("naruto", "Naruto"))
	}
}

func TestPrefixScore(t *testing.T) {
	if PrefixScore("Doraemon", "Doraemon (2005)") != 45 {
		t.Error("expected prefix fallback match for Doraemon (2005)")
	}
	if PrefixScore("Doraemon", "Doraemon") != 0 {
		t.Error("exact title is not a prefix-only match")
	}
	if PrefixScore("Doraemon", "Stand by Me Doraemon") != 0 {
		t.Error("later mention is not a prefix match")
	}
}

func TestNorm(t *testing.T) {
	if got := Norm("  Naruto: Shippuden!! "); got != "naruto shippuden" {
		t.Errorf("Norm = %q", got)
	}
}
