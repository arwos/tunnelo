package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/arwos/tunnelo/internal/util"
)

func TestParsePortConfig(t *testing.T) {
	config, source, publicURL, err := parseConfig([]string{
		"--server", "wss://tunnel.example.com/tunnel", "--token", "token", "--subdomain", "demo", "port", "3000",
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if config.Mode != util.PublishPort || config.LocalPort != 3000 {
		t.Fatalf("unexpected config: %#v", config)
	}
	if source == "" || publicURL != "https://demo.tunnel.example.com" {
		t.Fatalf("unexpected output values: %q, %q", source, publicURL)
	}
}

func TestParseFilesConfig(t *testing.T) {
	directory := t.TempDir()
	config, _, _, err := parseConfig([]string{
		"--server", "ws://127.0.0.1:8080/tunnel", "--token", "token", "--subdomain", "docs", "files", directory,
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if config.Mode != util.PublishFiles || config.FilesDir != directory {
		t.Fatalf("unexpected config: %#v", config)
	}
}

func TestParseFilesRejectsFile(t *testing.T) {
	directory := t.TempDir()
	file := filepath.Join(directory, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, _, err := parseConfig([]string{
		"--server", "wss://tunnel.example.com/tunnel", "--token", "token", "--subdomain", "docs", "files", file,
	}, io.Discard)
	if err == nil {
		t.Fatal("parseConfig() error = nil for a regular file")
	}
}
