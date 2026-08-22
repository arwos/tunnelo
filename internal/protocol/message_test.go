package protocol

import (
	"errors"
	"net/http"
	"testing"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   Message
	}{
		{
			name: "request",
			in: &TunnelRequest{
				Type: TypeRequest, ID: "request-1", Method: http.MethodPost, Path: "/v1/items?q=one",
				Headers: http.Header{"Content-Type": {"application/json"}}, Body: []byte(`{"name":"one"}`),
			},
		},
		{
			name: "response",
			in: &TunnelResponse{
				Type: TypeResponse, ID: "request-1", Status: http.StatusCreated,
				Headers: http.Header{"Location": {"/v1/items/1"}}, Body: []byte("created"),
			},
		},
		{
			name: "event",
			in:   &TunnelEvent{Type: TypePing, Payload: []byte(`{"sequence":1}`)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := Encode(tt.in)
			if err != nil {
				t.Fatalf("Encode() error = %v", err)
			}
			got, err := Decode(data)
			if err != nil {
				t.Fatalf("Decode() error = %v", err)
			}
			if string(mustEncode(t, got)) != string(data) {
				t.Fatalf("round trip differs:\n got %s\nwant %s", mustEncode(t, got), data)
			}
		})
	}
}

func TestDecodeRejectsInvalidMessages(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		json string
		err  error
	}{
		{"unknown type", `{"type":"other"}`, ErrUnknownMessageType},
		{"missing request id", `{"type":"request","method":"GET","path":"/"}`, ErrInvalidMessage},
		{"invalid response status", `{"type":"response","id":"a","status":99}`, ErrInvalidMessage},
		{"unknown field", `{"type":"ping","extra":true}`, ErrInvalidMessage},
		{"multiple values", `{"type":"ping"} {"type":"pong"}`, ErrInvalidMessage},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Decode([]byte(tt.json))
			if !errors.Is(err, tt.err) {
				t.Fatalf("Decode() error = %v, want errors.Is(_, %v)", err, tt.err)
			}
		})
	}
}

func TestRequestValidationLimits(t *testing.T) {
	t.Parallel()

	request := TunnelRequest{
		Type: TypeRequest, ID: "a", Method: http.MethodGet, Path: "/",
		Headers: http.Header{"X-Test": {"bad\r\nvalue"}},
	}
	if err := request.Validate(); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("Validate() error = %v, want invalid message", err)
	}
}

func mustEncode(t *testing.T, message Message) []byte {
	t.Helper()
	data, err := Encode(message)
	if err != nil {
		t.Fatalf("Encode() error = %v", err)
	}
	return data
}
