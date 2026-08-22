/*
 *  Copyright (c) 2026 Mikhail Knyazhev <markus621@yandex.com>. All rights reserved.
 *  Use of this source code is governed by a MIT license that can be found in the LICENSE file.
 */

package util

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"math/big"
)

const (
	requestIDBytes      = 16
	defaultSubdomainLen = 12
	maxSubdomainLen     = 63 // A single DNS label cannot exceed 63 octets.
)

// The alphabet is sorted to make generated labels predictable in format while
// selection remains cryptographically random.
const subdomainAlphabet = "0123456789abcdefghijklmnopqrstuvwxyz"

// GenerateID returns a URL-safe, 128-bit random identifier suitable for
// request and correlation IDs.
func GenerateID() (string, error) {
	bytes := make([]byte, requestIDBytes)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("generate ID: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(bytes), nil
}

// GenerateSubdomain returns a random DNS-label-safe subdomain.
func GenerateSubdomain() (string, error) {
	return GenerateSubdomainWithLength(defaultSubdomainLen)
}

// GenerateSubdomainWithLength returns a random DNS-label-safe subdomain of
// length characters. The caller must still ensure that the resulting complete
// domain name is no longer than the DNS limit of 253 characters.
func GenerateSubdomainWithLength(length int) (string, error) {
	if length < 1 || length > maxSubdomainLen {
		return "", fmt.Errorf("subdomain length must be between 1 and %d", maxSubdomainLen)
	}

	result := make([]byte, length)
	for i := range result {
		index, err := rand.Int(rand.Reader, big.NewInt(int64(len(subdomainAlphabet))))
		if err != nil {
			return "", fmt.Errorf("generate subdomain: %w", err)
		}
		result[i] = subdomainAlphabet[index.Int64()]
	}
	return string(result), nil
}
