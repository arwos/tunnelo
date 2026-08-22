package auth

import (
	"errors"
	"testing"
)

func TestGenerateToken(t *testing.T) {
	t.Parallel()

	first, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken() error = %v", err)
	}
	second, err := GenerateToken()
	if err != nil {
		t.Fatalf("GenerateToken() error = %v", err)
	}
	if first == second {
		t.Fatal("GenerateToken() returned duplicate tokens")
	}
	if err := ValidateToken(first); err != nil {
		t.Fatalf("ValidateToken() error = %v", err)
	}
}

func TestValidateTokenRejectsInvalidValues(t *testing.T) {
	t.Parallel()

	for _, token := range []string{"", "not-base64", "dG9vLXNob3J0"} {
		if err := ValidateToken(token); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("ValidateToken(%q) error = %v, want ErrInvalidToken", token, err)
		}
	}
}

func TestRegistryAuthenticate(t *testing.T) {
	t.Parallel()

	token, err := GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry()
	if err := registry.Register(token, "Pink-Tree", "docs"); err != nil {
		t.Fatalf("Register() error = %v", err)
	}

	for _, subdomain := range []string{"pink-tree", "PINK-TREE", "docs"} {
		if err := registry.Authenticate(token, subdomain); err != nil {
			t.Fatalf("Authenticate(%q) error = %v", subdomain, err)
		}
	}
	if err := registry.Authenticate(token, "admin"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Authenticate() error = %v, want ErrUnauthorized", err)
	}
	if err := registry.Authenticate("invalid", "pink-tree"); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Authenticate() error = %v, want ErrUnauthorized", err)
	}
}

func TestRegistryRegisterRejectsInvalidSubdomain(t *testing.T) {
	t.Parallel()

	token, err := GenerateToken()
	if err != nil {
		t.Fatal(err)
	}
	registry := NewRegistry()
	for _, subdomain := range []string{"", "two.labels", "-leading", "trailing-"} {
		if err := registry.Register(token, subdomain); !errors.Is(err, ErrInvalidSubdomain) {
			t.Fatalf("Register(%q) error = %v, want ErrInvalidSubdomain", subdomain, err)
		}
	}
}
