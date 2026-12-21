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

func TestMergeCustomIndicatorsAndLuaMetaFallback(t *testing.T) {
	dir := t.TempDir()
	// indicator.luau WITHOUT indicator_manifest.json -> code/scale/output_type parsed from M.meta!
	srcPath := filepath.Join(dir, "indicator.luau")
	luaSrc := "local M = {}\nM.meta = { code = 'krechetov_waves', name = 'Волны', scale = 'price', output_type = 'segments', min_bars = 65 }\nfunction M.update(s,b) return {} end\nreturn M\n"
	if err := os.WriteFile(srcPath, []byte(luaSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	fromFile, ok := loadCustomIndicatorFile(srcPath, filepath.Join(dir, "missing.json"))
	if !ok {
		t.Fatal("expected indicator.luau parsed via M.meta")
	}
	// Manifest had metadata without source; file has source -> merge produces one complete entry.
	fromManifest := []any{map[string]any{"code": "krechetov_waves", "name": "Волны Кречетова"}}
	merged := mergeCustomIndicators(fromManifest, []any{fromFile})
	if len(merged) != 1 {
		t.Fatalf("expected 1 merged indicator, got %d: %+v", len(merged), merged)
	}
	entry := merged[0].(map[string]any)
	if entry["code"] != "krechetov_waves" || entry["output_type"] != "segments" || !contains(entry["source"].(string), "M.update") {
		t.Fatalf("unexpected merged entry: %+v", entry)
	}
}

func TestExtractEmbeddedIndicatorFallback(t *testing.T) {
	src := "-- Кастомный индикатор: M.indicator (krechetov_waves)\nlocal M = {}\nM.meta = { name = \"Стратегия (M1)\" }\nM.indicator = {}\nM.indicator.meta = {\n\tcode = \"krechetov_waves\",\n\tname = \"Волны\",\n\tscale = \"price\",\n\toutput_type = \"composite\",\n\tmin_bars = 500,\n\toutputs = {\n\t\t{ key = \"wave\", name = \"Линия входа\" },\n\t\t{ key = \"neck\", name = \"Линия шеи\" },\n\t},\n}\nfunction M.indicator.update(s, b) return {} end\nreturn M\n"
	emb, ok := extractEmbeddedIndicator(src)
	if !ok {
		t.Fatal("expected embedded M.indicator extracted")
	}
	if emb["code"] != "krechetov_waves" || emb["name"] != "Волны" || emb["scale"] != "price" || !contains(emb["source"].(string), "return _bt_parent.indicator") {
		t.Fatalf("unexpected embedded indicator: %+v", emb)
	}
	outs, _ := emb["outputs"].([]any)
	if len(outs) != 2 {
		t.Fatalf("expected 2 outputs extracted, got %+v", emb["outputs"])
	}
}

func TestExtractDraftPrefersFinalFencedBlock(t *testing.T) {
	report := "Сначала конфиг:\n```json\n{\"foo\":\"bar\"}\n```\nИтог:\n```json\n{\"name\":\"Final\",\"source\":\"local M={}\\nreturn M\\n\",\"custom_indicators\":[{\"code\":\"kw\",\"source\":\"local M={} return M\"}]}\n```"
	raw, err := extractDraft(report)
	if err != nil {
		t.Fatalf("extractDraft: %v", err)
	}
	if !contains(string(raw), "\"name\":\"Final\"") || !contains(string(raw), "\"code\":\"kw\"") {
		t.Fatalf("unexpected draft: %s", raw)
	}
}

func TestLoadGeneratedDraftFindsRepoRootIndicator(t *testing.T) {
	reposDir := t.TempDir()
	repo := "backtestthis"
	taskID := uuid.New()
	stratDir := filepath.Join(reposDir, repo, "strategies", taskID.String())
	indDir := filepath.Join(reposDir, repo, "indicators")
	if err := os.MkdirAll(stratDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(indDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stratSrc := "local M = {}\nfunction M.init(ctx) return { kw = ctx.indicator(\"krechetov_waves\", {}) } end\nfunction M.on_bar() end\nreturn M\n"
	if err := os.WriteFile(filepath.Join(stratDir, "strategy.luau"), []byte(stratSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stratDir, "manifest.json"), []byte(`{"name":"KW","indicators":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	indSrc := "local M = {}\nM.meta = { code = \"krechetov_waves\", name = \"Волны Кречетова\", scale = \"price\", output_type = \"segments\" }\nfunction M.update(s, b) return { segments = {} } end\nreturn M\n"
	if err := os.WriteFile(filepath.Join(indDir, "krechetov_waves.luau"), []byte(indSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	svc := NewService(nil, Code418Config{Repo: repo, ReposDir: reposDir})
	raw, err := svc.loadGeneratedDraft(taskID, "")
	if err != nil {
		t.Fatalf("loadGeneratedDraft: %v", err)
	}
	var doc draftDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal draft: %v", err)
	}
	if len(doc.CustomIndicators) != 1 || doc.CustomIndicators[0]["code"] != "krechetov_waves" {
		t.Fatalf("expected repo-root indicator discovered, got %+v", doc.CustomIndicators)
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
