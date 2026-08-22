/*
 *  Copyright (c) 2026 Mikhail Knyazhev <markus621@yandex.com>. All rights reserved.
 *  Use of this source code is governed by a MIT license that can be found in the LICENSE file.
 */

package server

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/arwos/tunnelo/internal/protocol"
)

var ErrTunnelClosed = errors.New("server: tunnel closed")

type tunnelResult struct {
	response *protocol.TunnelResponse
	err      error
}

// TunnelConn multiplexes public HTTP requests over one client WebSocket.
type TunnelConn struct {
	conn    *websocket.Conn
	writes  sync.Mutex
	mu      sync.Mutex
	pending map[string]chan tunnelResult
	closed  bool
}

func newTunnelConn(conn *websocket.Conn) *TunnelConn {
	return &TunnelConn{conn: conn, pending: make(map[string]chan tunnelResult)}
}

// RoundTrip sends request and waits for the matching response or ctx expiry.
func (t *TunnelConn) RoundTrip(ctx context.Context, request *protocol.TunnelRequest) (*protocol.TunnelResponse, error) {
	result := make(chan tunnelResult, 1)
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil, ErrTunnelClosed
	}
	if _, exists := t.pending[request.ID]; exists {
		t.mu.Unlock()
		return nil, fmt.Errorf("duplicate request ID %q", request.ID)
	}
	t.pending[request.ID] = result
	t.mu.Unlock()

	defer t.removePending(request.ID, result)
	data, err := protocol.Encode(request)
	if err != nil {
		return nil, err
	}
	t.writes.Lock()
	err = t.conn.Write(ctx, websocket.MessageText, data)
	t.writes.Unlock()
	if err != nil {
		return nil, fmt.Errorf("write tunnel request: %w", err)
	}
	select {
	case result := <-result:
		return result.response, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ReadLoop routes client responses until the WebSocket closes.
func (t *TunnelConn) ReadLoop(ctx context.Context) error {
	defer t.failPending(ErrTunnelClosed)
	for {
		messageType, data, err := t.conn.Read(ctx)
		if err != nil {
			return err
		}
		if messageType != websocket.MessageText {
			return errors.New("server: received a non-text tunnel message")
		}
		message, err := protocol.Decode(data)
		if err != nil {
			return fmt.Errorf("decode tunnel response: %w", err)
		}
		switch message := message.(type) {
		case *protocol.TunnelResponse:
			t.deliver(message)
		case *protocol.TunnelEvent:
			if message.Type == protocol.TypePing {
				t.writes.Lock()
				data, encodeErr := protocol.Encode(&protocol.TunnelEvent{Type: protocol.TypePong})
				if encodeErr == nil {
					encodeErr = t.conn.Write(ctx, websocket.MessageText, data)
				}
				t.writes.Unlock()
				if encodeErr != nil {
					return encodeErr
				}
			}
		default:
			return fmt.Errorf("unexpected tunnel message %T", message)
		}
	}
}

// Heartbeat performs protocol-level and WebSocket-level ping checks. A failed
// ping closes the connection, which unblocks ReadLoop and fails its requests.
func (t *TunnelConn) Heartbeat(ctx context.Context, interval, timeout time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			pingCtx, cancel := context.WithTimeout(ctx, timeout)
			err := t.writeEvent(pingCtx, &protocol.TunnelEvent{Type: protocol.TypePing})
			if err == nil {
				err = t.conn.Ping(pingCtx)
			}
			cancel()
			if err != nil {
				t.conn.CloseNow()
				return
			}
		}
	}
}

func (t *TunnelConn) writeEvent(ctx context.Context, event *protocol.TunnelEvent) error {
	data, err := protocol.Encode(event)
	if err != nil {
		return err
	}
	t.writes.Lock()
	defer t.writes.Unlock()
	return t.conn.Write(ctx, websocket.MessageText, data)
}

func (t *TunnelConn) deliver(response *protocol.TunnelResponse) {
	t.mu.Lock()
	result, ok := t.pending[response.ID]
	t.mu.Unlock()
	if ok {
		result <- tunnelResult{response: response}
	}
}

func (t *TunnelConn) removePending(id string, result chan tunnelResult) {
	t.mu.Lock()
	if t.pending[id] == result {
		delete(t.pending, id)
	}
	t.mu.Unlock()
}

func (t *TunnelConn) failPending(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return
	}
	t.closed = true
	for id, result := range t.pending {
		result <- tunnelResult{err: err}
		delete(t.pending, id)
	}
}
