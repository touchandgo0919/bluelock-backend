package bridge

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"bluelock/internal/model"
)

// ProcessAdapter runs a native macOS (Swift) or Windows (C#) helper executable
// and communicates via newline-delimited JSON over stdin/stdout.
type ProcessAdapter struct {
	driverName string
	binaryPath string
	extraArgs  []string

	mu           sync.Mutex
	cmd          *exec.Cmd
	stdin        io.WriteCloser
	capabilities model.Capabilities
	platform     string
	onEvent      EventHandler
	closed       bool
	cancel       context.CancelFunc
	wg           sync.WaitGroup
}

func NewProcessAdapter(driverName, binaryPath string, extraArgs ...string) *ProcessAdapter {
	caps := model.Capabilities{
		BleBonding:      true,
		ConnectedRssi:   runtime.GOOS == "darwin",
		ClassicFallback: true,
		ScreenLock:      true,
		UnlockDetection: true,
	}
	return &ProcessAdapter{
		driverName:   driverName,
		binaryPath:   binaryPath,
		extraArgs:    extraArgs,
		platform:     runtime.GOOS,
		capabilities: caps,
	}
}

func (p *ProcessAdapter) DriverName() string   { return p.driverName }
func (p *ProcessAdapter) PlatformName() string { return p.platform }

func (p *ProcessAdapter) Capabilities() model.Capabilities {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.capabilities
}

func (p *ProcessAdapter) Start(ctx context.Context, onEvent EventHandler) error {
	p.mu.Lock()
	p.onEvent = onEvent
	runCtx, cancel := context.WithCancel(ctx)
	p.cancel = cancel
	p.mu.Unlock()

	if err := p.spawn(runCtx); err != nil {
		return err
	}

	p.wg.Add(1)
	go p.supervise(runCtx)
	return nil
}

func (p *ProcessAdapter) spawn(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, p.binaryPath, p.extraArgs...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("helper stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("helper stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("helper stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start native helper %q: %w", p.binaryPath, err)
	}

	p.mu.Lock()
	p.cmd = cmd
	p.stdin = stdin
	p.mu.Unlock()

	p.wg.Add(2)
	go p.readStdout(stdout)
	go p.readStderr(stderr)

	_ = p.send(model.BridgeCommand{Cmd: "get_capabilities"})
	return nil
}

func (p *ProcessAdapter) supervise(ctx context.Context) {
	defer p.wg.Done()
	backoff := time.Second
	for {
		p.mu.Lock()
		cmd := p.cmd
		p.mu.Unlock()
		if cmd != nil {
			_ = cmd.Wait()
		}

		p.mu.Lock()
		closed := p.closed
		p.cmd = nil
		p.stdin = nil
		onEvent := p.onEvent
		p.mu.Unlock()

		if closed || ctx.Err() != nil {
			return
		}

		if onEvent != nil {
			onEvent(model.BridgeEvent{
				Event:     "adapter_offline",
				Message:   fmt.Sprintf("Native helper exited unexpectedly; restarting in %s", backoff),
				Timestamp: time.Now().UTC(),
			})
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}

		if err := p.spawn(ctx); err != nil {
			log.Printf("[bridge:%s] respawn failed: %v", p.driverName, err)
			if backoff < 10*time.Second {
				backoff *= 2
			}
		} else {
			backoff = time.Second
		}
	}
}

func (p *ProcessAdapter) readStdout(r io.Reader) {
	defer p.wg.Done()
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var ev model.BridgeEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			log.Printf("[bridge:%s] malformed event json: %v (%s)", p.driverName, err, string(line))
			continue
		}
		if ev.Timestamp.IsZero() {
			ev.Timestamp = time.Now().UTC()
		}
		if ev.Event == "ready" {
			p.mu.Lock()
			if ev.Capabilities != nil {
				p.capabilities = *ev.Capabilities
			}
			if ev.Platform != "" {
				p.platform = ev.Platform
			}
			p.mu.Unlock()
		}
		p.mu.Lock()
		handler := p.onEvent
		p.mu.Unlock()
		if handler != nil {
			handler(ev)
		}
	}
}

func (p *ProcessAdapter) readStderr(r io.Reader) {
	defer p.wg.Done()
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		log.Printf("[helper:%s] %s", p.driverName, scanner.Text())
	}
}

func (p *ProcessAdapter) send(cmd model.BridgeCommand) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stdin == nil {
		return errors.New("native helper is not running")
	}
	raw, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	_, err = p.stdin.Write(raw)
	return err
}

func (p *ProcessAdapter) StartScan(timeoutSec int) error {
	return p.send(model.BridgeCommand{Cmd: "start_scan", TimeoutSec: timeoutSec})
}

func (p *ProcessAdapter) StopScan() error {
	return p.send(model.BridgeCommand{Cmd: "stop_scan"})
}

func (p *ProcessAdapter) Connect(deviceID string, triggerBonding bool) error {
	return p.send(model.BridgeCommand{
		Cmd:            "connect",
		DeviceID:       deviceID,
		TriggerBonding: triggerBonding,
	})
}

func (p *ProcessAdapter) Disconnect(deviceID string) error {
	return p.send(model.BridgeCommand{Cmd: "disconnect", DeviceID: deviceID})
}

func (p *ProcessAdapter) ReadRSSI(deviceID string) error {
	return p.send(model.BridgeCommand{Cmd: "read_rssi", DeviceID: deviceID})
}

func (p *ProcessAdapter) ClassicProbe(address string, timeoutMs int) error {
	return p.send(model.BridgeCommand{
		Cmd:       "classic_probe",
		Address:   address,
		TimeoutMs: timeoutMs,
	})
}

func (p *ProcessAdapter) LockScreen(method model.LockMethod, sleepDisplay bool) error {
	return p.send(model.BridgeCommand{Cmd: "lock_screen", Method: method, SleepDisplay: sleepDisplay})
}

func (p *ProcessAdapter) SetAutostart(enabled bool) error {
	return p.send(model.BridgeCommand{Cmd: "set_autostart", Enabled: enabled})
}

func (p *ProcessAdapter) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	cancel := p.cancel
	stdin := p.stdin
	p.mu.Unlock()

	if stdin != nil {
		_ = p.send(model.BridgeCommand{Cmd: "shutdown"})
		_ = stdin.Close()
	}
	if cancel != nil {
		cancel()
	}
	p.wg.Wait()
	return nil
}
