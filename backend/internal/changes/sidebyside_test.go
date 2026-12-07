package changes

import (
	"fmt"
	"strings"
	"testing"
)

func ops(rows []Row) string {
	var out []string
	for _, r := range rows {
		switch r.Op {
		case RowSkip:
			out = append(out, fmt.Sprintf("skip %d", r.Count))
		case RowChanged:
			out = append(out, fmt.Sprintf("%s → %s", r.Left, r.Right))
		case RowRemoved:
			out = append(out, "- "+r.Left)
		case RowAdded:
			out = append(out, "+ "+r.Right)
		default:
			out = append(out, r.Left)
		}
	}
	return strings.Join(out, " | ")
}

func TestSideBySide(t *testing.T) {
	var a, b []string
	for i := range 20 {
		a = append(a, fmt.Sprintf("l%d", i))
		b = append(b, fmt.Sprintf("l%d", i))
	}
	b[10] = "L10"
	b = append(b[:15], append([]string{"new"}, b[15:]...)...)
	got := ops(SideBySide(strings.Join(a, "\n")+"\n", strings.Join(b, "\n")+"\n"))
	want := "skip 7 | l7 | l8 | l9 | l10 → L10 | l11 | l12 | l13 | l14 | + new | l15 | l16 | l17 | skip 2"
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	rows := SideBySide("a\nb\n", "a\nc\n")
	if rows[1].LeftLine != 2 || rows[1].RightLine != 2 {
		t.Errorf("line numbers: %+v", rows[1])
	}
	if got := ops(SideBySide("", "x\n")); got != "+ x" {
		t.Errorf("from nothing: %s", got)
	}
}

func TestMaskedValuesSayOnlyWhetherTheyChanged(t *testing.T) {
	from := map[string]any{"data": map[string]any{"A": "h1", "B": "h1", "C": "h1"}, "metadata": map[string]any{"name": "x"}}
	to := map[string]any{"data": map[string]any{"A": "h1", "B": "h2", "D": "h1"}, "metadata": map[string]any{"name": "x"}}
	a, b := Masked("configmaps", from, to)
	ya, yb := YAML(a), YAML(b)
	for _, s := range []string{ya, yb} {
		if strings.Contains(s, "h1") || strings.Contains(s, "h2") {
			t.Errorf("a hash is shown:\n%s", s)
		}
	}
	if !strings.Contains(yb, "B: "+ValueChanged) || !strings.Contains(yb, "A: "+ValueNotKept) || !strings.Contains(yb, "D: "+ValueNotKept) {
		t.Errorf("to:\n%s", yb)
	}
	if from["data"].(map[string]any)["A"] != "h1" {
		t.Error("the versions themselves are left as they were")
	}
	if a, _ := Masked("deployments", from, to); a["data"].(map[string]any)["A"] != "h1" {
		t.Error("other kinds aren't masked")
	}
}
