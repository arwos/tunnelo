package util

import (
	"strings"
	"testing"
)

func TestGenerateID(t *testing.T) {
	t.Parallel()

	first, err := GenerateID()
	if err != nil {
		t.Fatal(err)
	}
	second, err := GenerateID()
	if err != nil {
		t.Fatal(err)
	}
	if first == second || len(first) == 0 {
		t.Fatalf("generated IDs are not distinct: %q and %q", first, second)
	}
}

func TestGenerateSubdomain(t *testing.T) {
	t.Parallel()

	label, err := GenerateSubdomainWithLength(63)
	if err != nil {
		t.Fatal(err)
	}
	if len(label) != 63 || strings.Trim(label, subdomainAlphabet) != "" {
		t.Fatalf("invalid generated label %q", label)
	}
	if _, err := GenerateSubdomainWithLength(64); err == nil {
		t.Fatal("GenerateSubdomainWithLength(64) error = nil")
	}
}

func TestClientConfigValidate(t *testing.T) {
	t.Parallel()

	config := ClientConfig{
		ServerURL: "wss://tunnel.example.com/tunnel",
		Token:     "token",
		Mode:      PublishPort,
		LocalPort: 3000,
		Timeouts:  DefaultTimeouts(),
	}
	if err := config.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	config.FilesDir = "/tmp/public"
	if err := config.Validate(); err == nil {
		t.Fatal("Validate() error = nil for incompatible port configuration")
	}
}

func TestServerConfigValidate(t *testing.T) {
	t.Parallel()

	config := ServerConfig{
		ListenAddr: ":443", BaseDomain: "example.com", TunnelPath: "/tunnel", Timeouts: DefaultTimeouts(),
	}
	if err := config.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	config.TunnelPath = "tunnel"
	if err := config.Validate(); err == nil {
		t.Fatal("Validate() error = nil for invalid tunnel path")
	}
}
