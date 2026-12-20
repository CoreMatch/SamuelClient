package rw

import "testing"

func TestProfileNameRules(t *testing.T) {
	valid := []string{"玩家", "A-B", "A.B", "星🐬", "🐬", "A_1"}
	for _, name := range valid {
		if issue := nameIssue(name); issue != "" {
			t.Errorf("nameIssue(%q) = %q, want eligible", name, issue)
		}
	}
	invalid := map[string]string{
		"A":                     "too_short",
		"":                      "too_short",
		"123456789012345678901": "too_long",
		"A B":                   "space",
		".Pilot":                "leading_punctuation",
		"-Pilot":                "leading_punctuation",
		"_Pilot":                "leading_punctuation",
		" Pilot":                "edge_whitespace",
		"Pilot ":                "edge_whitespace",
		"Pi\tlot":               "control_character",
		"Pi\nlot":               "control_character",
	}
	for name, want := range invalid {
		if got := nameIssue(name); got != want {
			t.Errorf("nameIssue(%q) = %q, want %q", name, got, want)
		}
	}
	if !eligible("12345678901234567890") || eligible("123456789012345678901") {
		t.Fatal("ASCII 20/21 boundary")
	}
	if got := nameIssue("1234567890123456789😀"); got != "too_long" {
		t.Fatalf("supplementary UTF-16 unit count = %q", got)
	}
	if got := nameIssue("A😀"); got != "" {
		t.Fatalf("valid supplementary name = %q", got)
	}
}

func TestFailureFromBody(t *testing.T) {
	if err := failureFromBody(409, []byte(`{"success":false,"code":"rw_profile_rename_required"}`)); err == nil ||
		err.Error() != "该角色名不兼容铁锈战争 build 176，请先重命名后再启动。" {
		t.Fatalf("rename error = %v", err)
	}
	if err := failureFromBody(503, []byte(`not-json`)); err == nil || err.Error() != "Gyllir request failed (HTTP 503)" {
		t.Fatalf("generic error = %v", err)
	}
}
