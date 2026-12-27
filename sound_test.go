package main

import (
	"math"
	"testing"
)

func TestFillPCMSilenceAndDecay(t *testing.T) {
	g := newSoundGenerator(42)
	buf := make([]int16, chunkSamples)

	if active := g.fillPCM(buf, 0, 1.0, 1.0); active {
		t.Fatal("idle disk with zero envelope should be silent")
	}
	for _, s := range buf {
		if s != 0 {
			t.Fatalf("expected all zero samples, got %d", s)
		}
	}

	// Below threshold should not trigger new clicks.
	if active := g.fillPCM(buf, 0.5, 1.0, 1.0); active {
		t.Fatal("activity below threshold should not trigger sound")
	}

	// Zero volume must immediately silence output and reset envelopes.
	g.clickEnv = 1
	g.bodyEnv = 1
	if active := g.fillPCM(buf, 100, 1.0, 0); active || g.clickEnv != 0 || g.bodyEnv != 0 {
		t.Fatal("zero volume should produce silence and reset envelopes")
	}
}

func TestFillPCMVolumeScalingAndBounds(t *testing.T) {
	fullGen := newSoundGenerator(42)
	halfGen := newSoundGenerator(42)
	full := make([]int16, chunkSamples)
	half := make([]int16, chunkSamples)

	activeFull := fullGen.fillPCM(full, 100, 1.0, 1.0)
	activeHalf := halfGen.fillPCM(half, 100, 1.0, 0.5)
	if !activeFull || !activeHalf {
		t.Fatal("active disk should produce non-silent PCM")
	}

	var nonzero bool
	for i := range full {
		a := float64(full[i])
		b := float64(half[i])
		if math.Abs(a) > 24000 {
			t.Fatalf("sample out of expected peak bound: %d", full[i])
		}
		if math.Abs(b-a/2) > 1 {
			t.Fatalf("unexpected volume scaling at %d: full=%d half=%d", i, full[i], half[i])
		}
		if full[i] != 0 {
			nonzero = true
		}
	}
	if !nonzero {
		t.Fatal("expected at least one non-zero sample")
	}
}

func TestFillPCMDecaysNaturallyToSilence(t *testing.T) {
	g := newSoundGenerator(42)
	buf := make([]int16, chunkSamples)

	// Trigger activity for a few chunks.
	var triggered bool
	for i := 0; i < 5; i++ {
		if g.fillPCM(buf, 50, 1.0, 1.0) {
			triggered = true
		}
	}
	if !triggered {
		t.Fatal("expected sound to trigger during activity")
	}

	// Once disk goes idle, tail should eventually decay cleanly to silence.
	var becameSilent bool
	for i := 0; i < 10; i++ {
		if !g.fillPCM(buf, 0, 1.0, 1.0) {
			becameSilent = true
			break
		}
	}
	if !becameSilent {
		t.Fatal("expected decaying tail to reach silence")
	}
}

func TestMoreActivityProducesMoreSound(t *testing.T) {
	energy := func(rate float64) float64 {
		g := newSoundGenerator(42)
		buf := make([]int16, chunkSamples)
		var total float64
		for i := 0; i < 30; i++ {
			g.fillPCM(buf, rate, 1.0, 1.0)
			for _, s := range buf {
				total += math.Abs(float64(s))
			}
		}
		return total
	}
	if low, high := energy(2), energy(80); high <= low {
		t.Fatalf("more I/O should produce more sound: low=%f high=%f", low, high)
	}
}
