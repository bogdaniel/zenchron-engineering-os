package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestLoadWorkerConfigRequiresSingleJSONObject(t *testing.T) {
	write := func(content string) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "worker.json")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("ZENCHRON_WORKER_CONFIG", path)
	}

	validCases := []struct {
		name    string
		content string
		want    [][]string
	}{
		{
			name:    "valid final newline",
			content: "{\"repositories\":{\"github.com/acme/shop\":{\"verify\":[[\"go\",\"test\",\"./...\"]]}}}\n",
			want:    [][]string{{"go", "test", "./..."}},
		},
		{
			name:    "surrounding whitespace and CRLF",
			content: " \t\n{\"repositories\":{\"github.com/acme/shop\":{\"verify\":[[\"go\",\"test\",\"./...\"]]}}}\r\n  \t ",
			want:    [][]string{{"go", "test", "./..."}},
		},
	}
	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			write(tc.content)
			config, err := loadWorkerConfig()
			if err != nil {
				t.Fatalf("loadWorkerConfig() error = %v", err)
			}
			got := config.verificationCommands("github.com/acme/shop")
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("verificationCommands() = %#v, want %#v", got, tc.want)
			}
		})
	}

	invalidCases := []struct {
		name    string
		content string
	}{
		{
			name: "two consecutive JSON objects",
			content: "{\"repositories\":{\"github.com/acme/shop\":{\"verify\":[[\"go\",\"test\"]]}}}\n" +
				"{\"repositories\":{\"github.com/acme/shop\":{\"verify\":[[\"go\",\"test\",\"./...\"]]}}}\n",
		},
		{
			name:    "truncated suffix",
			content: "{\"repositories\":{\"github.com/acme/shop\":{\"verify\":[[\"go\",\"test\"]]}}}{\"repositories\":",
		},
		{
			name:    "arbitrary trailing text",
			content: "{\"repositories\":{\"github.com/acme/shop\":{\"verify\":[[\"go\",\"test\"]]}}} broken",
		},
		{
			name:    "trailing null document",
			content: "{\"repositories\":{\"github.com/acme/shop\":{\"verify\":[[\"go\",\"test\"]]}}}\nnull\n",
		},
		{
			name:    "null document instead of object",
			content: "null\n",
		},
		{
			name:    "empty file",
			content: "  \n",
		},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			write(tc.content)
			config, err := loadWorkerConfig()
			if err == nil {
				t.Fatalf("loadWorkerConfig() accepted malformed config %q -> %#v", tc.content, config)
			}
		})
	}
}
