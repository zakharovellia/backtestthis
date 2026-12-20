package strategies

import "testing"

func TestExtractDraftFromReport(t *testing.T) {
	report := "Готово.\n```json\n{\"name\":\"Breakout\",\"source\":\"local M={}\\nreturn M\\n\",\"timeframes\":[\"H1\"]}\n```"
	raw, err := extractDraft(report)
	if err != nil {
		t.Fatalf("extractDraft: %v", err)
	}
	if len(raw) == 0 || !contains(string(raw), "local M={}") {
		t.Fatalf("unexpected draft %s", raw)
	}
	if _, err := extractDraft("no json here"); err == nil {
		t.Fatal("expected error for report without draft")
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
