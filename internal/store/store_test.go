package store

import (
	"testing"
	"time"

	"bluelock/internal/model"
)

func TestStorePersistenceAndRingBuffer(t *testing.T) {
	dir := t.TempDir()
	st, err := New(dir)
	if err != nil {
		t.Fatalf("New store failed: %v", err)
	}

	cfg := st.GetConfig()
	cfg.LockMode = model.LockModeRssiProximity
	cfg.GracePeriodSec = 5
	cfg.RssiThreshold = -78
	if err := st.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig failed: %v", err)
	}

	dev := model.Device{
		ID:      "IPHONE-UUID-1",
		Name:    "My iPhone",
		Address: "4A:11:22:33:44:55",
		Bonded:  true,
		IsApple: true,
	}
	if err := st.UpsertPairedDevice(dev); err != nil {
		t.Fatalf("UpsertPairedDevice failed: %v", err)
	}

	// Reload from disk to verify atomic persistence.
	st2, err := New(dir)
	if err != nil {
		t.Fatalf("Reload store failed: %v", err)
	}
	gotCfg := st2.GetConfig()
	if gotCfg.LockMode != model.LockModeRssiProximity || gotCfg.GracePeriodSec != 5 || gotCfg.RssiThreshold != -78 {
		t.Fatalf("persisted config mismatch: %+v", gotCfg)
	}
	devs := st2.GetPairedDevices()
	if len(devs) != 1 || devs[0].ID != "IPHONE-UUID-1" || !devs[0].Bonded {
		t.Fatalf("persisted devices mismatch: %+v", devs)
	}

	// Ring buffer caps at maxEventHistory and returns newest first.
	base := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	for i := 0; i < maxEventHistory+25; i++ {
		st2.AppendEvent("info", "test", "msg", map[string]any{"i": i}, base.Add(time.Duration(i)*time.Second))
	}
	events := st2.ListEvents(500)
	if len(events) != maxEventHistory {
		t.Fatalf("expected %d events, got %d", maxEventHistory, len(events))
	}
	if events[0].Metadata["i"] != maxEventHistory+24 {
		t.Fatalf("expected newest event first, got %v", events[0].Metadata["i"])
	}
}
