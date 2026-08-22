/*
 *  Copyright (c) 2026 Mikhail Knyazhev <markus621@yandex.com>. All rights reserved.
 *  Use of this source code is governed by a MIT license that can be found in the LICENSE file.
 */

package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/arwos/tunnelo/internal/auth"
	"github.com/arwos/tunnelo/internal/protocol"
	"github.com/arwos/tunnelo/internal/util"
)

const (
	defaultMaxConcurrentRequests = 100
	defaultPublicRequestsPerMin  = 600
)

var ErrTunnelExists = errors.New("server: tunnel already exists")

// Config configures an HTTP entrypoint and its client tunnel endpoint.
type Config struct {
	Server                     util.ServerConfig
	Registry                   *auth.Registry
	MaxConcurrentRequests      int
	TunnelConnectionsPerMinute int
	PublicRequestsPerMinute    int
}

// TunnelManager keeps the active tunnel for each reserved subdomain.
type TunnelManager struct {
	mu      sync.RWMutex
	tunnels map[string]*TunnelConn
}

// NewTunnelManager returns an empty active-tunnel registry.
func NewTunnelManager() *TunnelManager {
	return &TunnelManager{tunnels: make(map[string]*TunnelConn)}
}

// Register associates subdomain with tunnel. A second active connection for
// the same name is rejected to prevent accidentally taking over a publication.
func (m *TunnelManager) Register(subdomain string, tunnel *TunnelConn) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.tunnels[subdomain]; exists {
		return ErrTunnelExists
	}
	m.tunnels[subdomain] = tunnel
	return nil
}

// Get returns the currently active tunnel for subdomain.
func (m *TunnelManager) Get(subdomain string) (*TunnelConn, bool) {
	m.mu.RLock()
	tunnel, ok := m.tunnels[subdomain]
	m.mu.RUnlock()
	return tunnel, ok
}

// Unregister removes subdomain only if tunnel is still its active connection.
func (m *TunnelManager) Unregister(subdomain string, tunnel *TunnelConn) {
	m.mu.Lock()
	if m.tunnels[subdomain] == tunnel {
		delete(m.tunnels, subdomain)
	}
	m.mu.Unlock()
}

// Server accepts client tunnels and forwards public HTTP requests to them.
type Server struct {
	config        Config
	manager       *TunnelManager
	tunnelLimiter *connectionLimiter
	publicLimiter *connectionLimiter
	requests      chan struct{}
	logger        *log.Logger
}

// New validates config and constructs a server. The caller passes Handler() to
// an http.Server in the CLI layer.
func New(config Config, logger *log.Logger) (*Server, error) {
	if err := config.Server.Validate(); err != nil {
		return nil, fmt.Errorf("server configuration: %w", err)
	}
	if config.Registry == nil {
		return nil, errors.New("server configuration: token registry is required")
	}
	if config.MaxConcurrentRequests <= 0 {
		config.MaxConcurrentRequests = defaultMaxConcurrentRequests
	}
	if config.TunnelConnectionsPerMinute <= 0 {
		config.TunnelConnectionsPerMinute = 60
	}
	if config.PublicRequestsPerMinute <= 0 {
		config.PublicRequestsPerMinute = defaultPublicRequestsPerMin
	}
	return &Server{
		config: config, manager: NewTunnelManager(), logger: logger,
		tunnelLimiter: newConnectionLimiter(config.TunnelConnectionsPerMinute, time.Minute),
		publicLimiter: newConnectionLimiter(config.PublicRequestsPerMinute, time.Minute),
		requests:      make(chan struct{}, config.MaxConcurrentRequests),
	}, nil
}

// Handler returns the HTTP handler for both public requests and the tunnel
// WebSocket endpoint.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == s.config.Server.TunnelPath {
			s.handleTunnel(w, r)
			return
		}
		s.handlePublic(w, r)
	})
}

// Manager exposes active-tunnel state for server wiring and tests.
func (s *Server) Manager() *TunnelManager { return s.manager }

func (s *Server) handleTunnel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "websocket endpoint requires GET", http.StatusMethodNotAllowed)
		return
	}
	if !s.tunnelLimiter.Allow(clientIP(r.RemoteAddr), time.Now()) {
		http.Error(w, "too many tunnel connection attempts", http.StatusTooManyRequests)
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		http.Error(w, "missing bearer token", http.StatusUnauthorized)
		return
	}
	subdomain := strings.ToLower(r.URL.Query().Get("subdomain"))
	if err := s.config.Registry.Authenticate(token, subdomain); err != nil {
		http.Error(w, "tunnel is not authorized", http.StatusUnauthorized)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{"*"}})
	if err != nil {
		s.logf("accept tunnel %s: %v", subdomain, err)
		return
	}
	tunnel := newTunnelConn(conn)
	if err := s.manager.Register(subdomain, tunnel); err != nil {
		conn.Close(websocket.StatusPolicyViolation, "subdomain is already connected")
		return
	}
	defer s.manager.Unregister(subdomain, tunnel)
	defer conn.Close(websocket.StatusNormalClosure, "tunnel closed")
	conn.SetReadLimit(protocol.MaxBodyBytes + protocol.MaxEventPayload + 64<<10)
	s.logf("tunnel connected: %s", subdomain)
	connectionCtx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go tunnel.Heartbeat(connectionCtx, s.config.Server.Timeouts.Heartbeat, s.config.Server.Timeouts.Connect)
	if err := tunnel.ReadLoop(connectionCtx); err != nil {
		status := websocket.CloseStatus(err)
		if status != websocket.StatusNormalClosure && status != websocket.StatusGoingAway {
			s.logf("tunnel %s closed: %v", subdomain, err)
		}
	}
}

func (s *Server) handlePublic(w http.ResponseWriter, r *http.Request) {
	if !s.publicLimiter.Allow(clientIP(r.RemoteAddr), time.Now()) {
		http.Error(w, "too many public requests", http.StatusTooManyRequests)
		return
	}
	subdomain, ok := subdomainForHost(r.Host, s.config.Server.BaseDomain)
	if !ok {
		http.NotFound(w, r)
		return
	}
	tunnel, ok := s.manager.Get(subdomain)
	if !ok {
		http.Error(w, "tunnel is offline", http.StatusBadGateway)
		return
	}

	select {
	case s.requests <- struct{}{}:
		defer func() { <-s.requests }()
	default:
		http.Error(w, "too many concurrent requests", http.StatusServiceUnavailable)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, protocol.MaxBodyBytes+1))
	if err != nil {
		http.Error(w, "request body is too large", http.StatusRequestEntityTooLarge)
		return
	}
	if len(body) > protocol.MaxBodyBytes {
		http.Error(w, "request body is too large", http.StatusRequestEntityTooLarge)
		return
	}
	id, err := util.GenerateID()
	if err != nil {
		http.Error(w, "could not create request ID", http.StatusInternalServerError)
		return
	}
	request := &protocol.TunnelRequest{
		Type: protocol.TypeRequest, ID: id, Method: r.Method, Path: r.URL.RequestURI(),
		Headers: forwardedHeaders(r), Body: body,
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.config.Server.Timeouts.Request)
	defer cancel()
	response, err := tunnel.RoundTrip(ctx, request)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			http.Error(w, "tunnel request timed out", http.StatusGatewayTimeout)
			return
		}
		http.Error(w, "tunnel request failed", http.StatusBadGateway)
		return
	}
	for name, values := range filterHopHeaders(response.Headers) {
		for _, value := range values {
			w.Header().Add(name, value)
		}
	}
	w.WriteHeader(response.Status)
	_, _ = w.Write(response.Body)
}

func forwardedHeaders(r *http.Request) http.Header {
	headers := filterHopHeaders(r.Header)
	headers.Del("X-Forwarded-For")
	headers.Del("X-Forwarded-Host")
	headers.Del("X-Forwarded-Proto")
	headers.Del("Forwarded")
	remote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		remote = r.RemoteAddr
	}
	proto := "http"
	if r.TLS != nil {
		proto = "https"
	}
	headers.Set("X-Forwarded-For", remote)
	headers.Set("X-Forwarded-Host", r.Host)
	headers.Set("X-Forwarded-Proto", proto)
	return headers
}

func subdomainForHost(host, baseDomain string) (string, bool) {
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	}
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	baseDomain = strings.TrimSuffix(strings.ToLower(baseDomain), ".")
	prefix := "." + baseDomain
	if !strings.HasSuffix(host, prefix) {
		return "", false
	}
	subdomain := strings.TrimSuffix(host, prefix)
	if subdomain == "" || strings.Contains(subdomain, ".") {
		return "", false
	}
	return subdomain, true
}

func filterHopHeaders(headers http.Header) http.Header {
	result := headers.Clone()
	for _, value := range result.Values("Connection") {
		for _, name := range strings.Split(value, ",") {
			result.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range []string{"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Te", "Trailer", "Transfer-Encoding", "Upgrade"} {
		result.Del(name)
	}
	return result
}

func clientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err == nil {
		return host
	}
	return remoteAddr
}

func (s *Server) logf(format string, args ...any) {
	if s.logger != nil {
		s.logger.Printf(format, args...)
	}
}
