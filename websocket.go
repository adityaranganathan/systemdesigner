package main

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
)

const (
	maxSystemSockets = 4
	pingInterval     = 15 * time.Second
	pongTimeout      = 35 * time.Second
	writeTimeout     = 3 * time.Second
)

func (s *SystemStore) metricsHandler(development bool) http.HandlerFunc {
	upgrader := websocket.Upgrader{
		HandshakeTimeout: writeTimeout,
		CheckOrigin: func(r *http.Request) bool {
			origin := r.Header.Get("Origin")
			if origin == "" || (development && origin == "http://localhost:5173") {
				return true
			}
			u, err := url.Parse(origin)
			return err == nil && strings.EqualFold(u.Host, r.Host)
		},
	}

	return func(w http.ResponseWriter, r *http.Request) {
		if !websocket.IsWebSocketUpgrade(r) {
			http.Error(w, "websocket upgrade required", http.StatusBadRequest)
			return
		}
		s.socketMu.Lock()
		if s.ctx.Err() != nil {
			s.socketMu.Unlock()
			http.Error(w, "server stopping", http.StatusServiceUnavailable)
			return
		}
		s.sockets.Add(1)
		s.socketMu.Unlock()
		defer s.sockets.Done()

		system := s.acquire(mux.Vars(r)["systemID"])
		if system == nil {
			http.Error(w, "system not found", http.StatusNotFound)
			return
		}
		if system.sockets >= maxSystemSockets {
			system.mu.Unlock()
			http.Error(w, "too many connections for this system", http.StatusTooManyRequests)
			return
		}
		system.sockets++
		system.mu.Unlock()

		defer func() {
			system.mu.Lock()
			defer system.mu.Unlock()
			system.sockets--
			system.lastUsed = time.Now()
			if system.sockets == 0 {
				system.stop()
			}
		}()

		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		conn.SetReadLimit(1024)
		conn.SetReadDeadline(time.Now().Add(pongTimeout))
		conn.SetPongHandler(func(string) error {
			return conn.SetReadDeadline(time.Now().Add(pongTimeout))
		})
		readDone := make(chan struct{})
		go func() {
			defer close(readDone)
			// Reading dispatches pong and close frames. The browser sends no data.
			conn.NextReader()
		}()
		defer func() {
			conn.Close()
			<-readDone
		}()

		ping := time.NewTicker(pingInterval)
		defer ping.Stop()
		metrics := time.NewTicker(metricsInterval)
		defer metrics.Stop()
		var revision uint64
		for {
			select {
			case <-s.ctx.Done():
				conn.WriteControl(websocket.CloseMessage,
					websocket.FormatCloseMessage(websocket.CloseGoingAway, "server stopping"),
					time.Now().Add(writeTimeout))
				return
			case <-readDone:
				return
			case <-ping.C:
				if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeTimeout)); err != nil {
					return
				}
			case <-metrics.C:
				updates, latest := system.updates(revision)
				revision = latest
				conn.SetWriteDeadline(time.Now().Add(writeTimeout))
				for _, update := range updates {
					if err := conn.WriteJSON(update); err != nil {
						return
					}
				}
			}
		}
	}
}
