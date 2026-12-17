package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"bluelock/internal/engine"
	"bluelock/internal/model"
)

const Version = "1.0.0"

// Server exposes REST endpoints, SSE live stream, and optional built frontend assets.
type Server struct {
	machine     *engine.Machine
	frontendDir string
	mux         *http.ServeMux
	broker      *sseBroker
}

func NewServer(machine *engine.Machine, frontendDir string) *Server {
	s := &Server{
		machine:     machine,
		frontendDir: frontendDir,
		mux:         http.NewServeMux(),
		broker:      newSSEBroker(),
	}
	machine.Subscribe(s.broker)
	s.registerRoutes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.withCORS(s.mux)
}

func (s *Server) Close() {
	s.machine.Unsubscribe(s.broker)
	s.broker.Close()
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/status", s.handleStatus)

	s.mux.HandleFunc("POST /api/scan/start", s.handleScanStart)
	s.mux.HandleFunc("POST /api/scan/stop", s.handleScanStop)

	s.mux.HandleFunc("POST /api/devices/pair", s.handlePairDevice)
	s.mux.HandleFunc("POST /api/devices/select", s.handleSelectDevice)
	s.mux.HandleFunc("DELETE /api/devices/{id}", s.handleRemoveDevice)

	s.mux.HandleFunc("POST /api/monitor/pause", s.handlePause)
	s.mux.HandleFunc("POST /api/monitor/resume", s.handleResume)
	s.mux.HandleFunc("POST /api/monitor/cancel-grace", s.handleCancelGrace)
	s.mux.HandleFunc("POST /api/lock/now", s.handleLockNow)

	s.mux.HandleFunc("GET /api/config", s.handleGetConfig)
	s.mux.HandleFunc("PUT /api/config", s.handlePutConfig)

	s.mux.HandleFunc("GET /api/events", s.handleListEvents)
	s.mux.HandleFunc("DELETE /api/events", s.handleClearEvents)
	s.mux.HandleFunc("GET /api/events/stream", s.handleSSE)

	s.mux.HandleFunc("POST /api/sim/action", s.handleSimAction)

	if s.frontendDir != "" {
		s.mux.HandleFunc("/", s.handleStaticFrontend)
	}
}

func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if isAllowedOrigin(origin) {
			if origin != "" {
				w.Header().Set("Access-Control-Allow-Origin", origin)
			} else {
				w.Header().Set("Access-Control-Allow-Origin", "*")
			}
			w.Header().Set("Vary", "Origin, Access-Control-Request-Private-Network")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
			if r.Header.Get("Access-Control-Request-Private-Network") == "true" {
				w.Header().Set("Access-Control-Allow-Private-Network", "true")
			}
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isAllowedOrigin(origin string) bool {
	if origin == "" {
		return true
	}
	allowedPrefixes := []string{
		"http://localhost:",
		"http://127.0.0.1:",
		"https://localhost:",
		"https://127.0.0.1:",
	}
	for _, p := range allowedPrefixes {
		if strings.HasPrefix(origin, p) {
			return true
		}
	}
	switch origin {
	case "http://localhost",
		"http://127.0.0.1",
		"https://home.zhaoyouning.com",
		"https://www.zhaoyouning.com",
		"https://home-api.zhaoyouning.com":
		return true
	}
	return false
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	snap := s.machine.Snapshot()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"version":  Version,
		"driver":   snap.Driver,
		"platform": snap.Platform,
		"state":    snap.State,
		"dryRun":   snap.Config.DryRun,
	})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.machine.Snapshot())
}

func (s *Server) handleScanStart(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TimeoutSec int `json:"timeoutSec"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if err := s.machine.StartScan(body.TimeoutSec); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.machine.Snapshot())
}

func (s *Server) handleScanStop(w http.ResponseWriter, r *http.Request) {
	if err := s.machine.StopScan(); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.machine.Snapshot())
}

func (s *Server) handlePairDevice(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"deviceId"`
		Name     string `json:"name"`
		Address  string `json:"address"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.machine.PairDevice(req.DeviceID, req.Name, req.Address); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.machine.Snapshot())
}

func (s *Server) handleSelectDevice(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceID string `json:"deviceId"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.machine.SelectDevice(req.DeviceID); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.machine.Snapshot())
}

func (s *Server) handleRemoveDevice(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.machine.RemoveDevice(id); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.machine.Snapshot())
}

func (s *Server) handlePause(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DurationMinutes int `json:"durationMinutes"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	s.machine.Pause(req.DurationMinutes)
	writeJSON(w, http.StatusOK, s.machine.Snapshot())
}

func (s *Server) handleResume(w http.ResponseWriter, r *http.Request) {
	s.machine.Resume()
	writeJSON(w, http.StatusOK, s.machine.Snapshot())
}

func (s *Server) handleCancelGrace(w http.ResponseWriter, r *http.Request) {
	cancelled := s.machine.CancelGrace()
	writeJSON(w, http.StatusOK, map[string]any{
		"cancelled": cancelled,
		"snapshot":  s.machine.Snapshot(),
	})
}

func (s *Server) handleLockNow(w http.ResponseWriter, r *http.Request) {
	if err := s.machine.LockNow(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.machine.Snapshot())
}

func (s *Server) handleGetConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.machine.GetConfig())
}

func (s *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	cfg := s.machine.GetConfig()
	if err := decodeJSON(r, &cfg); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	updated, err := s.machine.UpdateConfig(cfg)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleListEvents(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if q := r.URL.Query().Get("limit"); q != "" {
		if parsed, err := strconv.Atoi(q); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events": s.machine.ListEvents(limit),
	})
}

func (s *Server) handleClearEvents(w http.ResponseWriter, r *http.Request) {
	s.machine.ClearEvents()
	writeJSON(w, http.StatusOK, map[string]any{"cleared": true})
}

func (s *Server) handleSimAction(w http.ResponseWriter, r *http.Request) {
	var action model.SimAction
	if err := decodeJSON(r, &action); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.machine.TriggerSimAction(action); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.machine.Snapshot())
}

func (s *Server) handleSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := s.broker.AddClient()
	defer s.broker.RemoveClient(ch)

	// Immediately send initial snapshot.
	if err := writeSSEFrame(w, "snapshot", s.machine.Snapshot()); err != nil {
		return
	}
	flusher.Flush()

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case msg, open := <-ch:
			if !open {
				return
			}
			if _, err := w.Write(msg); err != nil {
				return
			}
			flusher.Flush()
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleStaticFrontend(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		http.NotFound(w, r)
		return
	}
	cleaned := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
	target := filepath.Join(s.frontendDir, cleaned)
	if info, err := os.Stat(target); err == nil && !info.IsDir() {
		http.ServeFile(w, r, target)
		return
	}
	http.ServeFile(w, r, filepath.Join(s.frontendDir, "index.html"))
}

// --- SSE Broker ---

type sseBroker struct {
	mu      sync.RWMutex
	clients map[chan []byte]struct{}
	closed  bool
}

func newSSEBroker() *sseBroker {
	return &sseBroker{clients: make(map[chan []byte]struct{})}
}

func (b *sseBroker) AddClient() chan []byte {
	ch := make(chan []byte, 32)
	b.mu.Lock()
	if !b.closed {
		b.clients[ch] = struct{}{}
	} else {
		close(ch)
	}
	b.mu.Unlock()
	return ch
}

func (b *sseBroker) RemoveClient(ch chan []byte) {
	b.mu.Lock()
	if _, ok := b.clients[ch]; ok {
		delete(b.clients, ch)
		close(ch)
	}
	b.mu.Unlock()
}

func (b *sseBroker) OnSnapshot(snap model.StatusSnapshot) {
	b.broadcast("snapshot", snap)
}

func (b *sseBroker) OnLog(ev model.EventLog) {
	b.broadcast("log", ev)
}

func (b *sseBroker) broadcast(event string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	frame := []byte(fmt.Sprintf("event: %s\ndata: %s\n\n", event, raw))
	b.mu.RLock()
	defer b.mu.RUnlock()
	for ch := range b.clients {
		select {
		case ch <- frame:
		default:
			// Drop frame for slow client instead of blocking state machine.
		}
	}
}

func (b *sseBroker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for ch := range b.clients {
		close(ch)
		delete(b.clients, ch)
	}
}

// --- Helpers ---

func writeSSEFrame(w http.ResponseWriter, event string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw)
	return err
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"error": msg})
}

func decodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return errors.New("empty request body")
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid json: %w", err)
	}
	return nil
}
