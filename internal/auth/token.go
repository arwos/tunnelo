/*
 *  Copyright (c) 2026 Mikhail Knyazhev <markus621@yandex.com>. All rights reserved.
 *  Use of this source code is governed by a MIT license that can be found in the LICENSE file.
 */

package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
)

const tokenBytes = 32

var (
	ErrInvalidToken     = errors.New("auth: invalid token")
	ErrUnauthorized     = errors.New("auth: unauthorized")
	ErrInvalidSubdomain = errors.New("auth: invalid subdomain")
)

// GenerateToken generates a 256-bit token suitable for authenticating a
// tunnelo client. The returned value is URL-safe base64 without padding.
func GenerateToken() (string, error) {
	bytes := make([]byte, tokenBytes)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("generate token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(bytes), nil
}

// ValidateToken verifies that token has the format emitted by GenerateToken.
func ValidateToken(token string) error {
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(decoded) != tokenBytes {
		return ErrInvalidToken
	}
	return nil
}

// Registry associates valid client tokens with allowed single-label
// subdomains. Tokens are stored as SHA-256 hashes, never in plaintext.
type Registry struct {
	mu      sync.RWMutex
	entries map[[sha256.Size]byte]map[string]struct{}
}

// NewRegistry returns an empty token registry.
func NewRegistry() *Registry {
	return &Registry{entries: make(map[[sha256.Size]byte]map[string]struct{})}
}

// Register adds token and replaces its allowed subdomain whitelist. At least
// one subdomain is required, so an accidentally registered token cannot
// publish every hostname.
func (r *Registry) Register(token string, subdomains ...string) error {
	if err := ValidateToken(token); err != nil {
		return err
	}
	if len(subdomains) == 0 {
		return fmt.Errorf("%w: whitelist is empty", ErrInvalidSubdomain)
	}

	allowed := make(map[string]struct{}, len(subdomains))
	for _, subdomain := range subdomains {
		normalized, err := normalizeSubdomain(subdomain)
		if err != nil {
			return err
		}
		allowed[normalized] = struct{}{}
	}

	hash := tokenHash(token)
	r.mu.Lock()
	r.entries[hash] = allowed
	r.mu.Unlock()
	return nil
}

// Authenticate checks that token is registered and may publish subdomain.
func (r *Registry) Authenticate(token, subdomain string) error {
	if err := ValidateToken(token); err != nil {
		return ErrUnauthorized
	}
	normalized, err := normalizeSubdomain(subdomain)
	if err != nil {
		return ErrUnauthorized
	}

	r.mu.RLock()
	allowed, ok := r.entries[tokenHash(token)]
	if ok {
		_, ok = allowed[normalized]
	}
	r.mu.RUnlock()
	if !ok {
		return ErrUnauthorized
	}
	return nil
}

func tokenHash(token string) [sha256.Size]byte {
	return sha256.Sum256([]byte(token))
}

func normalizeSubdomain(subdomain string) (string, error) {
	subdomain = strings.ToLower(subdomain)
	if len(subdomain) == 0 || len(subdomain) > 63 || subdomain[0] == '-' || subdomain[len(subdomain)-1] == '-' {
		return "", ErrInvalidSubdomain
	}
	for _, char := range subdomain {
		if (char < 'a' || char > 'z') && (char < '0' || char > '9') && char != '-' {
			return "", ErrInvalidSubdomain
		}
	}
	return subdomain, nil
}
