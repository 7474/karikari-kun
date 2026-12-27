package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeMonitor struct {
	mu          sync.Mutex
	samples     []diskActivity
	errs        []error
	idx         int
	resetCount  int
	closedCount int
}

func (m *fakeMonitor) Sample() (diskActivity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.idx < len(m.errs) && m.errs[m.idx] != nil {
		err := m.errs[m.idx]
		m.idx++
		return diskActivity{}, err
	}
	var v diskActivity
	if m.idx < len(m.samples) {
		v = m.samples[m.idx]
	} else if len(m.samples) > 0 {
		v = m.samples[len(m.samples)-1]
	}
	m.idx++
	return v, nil
}

func (m *fakeMonitor) Reset() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resetCount++
	return nil
}

func (m *fakeMonitor) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closedCount++
	return nil
}

type fakePlayer struct {
	mu          sync.Mutex
	writes      int
	failNext    bool
	closedCount int
	onWrite     func(writes int)
}

func (p *fakePlayer) Write(samples []int16) error {
	p.mu.Lock()
	if p.failNext {
		p.failNext = false
		p.mu.Unlock()
		return errors.New("audio device unavailable")
	}
	p.writes++
	w := p.writes
	cb := p.onWrite
	p.mu.Unlock()
	if cb != nil {
		cb(w)
	}
	return nil
}

func (p *fakePlayer) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closedCount++
	return nil
}

func TestParseFlags(t *testing.T) {
	var stderr bytes.Buffer

	cfg, err := parseFlags([]string{"-volume", "0.3", "-threshold", "2.5", "-preset", "heavy", "-crispness", "0.9", "-park", "0", "-verbose"}, &stderr)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.volume != 0.3 || cfg.threshold != 2.5 || cfg.preset != "heavy" || !cfg.verbose || cfg.showVersion {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	// Preset values should apply unless explicitly overridden by flags.
	if cfg.profile.pitch != 0.80 || cfg.profile.thump != 1.45 || cfg.profile.crispness != 0.9 || cfg.profile.parkAfter != 0 {
		t.Fatalf("unexpected profile overrides: %+v", cfg.profile)
	}

	cfg, err = parseFlags([]string{"-version"}, &stderr)
	if err != nil || !cfg.showVersion {
		t.Fatalf("expected showVersion=true, got %+v, err=%v", cfg, err)
	}

	badCases := [][]string{
		{"-volume", "-0.1"},
		{"-volume", "1.1"},
		{"-threshold", "-1"},
		{"-preset", "unknown"},
		{"-pitch", "0.1"},
		{"-crispness", "1.5"},
		{"-thump", "-0.1"},
		{"-rate", "5.0"},
		{"-park", "-1s"},
		{"extra-arg"},
	}
	for _, args := range badCases {
		if _, err := parseFlags(args, &stderr); err == nil {
			t.Fatalf("expected error for args %v", args)
		}
	}
}

func TestRunStreamsAudioAndStopsCleanly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	act := randomActivity(50)
	mon := &fakeMonitor{samples: []diskActivity{act, act, act, act}}
	player := &fakePlayer{
		onWrite: func(writes int) {
			if writes >= 2 {
				cancel()
			}
		},
	}

	var stdout, stderr bytes.Buffer
	cfg := config{
		volume:    0.5,
		threshold: 1.0,
		verbose:   true,
		interval:  2 * time.Millisecond,
	}

	if err := run(ctx, cfg, mon, player, &stdout, &stderr); err != nil {
		t.Fatalf("run returned error: %v", err)
	}
	if !strings.Contains(stdout.String(), "Monitoring disk activity.") {
		t.Fatalf("missing startup banner: %q", stdout.String())
	}
	if !strings.Contains(stdout.String(), "IOPS: 50.0") {
		t.Fatalf("missing verbose output: %q", stdout.String())
	}
	if player.writes < 2 {
		t.Fatalf("expected at least 2 audio writes, got %d", player.writes)
	}
	if mon.closedCount == 0 || player.closedCount == 0 {
		t.Fatalf("expected monitor and player to be closed on exit")
	}
}

func TestRunRecoversFromTransientMonitorError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()

	mon := &fakeMonitor{
		errs:    []error{errors.New("temporary PDH glitch")},
		samples: []diskActivity{{}, {}},
	}
	player := &fakePlayer{}

	var stdout, stderr bytes.Buffer
	cfg := config{
		volume:    0.5,
		threshold: 1.0,
		interval:  2 * time.Millisecond,
	}

	if err := run(ctx, cfg, mon, player, &stdout, &stderr); err != nil {
		t.Fatalf("run should not abort on transient monitor error: %v", err)
	}
	if mon.resetCount == 0 {
		t.Fatal("expected monitor.Reset() to be called after error")
	}
	if !strings.Contains(stderr.String(), "temporary PDH glitch") {
		t.Fatalf("expected warning in stderr, got %q", stderr.String())
	}
}
