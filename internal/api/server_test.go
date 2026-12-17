package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"bluelock/internal/bridge"
	"bluelock/internal/engine"
	"bluelock/internal/model"
	"bluelock/internal/store"
)

func TestAPILifecycleWithSimulator(t *testing.T) {
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	sim := bridge.NewSimulatorAdapter()
	m := engine.NewMachine(st, sim)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := m.Start(ctx); err != nil {
		t.Fatalf("machine.Start: %v", err)
	}
	defer func() { _ = m.Close() }()

	srv := NewServer(m, "")
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// 1. Health endpoint.
	resp, err := http.Get(ts.URL + "/api/health")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/health failed: %v status=%v", err, resp)
	}
	resp.Body.Close()

	// 2. Pair simulated iPhone.
	pairBody, _ := json.Marshal(map[string]string{
		"deviceId": "SIM-IPHONE-16-PRO",
		"name":     "iPhone 16 Pro",
		"address":  "4A:8F:2C:91:E0:12",
	})
	resp, err = http.Post(ts.URL+"/api/devices/pair", "application/json", bytes.NewReader(pairBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/devices/pair failed: %v", err)
	}
	var snap model.StatusSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	resp.Body.Close()
	if snap.State != model.StateMonitoring || snap.ActiveDevice == nil || !snap.ActiveDevice.Bonded {
		t.Fatalf("expected bonded monitoring state, got state=%s dev=%+v", snap.State, snap.ActiveDevice)
	}

	// 3. Simulate iPhone 15-min MAC rotation via /api/sim/action.
	rotBody := []byte(`{"action":"rotate_mac"}`)
	resp, err = http.Post(ts.URL+"/api/sim/action", "application/json", bytes.NewReader(rotBody))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/sim/action rotate_mac failed: %v", err)
	}
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatalf("decode after rotate_mac: %v", err)
	}
	resp.Body.Close()
	if snap.State != model.StateMonitoring || snap.ActiveDevice.IRKRotations != 1 {
		t.Fatalf("expected irkRotations=1 & monitoring, got state=%s rot=%d", snap.State, snap.ActiveDevice.IRKRotations)
	}

	// 4. Reject invalid config bounds.
	badCfg := snap.Config
	badCfg.GracePeriodSec = 99
	rawBad, _ := json.Marshal(badCfg)
	req, _ := http.NewRequest(http.MethodPut, ts.URL+"/api/config", bytes.NewReader(rawBad))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid config, got %v", resp.StatusCode)
	}
	resp.Body.Close()

	// 5. Verify Private Network Access & CORS preflight for https://home.zhaoyouning.com.
	preReq, _ := http.NewRequest(http.MethodOptions, ts.URL+"/api/status", nil)
	preReq.Header.Set("Origin", "https://home.zhaoyouning.com")
	preReq.Header.Set("Access-Control-Request-Private-Network", "true")
	resp, err = http.DefaultClient.Do(preReq)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("OPTIONS preflight failed: err=%v status=%v", err, resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "https://home.zhaoyouning.com" {
		t.Fatalf("unexpected ACAO: %q", got)
	}
	if got := resp.Header.Get("Access-Control-Allow-Private-Network"); got != "true" {
		t.Fatalf("expected PNA header true, got %q", got)
	}
	resp.Body.Close()
}
