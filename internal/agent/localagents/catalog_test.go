package localagents

import "testing"

func TestCatalogIsolation(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range Catalog() {
		v, err := Lookup(d.ID)
		if err != nil || v != d || seen[d.History] || d.History == "" {
			t.Fatal(d)
		}
		seen[d.History] = true
	}
	if len(seen) != 6 {
		t.Fatal(seen)
	}
	if _, err := Lookup("../../bin"); err == nil {
		t.Fatal("untrusted provider")
	}
	for _, s := range []string{"", "--help", "../../x", "a/b", `a\b`, "a;exit", "a\n", "$(x)"} {
		if ValidSessionID(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"ses_123abc", "abc-123"} {
		if !ValidSessionID(s) {
			t.Fatal(s)
		}
	}
	for _, r := range []string{"system", "developer", "tool", "reasoning"} {
		if VisibleText(r, "text") {
			t.Fatal(r)
		}
	}
	if VisibleText("assistant", "reasoning") || VisibleText("user", "tool_result") || !VisibleText("assistant", "output_text") {
		t.Fatal("role filter")
	}
}
