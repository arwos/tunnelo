package main

import (
	"encoding/base64"
	"errors"
	"io"
	"testing"

	"github.com/arwos/tunnelo/internal/auth"
)

func TestParseConfig(t *testing.T) {
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	config, tlsConfig, certFile, keyFile, err := parseConfig([]string{
		"--listen", "127.0.0.1:8443", "--domain", "example.com", "--credential", token + ":demo,docs",
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if config.Server.ListenAddr != "127.0.0.1:8443" || tlsConfig != nil || certFile != "" || keyFile != "" {
		t.Fatalf("unexpected parsed configuration: %#v", config)
	}
	if err := config.Registry.Authenticate(token, "docs"); err != nil {
		t.Fatalf("credential did not authorize subdomain: %v", err)
	}
}

func TestCredentialRegistryRejectsInvalidToken(t *testing.T) {
	_, err := credentialRegistry([]string{"not-a-token:demo"})
	if !errors.Is(err, auth.ErrInvalidToken) {
		t.Fatalf("credentialRegistry() error = %v, want ErrInvalidToken", err)
	}
}

func TestParseConfigRequiresTLSKeyPair(t *testing.T) {
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	_, _, _, _, err := parseConfig([]string{
		"--domain", "example.com", "--credential", token + ":demo", "--tls-cert", "cert.pem",
	}, io.Discard)
	if err == nil {
		t.Fatal("parseConfig() error = nil with missing TLS key")
	}
}
