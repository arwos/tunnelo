/*
 *  Copyright (c) 2026 Mikhail Knyazhev <markus621@yandex.com>. All rights reserved.
 *  Use of this source code is governed by a MIT license that can be found in the LICENSE file.
 */

package client

import (
	"bytes"
	"context"
	cryptorand "crypto/rand"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/arwos/tunnelo/internal/protocol"
	"github.com/arwos/tunnelo/internal/util"
)

const (
	reconnectInitialDelay = time.Second
	reconnectMaxDelay     = 30 * time.Second
)

// Client maintains a tunnel to a tunnelo server and serves its requests from
// either a local HTTP port or a directory.
type Client struct {
	config     util.ClientConfig
	httpClient *http.Client
	logger     *log.Logger
}

// New validates config and constructs a Client.
func New(config util.ClientConfig, logger *log.Logger) (*Client, error) {
	if err := config.Validate(); err != nil {
		return nil, fmt.Errorf("client configuration: %w", err)
	}
	return &Client{
		config: config,
		httpClient: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		logger: logger,
	}, nil
}

// Run connects to the server and reconnects with exponential backoff until
// ctx is cancelled. Context cancellation is a clean shutdown, not an error.
func (c *Client) Run(ctx context.Context) error {
	for attempt := 0; ; attempt++ {
		err := c.runConnection(ctx)
		if ctx.Err() != nil {
			return nil
		}
		c.logf("Status: disconnected (%v); reconnecting", err)
		if err := wait(ctx, reconnectDelay(attempt)); err != nil {
			return nil
		}
	}
}

func (c *Client) runConnection(ctx context.Context) error {
	endpoint, err := c.tunnelURL()
	if err != nil {
		return err
	}
	dialCtx, cancelDial := context.WithTimeout(ctx, c.config.Timeouts.Connect)
	defer cancelDial()
	conn, resp, err := websocket.Dial(dialCtx, endpoint, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + c.config.Token}},
	})
	defer func() {
		if resp != nil {
			_ = resp.Body.Close()
		}
	}()
	if err != nil {
		return fmt.Errorf("dial tunnel: %w", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "client reconnecting")
	conn.SetReadLimit(protocol.MaxBodyBytes + protocol.MaxEventPayload + 64<<10)
	c.logf("Status: connected to %s", endpoint)

	connectionCtx, cancel := context.WithCancel(ctx)
	var writes sync.Mutex
	var requests sync.WaitGroup
	defer func() {
		cancel()
		conn.CloseNow()
		requests.Wait()
	}()

	go c.heartbeat(connectionCtx, conn, &writes)

	for {
		messageType, data, err := conn.Read(connectionCtx)
		if err != nil {
			return fmt.Errorf("read tunnel: %w", err)
		}
		if messageType != websocket.MessageText {
			return errors.New("received a non-text tunnel message")
		}
		message, err := protocol.Decode(data)
		if err != nil {
			return fmt.Errorf("decode tunnel message: %w", err)
		}

		switch message := message.(type) {
		case *protocol.TunnelRequest:
			requests.Add(1)
			go func(request *protocol.TunnelRequest) {
				defer requests.Done()
				response := c.handleRequest(connectionCtx, request)
				if err := writeMessage(connectionCtx, conn, &writes, response); err != nil && connectionCtx.Err() == nil {
					c.logf("send response %s: %v", request.ID, err)
				}
			}(message)
		case *protocol.TunnelEvent:
			if message.Type == protocol.TypePing {
				if err := writeMessage(connectionCtx, conn, &writes, &protocol.TunnelEvent{Type: protocol.TypePong}); err != nil {
					return fmt.Errorf("respond to tunnel ping: %w", err)
				}
			}
		default:
			return fmt.Errorf("unexpected tunnel message %T", message)
		}
	}
}

func (c *Client) heartbeat(ctx context.Context, conn *websocket.Conn, writes *sync.Mutex) {
	ticker := time.NewTicker(c.config.Timeouts.Heartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, c.config.Timeouts.Connect)
			err := writeMessage(pingCtx, conn, writes, &protocol.TunnelEvent{Type: protocol.TypePing})
			if err == nil {
				err = conn.Ping(pingCtx)
			}
			cancel()
			if err != nil {
				c.logf("tunnel heartbeat failed: %v", err)
				conn.CloseNow()
				return
			}
		}
	}
}

func (c *Client) handleRequest(parent context.Context, request *protocol.TunnelRequest) *protocol.TunnelResponse {
	ctx, cancel := context.WithTimeout(parent, c.config.Timeouts.Request)
	defer cancel()

	var response *http.Response
	var err error
	switch c.config.Mode {
	case util.PublishPort:
		response, err = c.proxyLocal(ctx, request)
	case util.PublishFiles:
		response = c.serveFiles(ctx, request)
	default:
		err = fmt.Errorf("unsupported publish mode %q", c.config.Mode)
	}
	if err != nil {
		return errorResponse(request.ID, err)
	}
	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, protocol.MaxBodyBytes+1))
	if err != nil {
		return errorResponse(request.ID, fmt.Errorf("read local response: %w", err))
	}
	if len(body) > protocol.MaxBodyBytes {
		return errorResponse(request.ID, fmt.Errorf("local response exceeds %d bytes", protocol.MaxBodyBytes))
	}
	return &protocol.TunnelResponse{
		Type: protocol.TypeResponse, ID: request.ID, Status: response.StatusCode,
		Headers: filterHopHeaders(response.Header), Body: body,
	}
}

func (c *Client) proxyLocal(ctx context.Context, request *protocol.TunnelRequest) (*http.Response, error) {
	target := fmt.Sprintf("http://127.0.0.1:%d%s", c.config.LocalPort, request.Path)
	localRequest, err := http.NewRequestWithContext(ctx, request.Method, target, bytes.NewReader(request.Body))
	if err != nil {
		return nil, fmt.Errorf("create local request: %w", err)
	}
	localRequest.Body = io.NopCloser(bytes.NewReader(request.Body))
	localRequest.Header = filterHopHeaders(request.Headers)
	return c.httpClient.Do(localRequest)
}

func (c *Client) serveFiles(ctx context.Context, request *protocol.TunnelRequest) *http.Response {
	recorded := httptest.NewRecorder()
	recorded.Header().Set("Access-Control-Allow-Origin", "*")
	recorded.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
	if request.Method == http.MethodOptions {
		recorded.WriteHeader(http.StatusNoContent)
		return recorded.Result()
	}
	localRequest := httptest.NewRequest(request.Method, "http://files.local"+request.Path, bytes.NewReader(request.Body)).WithContext(ctx)
	localRequest.Header = filterHopHeaders(request.Headers)
	http.FileServer(http.Dir(c.config.FilesDir)).ServeHTTP(recorded, localRequest)
	return recorded.Result()
}

func (c *Client) tunnelURL() (string, error) {
	endpoint, err := url.Parse(c.config.ServerURL)
	if err != nil {
		return "", fmt.Errorf("parse tunnel URL: %w", err)
	}
	query := endpoint.Query()
	if c.config.Subdomain != "" {
		query.Set("subdomain", c.config.Subdomain)
	}
	endpoint.RawQuery = query.Encode()
	return endpoint.String(), nil
}

func (c *Client) logf(format string, args ...any) {
	if c.logger != nil {
		c.logger.Printf(format, args...)
	}
}

func writeMessage(ctx context.Context, conn *websocket.Conn, writes *sync.Mutex, message protocol.Message) error {
	data, err := protocol.Encode(message)
	if err != nil {
		return err
	}
	writes.Lock()
	defer writes.Unlock()
	return conn.Write(ctx, websocket.MessageText, data)
}

func reconnectDelay(attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	if attempt > 5 {
		attempt = 5
	}
	delay := reconnectInitialDelay << attempt
	if delay > reconnectMaxDelay {
		delay = reconnectMaxDelay
	}
	// Spread retries by ±25% so a group of disconnected clients does not
	// reconnect in lockstep after a server outage.
	spread := delay / 4
	if spread == 0 {
		return delay
	}
	jitter, err := cryptorand.Int(cryptorand.Reader, big.NewInt(int64(2*spread+1)))
	if err != nil {
		return delay
	}
	delay += time.Duration(jitter.Int64()) - spread
	if delay > reconnectMaxDelay {
		return reconnectMaxDelay
	}
	return delay
}

func wait(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func filterHopHeaders(headers http.Header) http.Header {
	result := headers.Clone()
	for _, name := range result.Values("Connection") {
		for _, token := range strings.Split(name, ",") {
			result.Del(strings.TrimSpace(token))
		}
	}
	for _, name := range []string{
		"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
		"Te", "Trailer", "Transfer-Encoding", "Upgrade",
	} {
		result.Del(name)
	}
	return result
}

func errorResponse(id string, err error) *protocol.TunnelResponse {
	return &protocol.TunnelResponse{
		Type:    protocol.TypeResponse,
		ID:      id,
		Status:  http.StatusBadGateway,
		Headers: http.Header{"Content-Type": {"text/plain; charset=utf-8"}},
		Body:    []byte("tunnelo client: " + err.Error()),
	}
}
