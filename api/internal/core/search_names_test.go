package core

import (
	"os"
	"strings"
	"testing"

	"github.com/pgvector/pgvector-go"
)

func TestNormName(t *testing.T) {
	for _, c := range []struct{ name, kind, want string }{
		{"stark-residences", "folder", "stark residences"},
		{"floor-atlas.pdf", "file", "floor atlas"},
		{"level-30-plan.png", "file", "level 30 plan"},
		{"Avengers Tower (2024)", "folder", "avengers tower 2024"},
		{"890 Fifth Avenue", "folder", "890 fifth avenue"},
		{"Café Résumé.docx", "file", "cafe resume"},
		{"ÉTUDE_Ø.v2.pdf", "file", "etude o v2"},
		{"report.v2", "folder", "report v2"}, // folders keep their "extension"
		{"  __ ", "folder", ""},
	} {
		if got := normName(c.name, c.kind); got != c.want {
			t.Errorf("normName(%q, %s) = %q, want %q", c.name, c.kind, got, c.want)
		}
	}
}

func TestNameClass(t *testing.T) {
	for _, c := range []struct {
		q, name, kind string
		all           bool
		want          int
	}{
		{"Avengers Tower", "Avengers Tower", "folder", true, nameExact},
		{"avengers tower", "AVENGERS TOWER", "folder", true, nameExact},
		{"stark residences", "stark-residences", "folder", true, nameExact},
		{"floor atlas", "floor-atlas.pdf", "file", true, nameExact},
		{"cafe", "Café", "folder", true, nameExact},
		{"890 fifth", "890 Fifth Avenue", "folder", true, namePrefix},
		{"890 fif", "890 Fifth Avenue", "folder", true, namePrefix},
		{"avengers", "Avengers Tower (2024)", "folder", true, namePrefix},
		{"fifth 890", "890 Fifth Avenue", "folder", true, nameWords},
		{"fifth avenue 890", "890 Fifth Avenue", "folder", true, nameWords},
		{"890-fifth", "890 Fifth Avenue", "folder", true, namePrefix},
		{"baxter tower", "Baxxter Tower 4 Baxter Plaza", "folder", true, nameWords},
		{"tower", "Watchtower.png", "file", true, nameContains},
		{"tower", "Watchtower.png", "file", false, nameNone},
		{"fire safety", "Report.pdf", "file", false, nameNone},
	} {
		nq := newNameQuery(c.q, nil, nil)
		if got := nq.class(c.name, c.kind, c.all); got != c.want {
			t.Errorf("class(%q, %q) = %d, want %d", c.q, c.name, got, c.want)
		}
	}
	// Telling words and their stems: "reports" starts a word as "report".
	nq := newNameQuery("the fire reports", []string{"fire", "reports"}, []string{"fire", "report"})
	if got := nq.class("Fire_Report_Collins.pdf", "file", true); got != nameWords {
		t.Errorf("stems: %d", got)
	}
}

func TestNameTierAndLabels(t *testing.T) {
	if nameTier(nameContains) != 0 || nameTier(namePartial) != 0 || nameTier(nameWords) != nameWords {
		t.Fatal("tiers")
	}
	for class, want := range map[int]string{nameExact: "exact", namePrefix: "prefix", nameWords: "words", nameContains: "contains", nameNone: ""} {
		if got := nameMatchLabel(class, ""); got != want {
			t.Errorf("label %d = %q", class, got)
		}
	}
	if nameMatchLabel(namePartial, "typo") != "typo" || nameMatchLabel(namePartial, "") != "partial" {
		t.Fatal("partial labels")
	}
	// Relevance agrees with the order classes rank in.
	if !(classRelevance(nameExact) > classRelevance(namePrefix) && classRelevance(namePrefix) > classRelevance(nameWords) &&
		classRelevance(nameWords) > classRelevance(nameContains) && classRelevance(nameContains) >= 0.7) {
		t.Fatal("class relevance must fall with the class and read as strong")
	}
}

func TestCmpTier(t *testing.T) {
	folder := &hit{nameClass: nameWords, folder: true}
	file := &hit{nameClass: nameWords}
	exactFile := &hit{nameClass: nameExact}
	content := &hit{order: 3 / 61.0}
	if cmpTier(exactFile, folder) != -1 || cmpTier(folder, file) != -1 || cmpTier(file, content) != -1 || cmpTier(content, &hit{}) != 0 {
		t.Fatal("tier order")
	}
	// Below a tier, folders get no preference: fusion decides.
	if cmpTier(&hit{nameClass: nameContains, folder: true}, &hit{nameClass: nameContains}) != 0 {
		t.Fatal("contains is not a tier")
	}
}

func TestMonotonicScores(t *testing.T) {
	items := make([]SearchHit, 4)
	monotonicScores(items, []float64{1 / 61.0, 2 / 61.0, 1.5 / 61, 1.8 / 61})
	if items[0].Score != 1 {
		t.Fatalf("first: %v", items[0].Score)
	}
	for i := 1; i < len(items); i++ {
		if items[i].Score > items[i-1].Score {
			t.Fatalf("score rises at %d: %v", i, items)
		}
	}
}

// The fold table in Go and in the migration's drive_fold are one table.
func TestFoldMatchesMigration(t *testing.T) {
	b, err := os.ReadFile("../../migrations/0044_search_name_fold.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(b)
	if !strings.Contains(sql, "'"+foldFrom+"'") || !strings.Contains(sql, "'"+foldTo+"'") {
		t.Fatal("0044 drive_fold's translate() differs from foldFrom/foldTo")
	}
	if len([]rune(foldFrom)) != len([]rune(foldTo)) {
		t.Fatal("fold table lengths differ")
	}
	// Both sides normalise to NFC before folding.
	if !strings.Contains(sql, "lower(normalize($1, NFC))") {
		t.Fatal("0044 drive_fold doesn't normalise to NFC first")
	}
	if got, want := foldName("Cafe\u0301 Mjo\u0308lnir"), foldName("Caf\u00e9 Mj\u00f6lnir"); got != want || got != "cafe mjolnir" {
		t.Fatalf("decomposed %q, composed %q", got, want)
	}
}

// The SQL list of macOS noise names is MacNoise's.
func TestMacNoiseSQL(t *testing.T) {
	for _, n := range append([]string{"._IMG_0412.jpeg"}, macNoiseNames...) {
		if !MacNoise(n) {
			t.Errorf("%q is not MacNoise", n)
		}
	}
	if !strings.Contains(sqlNotMacNoise, `'.\_%'`) {
		t.Fatal("._ files")
	}
}

func TestQueryVecCache(t *testing.T) {
	c := &queryVecCache{max: 2}
	v := func(x float32) pgvector.Vector { return pgvector.NewVector([]float32{x}) }
	c.put(queryVecKey("m", "task: q | A  B"), v(1))
	if got, ok := c.get(queryVecKey("m", "task: q | a b")); !ok || got.Slice()[0] != 1 {
		t.Fatal("case and spaces fold into one key")
	}
	if _, ok := c.get(queryVecKey("other-model", "task: q | a b")); ok {
		t.Fatal("another model is another vector")
	}
	c.put("k2", v(2))
	c.get(queryVecKey("m", "task: q | a b")) // most recent now
	c.put("k3", v(3))                        // evicts k2
	if _, ok := c.get("k2"); ok {
		t.Fatal("least recently used should go")
	}
	if _, ok := c.get(queryVecKey("m", "task: q | a b")); !ok {
		t.Fatal("recently used should stay")
	}
}

// Each person has their own cache, and only the people who searched last
// keep one.
func TestQueryVecCachePerUser(t *testing.T) {
	u := &userVecCaches{max: 2}
	v := pgvector.NewVector([]float32{1})
	u.of("a").put("k", v)
	if _, ok := u.of("b").get("k"); ok {
		t.Fatal("b read a's cached query")
	}
	if _, ok := u.of("a").get("k"); !ok {
		t.Fatal("a's own query not cached")
	}
	u.of("c") // b, then a, are the least recent... a was just used: b goes
	if _, ok := u.of("a").get("k"); !ok {
		t.Fatal("the most recent people keep their cache")
	}
	if len(u.m) != 2 {
		t.Fatalf("want 2 people kept, got %d", len(u.m))
	}
}
