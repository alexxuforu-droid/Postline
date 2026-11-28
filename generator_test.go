package main

import (
	"context"
	"strconv"
	"strings"
	"testing"
)

func TestOpenCodeGeneratorParsesDraftEvents(t *testing.T) {
	generator := &OpenCodeGenerator{}
	generator.run = func(_ context.Context, prompt string) ([]byte, error) {
		if !strings.Contains(prompt, "Subreddit: golang") || !strings.Contains(prompt, "Be constructive") || !strings.Contains(prompt, "Write 2 unique") {
			t.Fatalf("generation prompt is missing campaign context: %s", prompt)
		}
		return []byte("{\"type\":\"step_start\",\"part\":{\"id\":\"step_1\"}}\n" +
			"{\"type\":\"text\",\"part\":{\"text\":\"{\\\"posts\\\":[{\\\"title\\\":\\\"First useful post\\\",\\\"text\\\":\\\"First body\\\"},\"}}\n" +
			"{\"type\":\"text\",\"part\":{\"text\":\"{\\\"title\\\":\\\"Second useful post\\\",\\\"text\\\":\\\"Second body\\\"}]}\"}}\n" +
			"{\"type\":\"step_finish\",\"part\":{\"reason\":\"stop\"}}\n"), nil
	}

	drafts, err := generator.Generate(context.Background(), GenerateRequest{
		Subreddit: "golang",
		Brief:     "Write practical questions for Go developers",
		Count:     2,
		Rules:     []CommunityRule{{Name: "Be constructive", Description: "Keep posts useful"}},
	})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if len(drafts) != 2 || drafts[0].Title != "First useful post" || drafts[1].Text != "Second body" {
		t.Fatalf("drafts = %#v", drafts)
	}
}

func TestOpenCodeGeneratorRejectsWrongCountDuplicatesAndLinks(t *testing.T) {
	tests := []struct {
		name string
		body string
		want string
	}{
		{"wrong count", `{"posts":[{"title":"Only one","text":"Body"}]}`, "2 drafts"},
		{"duplicate", `{"posts":[{"title":"Same","text":"Body"},{"title":"same","text":"body"}]}`, "unique"},
		{"fabricated link", `{"posts":[{"title":"One","url":"https://example.com"},{"title":"Two","text":"Body"}]}`, "text posts"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			generator := &OpenCodeGenerator{}
			generator.run = func(context.Context, string) ([]byte, error) {
				return []byte(`{"type":"text","part":{"text":` + strconv.Quote(tt.body) + `}}`), nil
			}
			_, err := generator.Generate(context.Background(), GenerateRequest{Subreddit: "golang", Brief: "Useful discussion", Count: 2})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want error containing %q", err, tt.want)
			}
		})
	}
}

func TestParseOpenCodeTextRejectsInvalidJSON(t *testing.T) {
	_, err := parseOpenCodeText([]byte(`not json`))
	if err == nil {
		t.Fatal("invalid OpenCode output was accepted")
	}
}
