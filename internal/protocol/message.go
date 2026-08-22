/*
 *  Copyright (c) 2026 Mikhail Knyazhev <markus621@yandex.com>. All rights reserved.
 *  Use of this source code is governed by a MIT license that can be found in the LICENSE file.
 */

package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	// Message type values used on the WebSocket connection.
	TypeRequest   = "request"
	TypeResponse  = "response"
	TypePing      = "ping"
	TypePong      = "pong"
	TypeClose     = "close"
	TypeLog       = "log"
	TypeHeartbeat = "heartbeat"

	// Limits keep the JSON MVP from accepting unbounded messages. Streaming will
	// be introduced by the binary protocol in a later stage.
	MaxIDLength       = 128
	MaxPathLength     = 8 << 10
	MaxHeaderCount    = 100
	MaxHeaderValueLen = 8 << 10
	MaxBodyBytes      = 1 << 20
	MaxEventPayload   = 64 << 10
)

var (
	ErrUnknownMessageType = errors.New("protocol: unknown message type")
	ErrInvalidMessage     = errors.New("protocol: invalid message")
)

// Message is a value that can be transferred over a tunnelo connection.
type Message interface {
	Validate() error
}

// TunnelRequest represents an HTTP request received by the public server.
// Body is encoded as base64 by encoding/json; this preserves arbitrary bytes.
type TunnelRequest struct {
	Type    string      `json:"type"`
	ID      string      `json:"id"`
	Method  string      `json:"method"`
	Path    string      `json:"path"`
	Headers http.Header `json:"headers,omitempty"`
	Body    []byte      `json:"body,omitempty"`
}

// TunnelResponse represents the local client's response to a TunnelRequest.
type TunnelResponse struct {
	Type    string      `json:"type"`
	ID      string      `json:"id"`
	Status  int         `json:"status"`
	Headers http.Header `json:"headers,omitempty"`
	Body    []byte      `json:"body,omitempty"`
}

// TunnelEvent is used for connection control and diagnostics. Payload must be
// a valid JSON value when supplied.
type TunnelEvent struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Encode validates m and serializes it into one JSON WebSocket message.
func Encode(m Message) ([]byte, error) {
	if m == nil {
		return nil, fmt.Errorf("%w: message is nil", ErrInvalidMessage)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(m)
}

// Decode parses and validates one JSON WebSocket message.
func Decode(data []byte) (Message, error) {
	var envelope struct {
		Type string `json:"type"`
	}
	// The envelope intentionally ignores the remaining message fields; strict
	// checking happens after the concrete message type is selected.
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidMessage, err)
	}

	var message Message
	switch envelope.Type {
	case TypeRequest:
		message = &TunnelRequest{}
	case TypeResponse:
		message = &TunnelResponse{}
	case TypePing, TypePong, TypeClose, TypeLog, TypeHeartbeat:
		message = &TunnelEvent{}
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnknownMessageType, envelope.Type)
	}
	if err := decodeStrict(data, message); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidMessage, err)
	}
	if err := message.Validate(); err != nil {
		return nil, err
	}
	return message, nil
}

func (r TunnelRequest) Validate() error {
	if r.Type != TypeRequest {
		return invalid("request type must be %q", TypeRequest)
	}
	if err := validateID(r.ID); err != nil {
		return err
	}
	if r.Method == "" || strings.ContainsAny(r.Method, " \t\r\n") {
		return invalid("request method is invalid")
	}
	if r.Path == "" || !strings.HasPrefix(r.Path, "/") || len(r.Path) > MaxPathLength {
		return invalid("request path is invalid")
	}
	if err := validateHeaders(r.Headers); err != nil {
		return err
	}
	if len(r.Body) > MaxBodyBytes {
		return invalid("request body exceeds %d bytes", MaxBodyBytes)
	}
	return nil
}

func (r TunnelResponse) Validate() error {
	if r.Type != TypeResponse {
		return invalid("response type must be %q", TypeResponse)
	}
	if err := validateID(r.ID); err != nil {
		return err
	}
	if r.Status < http.StatusContinue || r.Status > 599 {
		return invalid("response status is invalid")
	}
	if err := validateHeaders(r.Headers); err != nil {
		return err
	}
	if len(r.Body) > MaxBodyBytes {
		return invalid("response body exceeds %d bytes", MaxBodyBytes)
	}
	return nil
}

func (e TunnelEvent) Validate() error {
	switch e.Type {
	case TypePing, TypePong, TypeClose, TypeLog, TypeHeartbeat:
	default:
		return fmt.Errorf("%w: event type %q is invalid", ErrInvalidMessage, e.Type)
	}
	if len(e.Payload) > MaxEventPayload {
		return invalid("event payload exceeds %d bytes", MaxEventPayload)
	}
	if len(e.Payload) > 0 && !json.Valid(e.Payload) {
		return invalid("event payload is not valid JSON")
	}
	return nil
}

func decodeStrict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("multiple JSON values")
	}
	return nil
}

func validateID(id string) error {
	if id == "" || len(id) > MaxIDLength || strings.ContainsAny(id, "\r\n") {
		return invalid("message id is invalid")
	}
	return nil
}

func validateHeaders(headers http.Header) error {
	if len(headers) > MaxHeaderCount {
		return invalid("too many headers")
	}
	for key, values := range headers {
		if key == "" || strings.ContainsAny(key, "\r\n:") {
			return invalid("header name %q is invalid", key)
		}
		for _, value := range values {
			if len(value) > MaxHeaderValueLen || strings.ContainsAny(value, "\r\n") {
				return invalid("header value for %q is invalid", key)
			}
		}
	}
	return nil
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidMessage, fmt.Sprintf(format, args...))
}
