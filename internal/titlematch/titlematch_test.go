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

func TestGroupKey(t *testing.T) {
	same := [][2]string{
		{"Attack on Titan 2nd Season", "Attack on Titan Season 2"},
		{"Mob Psycho 100 S2", "Mob Psycho 100 Season 2"},
		{"Mob Psycho 100 Season 02", "Mob Psycho 100 Season 2"},
		{"Attack on Titan Part II", "Attack on Titan Part 2"},
		{"Kaguya-sama: Love & War", "Kaguya-sama: Love and War"},
		{"Naruto", "NARUTO (Dub)"},
		{"Bleach (TV)", "Bleach"},
		{"Tokyo Revengers: War of the Three Titan Arc", "Tokyo Revengers: War of the Three Titans Arc"},
	}
	for _, c := range same {
		if !Same(c[0], c[1]) {
			t.Errorf("Same(%q, %q) = false, keys %q / %q", c[0], c[1], GroupKey(c[0]), GroupKey(c[1]))
		}
	}
	if Same("Naruto", "Naruto: Shippuden") {
		t.Error("sequel should stay a separate group")
	}
	if Same("Attack on Titan", "Attack on Titan Season 2") {
		t.Error("season should stay a separate group")
	}
	if Same("", "") {
		t.Error("empty titles are not the same show")
	}
}

func TestRankAliasHelpers(t *testing.T) {
	// Canonical GroupKey equality counts as an exact rank even when the
	// season spelling differs.
	if got := Rank("attack on titan 2nd season", "Attack on Titan Season 2"); got != 150 {
		t.Errorf("GroupKey Rank = %d, want 150", got)
	}
	if got := RankAny("shingeki no kyojin", "Attack on Titan", "Shingeki no Kyojin"); got != 150 {
		t.Errorf("alias RankAny = %d, want 150", got)
	}
	if got := ScoreAny("gintama the final", "Gintama: THE VERY FINAL", "Gintama: The Final"); got != 100 {
		t.Errorf("alias ScoreAny = %d, want 100", got)
	}
	if got := MatchScore("Shingeki no Kyojin", "Attack on Titan", "Shingeki no Kyojin"); got != 100 {
		t.Errorf("alias MatchScore = %d, want 100", got)
	}
	if got := MatchScore("Tokyo Revengers: War of the Three Titans Arc", "Tokyo Revengers: War of the Three Titan Arc"); got != 95 {
		t.Errorf("loose MatchScore = %d, want 95", got)
	}
	if got := MatchScore("Doraemon", "Doraemon (2005)"); got != 45 {
		t.Errorf("prefix MatchScore = %d, want 45", got)
	}
	if got := MatchScore("Unrelated Show", "Naruto"); got != 0 {
		t.Errorf("unrelated MatchScore = %d, want 0", got)
	}
}
