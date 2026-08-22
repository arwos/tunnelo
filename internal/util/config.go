/*
 *  Copyright (c) 2026 Mikhail Knyazhev <markus621@yandex.com>. All rights reserved.
 *  Use of this source code is governed by a MIT license that can be found in the LICENSE file.
 */

package util

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

// PublishMode selects the source that a local client exposes.
type PublishMode string

const (
	PublishPort  PublishMode = "port"
	PublishFiles PublishMode = "files"
)

// Timeouts applies shared connection and request limits.
type Timeouts struct {
	Connect   time.Duration
	Request   time.Duration
	Heartbeat time.Duration
}

// DefaultTimeouts returns conservative defaults for client-server traffic.
func DefaultTimeouts() Timeouts {
	return Timeouts{
		Connect:   10 * time.Second,
		Request:   30 * time.Second,
		Heartbeat: 20 * time.Second,
	}
}

// Validate checks that no timeout can disable its associated safety limit.
func (t Timeouts) Validate() error {
	if t.Connect <= 0 || t.Request <= 0 || t.Heartbeat <= 0 {
		return fmt.Errorf("connect, request, and heartbeat timeouts must be positive")
	}
	return nil
}

// ClientConfig is the future publish CLI's parsed configuration.
type ClientConfig struct {
	ServerURL string
	Token     string
	Subdomain string
	Mode      PublishMode
	LocalPort int
	FilesDir  string
	Timeouts  Timeouts
}

// Validate checks fields that can be verified before a tunnel is opened.
func (c ClientConfig) Validate() error {
	endpoint, err := url.ParseRequestURI(c.ServerURL)
	if err != nil || (endpoint.Scheme != "ws" && endpoint.Scheme != "wss") || endpoint.Host == "" {
		return fmt.Errorf("server URL must be an absolute ws:// or wss:// URL")
	}
	if strings.TrimSpace(c.Token) == "" {
		return fmt.Errorf("token is required")
	}
	if err := c.Timeouts.Validate(); err != nil {
		return err
	}

	switch c.Mode {
	case PublishPort:
		if c.LocalPort < 1 || c.LocalPort > 65535 || c.FilesDir != "" {
			return fmt.Errorf("port mode requires a port from 1 to 65535 and no files directory")
		}
	case PublishFiles:
		if strings.TrimSpace(c.FilesDir) == "" || c.LocalPort != 0 {
			return fmt.Errorf("files mode requires a files directory and no local port")
		}
	default:
		return fmt.Errorf("unsupported publish mode %q", c.Mode)
	}
	return nil
}

// ServerConfig is the future publish-server CLI's parsed configuration.
type ServerConfig struct {
	ListenAddr string
	BaseDomain string
	TunnelPath string
	Timeouts   Timeouts
}

// Validate checks basic server configuration before listening for traffic.
func (c ServerConfig) Validate() error {
	if strings.TrimSpace(c.ListenAddr) == "" {
		return fmt.Errorf("listen address is required")
	}
	if strings.TrimSpace(c.BaseDomain) == "" || strings.Contains(c.BaseDomain, "://") {
		return fmt.Errorf("base domain is invalid")
	}
	if !strings.HasPrefix(c.TunnelPath, "/") {
		return fmt.Errorf("tunnel path must start with a slash")
	}
	return c.Timeouts.Validate()
}
