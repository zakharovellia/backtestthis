package strategies

import (
	"testing"

	"github.com/google/uuid"
)

func TestExtractDraftFromReport(t *testing.T) {
	report := "Готово.\n```json\n{\"name\":\"Breakout\",\"source\":\"local M={}\\nreturn M\\n\"}\n```"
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

func TestRevisionPromptIncludesExistingSource(t *testing.T) {
	taskID := uuid.New()
	got := revisionPrompt(
		"Krechetov Waves",
		"Wave breakout",
		"abc123",
		"local M = {}\nfunction M.on_bar() end\nreturn M",
		"Переведи на M1 и добавь трейлинг стоп",
		taskID,
	)
	for _, want := range []string{
		"Krechetov Waves",
		"abc123",
		"Wave breakout",
		"function M.on_bar() end",
		"Переведи на M1 и добавь трейлинг стоп",
		"strategies/" + taskID.String() + "/strategy.luau",
	} {
		if !contains(got, want) {
			t.Errorf("revisionPrompt missing %q", want)
		}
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
