/*
 *  Copyright (c) 2026 Mikhail Knyazhev <markus621@yandex.com>. All rights reserved.
 *  Use of this source code is governed by a MIT license that can be found in the LICENSE file.
 */

package server

import (
	"sync"
	"time"
)

type connectionLimiter struct {
	mu      sync.Mutex
	max     int
	window  time.Duration
	clients map[string]connectionWindow
}

type connectionWindow struct {
	started time.Time
	count   int
}

func newConnectionLimiter(max int, window time.Duration) *connectionLimiter {
	return &connectionLimiter{max: max, window: window, clients: make(map[string]connectionWindow)}
}

func (l *connectionLimiter) Allow(client string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	window := l.clients[client]
	if window.started.IsZero() || now.Sub(window.started) >= l.window {
		window = connectionWindow{started: now}
	}
	if window.count >= l.max {
		l.clients[client] = window
		return false
	}
	window.count++
	l.clients[client] = window
	return true
}
