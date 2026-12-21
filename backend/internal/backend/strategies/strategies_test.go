package strategies

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

func TestExtractDraftFromReport(t *testing.T) {
	report := "Готово.\n```json\n{\"name\":\"Breakout\",\"source\":\"local M={}\\nreturn M\\n\",\"custom_indicators\":[{\"code\":\"krechetov_waves\",\"source\":\"local M={} return M\"}]}\n```"
	raw, err := extractDraft(report)
	if err != nil {
		t.Fatalf("extractDraft: %v", err)
	}
	if len(raw) == 0 || !contains(string(raw), "local M={}") || !contains(string(raw), "krechetov_waves") {
		t.Fatalf("unexpected draft %s", raw)
	}
	if _, err := extractDraft("no json here"); err == nil {
		t.Fatal("expected error for report without draft")
	}
}

func TestLoadCustomIndicatorFile(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "indicator.luau")
	manPath := filepath.Join(dir, "indicator_manifest.json")
	if err := os.WriteFile(srcPath, []byte("local M={}\nreturn M\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	man, _ := json.Marshal(map[string]any{
		"code":        "krechetov_waves",
		"name":        "Волны Кречетова",
		"scale":       "price",
		"output_type": "segments",
		"min_bars":    60,
	})
	if err := os.WriteFile(manPath, man, 0o644); err != nil {
		t.Fatal(err)
	}
	item, ok := loadCustomIndicatorFile(srcPath, manPath)
	if !ok {
		t.Fatal("expected custom indicator loaded")
	}
	if item["code"] != "krechetov_waves" || item["output_type"] != "segments" || !contains(item["source"].(string), "return M") {
		t.Fatalf("unexpected custom indicator %+v", item)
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
