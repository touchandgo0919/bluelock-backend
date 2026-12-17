package engine

import (
	"math"
	"time"

	"bluelock/internal/model"
)

const maxRssiHistory = 60

// RssiTracker applies EWMA smoothing and hysteresis tracking to raw BLE RSSI readings.
type RssiTracker struct {
	initialized bool
	smoothed    float64
	lowSince    time.Time
	history     []model.RssiSample
}

func NewRssiTracker() *RssiTracker {
	return &RssiTracker{
		history: make([]model.RssiSample, 0, maxRssiHistory),
	}
}

// Update ingests a raw RSSI reading and returns the EWMA smoothed value,
// whether the signal is currently below threshold, and how long it has stayed low.
func (r *RssiTracker) Update(raw int, now time.Time, threshold, hysteresis int, alpha float64) (float64, time.Duration) {
	if alpha <= 0 || alpha > 1 {
		alpha = 0.35
	}
	if !r.initialized {
		r.smoothed = float64(raw)
		r.initialized = true
	} else {
		r.smoothed = alpha*float64(raw) + (1-alpha)*r.smoothed
	}
	rounded := math.Round(r.smoothed*10) / 10

	sample := model.RssiSample{
		Timestamp: now.UTC(),
		Raw:       raw,
		Smoothed:  rounded,
	}
	if len(r.history) >= maxRssiHistory {
		r.history = append(r.history[1:], sample)
	} else {
		r.history = append(r.history, sample)
	}

	if rounded <= float64(threshold) {
		if r.lowSince.IsZero() {
			r.lowSince = now
		}
		return rounded, now.Sub(r.lowSince)
	}

	// Hysteresis band: only clear lowSince once signal rises cleanly above threshold + hysteresis.
	if rounded >= float64(threshold+hysteresis) {
		r.lowSince = time.Time{}
		return rounded, 0
	}

	if !r.lowSince.IsZero() {
		return rounded, now.Sub(r.lowSince)
	}
	return rounded, 0
}

func (r *RssiTracker) LowDuration(now time.Time) time.Duration {
	if r.lowSince.IsZero() {
		return 0
	}
	d := now.Sub(r.lowSince)
	if d < 0 {
		return 0
	}
	return d
}

func (r *RssiTracker) ResetLowTimer() {
	r.lowSince = time.Time{}
}

func (r *RssiTracker) Reset() {
	r.initialized = false
	r.smoothed = 0
	r.lowSince = time.Time{}
	r.history = r.history[:0]
}

func (r *RssiTracker) Smoothed() float64 {
	return math.Round(r.smoothed*10) / 10
}

func (r *RssiTracker) History() []model.RssiSample {
	out := make([]model.RssiSample, len(r.history))
	copy(out, r.history)
	return out
}
