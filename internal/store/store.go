package store

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"bluelock/internal/model"
)

const maxEventHistory = 200

type persistedState struct {
	Config        model.Config   `json:"config"`
	PairedDevices []model.Device `json:"pairedDevices"`
}

// Store persists configuration, paired devices, and an in-memory bounded audit log.
type Store struct {
	mu       sync.RWMutex
	filePath string
	config   model.Config
	devices  []model.Device
	events   []model.EventLog
	seq      atomic.Uint64
}

// New initializes a Store in dataDir (empty dataDir runs purely in-memory).
func New(dataDir string) (*Store, error) {
	s := &Store{
		config:  model.DefaultConfig(),
		devices: []model.Device{},
		events:  make([]model.EventLog, 0, maxEventHistory),
	}
	if dataDir == "" {
		return s, nil
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	s.filePath = filepath.Join(dataDir, "state.json")
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load() error {
	data, err := os.ReadFile(s.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("read state file: %w", err)
	}
	var ps persistedState
	ps.Config = model.DefaultConfig()
	if err := json.Unmarshal(data, &ps); err != nil {
		return fmt.Errorf("parse state file: %w", err)
	}
	if err := ps.Config.Validate(); err != nil {
		ps.Config = model.DefaultConfig()
	}
	if ps.Config.Language == "" {
		ps.Config.Language = "zh"
	}
	s.config = ps.Config
	if ps.PairedDevices != nil {
		s.devices = ps.PairedDevices
	}
	return nil
}

func (s *Store) saveLocked() error {
	if s.filePath == "" {
		return nil
	}
	ps := persistedState{
		Config:        s.config,
		PairedDevices: s.devices,
	}
	raw, err := json.MarshalIndent(ps, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}
	tmpPath := s.filePath + ".tmp"
	if err := os.WriteFile(tmpPath, raw, 0o600); err != nil {
		return fmt.Errorf("write temp state: %w", err)
	}
	if err := os.Rename(tmpPath, s.filePath); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("commit state file: %w", err)
	}
	return nil
}

func (s *Store) GetConfig() model.Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.config
}

func (s *Store) SaveConfig(cfg model.Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.config = cfg
	return s.saveLocked()
}

func (s *Store) GetPairedDevices() []model.Device {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]model.Device, len(s.devices))
	copy(out, s.devices)
	return out
}

func (s *Store) UpsertPairedDevice(dev model.Device) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.devices {
		if s.devices[i].ID == dev.ID {
			s.devices[i] = dev
			return s.saveLocked()
		}
	}
	s.devices = append(s.devices, dev)
	return s.saveLocked()
}

func (s *Store) RemovePairedDevice(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i := range s.devices {
		if s.devices[i].ID == id {
			idx = i
			break
		}
	}
	if idx == -1 {
		return false, nil
	}
	s.devices = append(s.devices[:idx], s.devices[idx+1:]...)
	if s.config.ActiveDeviceID == id {
		s.config.ActiveDeviceID = ""
	}
	return true, s.saveLocked()
}

func (s *Store) AppendEvent(level, eventType, message string, meta map[string]any, now time.Time) model.EventLog {
	id := fmt.Sprintf("evt-%d-%d", now.UnixMilli(), s.seq.Add(1))
	ev := model.EventLog{
		ID:        id,
		Timestamp: now.UTC(),
		Level:     level,
		Type:      eventType,
		Message:   message,
		Metadata:  meta,
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.events) >= maxEventHistory {
		s.events = append(s.events[1:], ev)
	} else {
		s.events = append(s.events, ev)
	}
	return ev
}

// ListEvents returns up to limit most recent events in newest-first order.
func (s *Store) ListEvents(limit int) []model.EventLog {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := len(s.events)
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]model.EventLog, 0, limit)
	for i := n - 1; i >= n-limit; i-- {
		out = append(out, s.events[i])
	}
	return out
}

func (s *Store) ClearEvents() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = s.events[:0]
}
