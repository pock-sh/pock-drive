package core

import (
	"math"
	"strings"
	"testing"
)

func TestQueryWords(t *testing.T) {
	got := strings.Join(queryWords(`Where's the "RFI-042" bracket at C/7? (rev 3.2) rfi-042`, 16), "|")
	if got != "where's|the|rfi-042|bracket|at|c/7|rev|3.2" {
		t.Fatal(got)
	}
	if n := len(queryWords(strings.Repeat("a b c d e f g h i j k l m n o p q r ", 2), 16)); n != 16 {
		t.Fatal(n)
	}
}

func TestLexemeAndNeed(t *testing.T) {
	for in, want := range map[string]string{`'report'`: "report", `'rfi-042' <-> 'rfi' <-> '042'`: "", `''`: "", `'it''s'`: ""} {
		if got := lexeme(in); got != want {
			t.Fatalf("lexeme(%s) = %q", in, got)
		}
	}
	for _, c := range []struct{ n, want int }{{0, 0}, {1, 1}, {2, 1}, {3, 2}, {4, 2}, {5, 3}, {8, 4}} {
		if got := need(c.n, 0.5); got != c.want {
			t.Fatalf("need(%d) = %d", c.n, got)
		}
	}
	if q := (terms{en: []string{`'fire'`, `'rfi-042' <-> 'rfi'`}}).orQuery(); q != `('fire') | ('rfi-042' <-> 'rfi')` {
		t.Fatal(q)
	}
}

func TestRelevanceMaps(t *testing.T) {
	tu := DefaultSearchTuning
	if tu.simRelevance(0.55) != 0 || tu.simRelevance(0.9) != 1 || math.Abs(tu.simRelevance(0.70)-0.5) > 1e-9 {
		t.Fatal("simRelevance")
	}
	if r := tu.rerankRelevance(tu.RerankCenter); math.Abs(r-0.5) > 1e-9 {
		t.Fatal(r)
	}
	if tu.rerankRelevance(-10) > tu.RerankSupported || tu.rerankRelevance(3) < relStrong {
		t.Fatal("rerank band")
	}
	h := &hit{exactText: true, sim: 0.5}
	if tu.fallbackRelevance(h) != 0.7 {
		t.Fatal(tu.fallbackRelevance(h))
	}
}

func TestRerankDoc(t *testing.T) {
	d := rerankDoc("Spec.pdf", []string{"  first   passage ", "first   passage", strings.Repeat("é", 50)}, 20)
	if !strings.HasPrefix(d, "Spec.pdf\nfirst passage\n") || !strings.HasSuffix(d, "…") || len(d) > 60 {
		t.Fatalf("%q", d)
	}
	if rerankDoc("Folder", nil, 100) != "Folder" {
		t.Fatal("name only")
	}
}
