package main

import (
	"math"
	"testing"
)

func defaultProfile() soundProfile {
	p, _ := presetProfile("desktop")
	return p
}

func randomActivity(iops float64) diskActivity {
	// 4 KiB/op random reads + writes.
	return diskActivity{
		readsPerSec:      iops * 0.6,
		writesPerSec:     iops * 0.4,
		readBytesPerSec:  iops * 0.6 * 4096,
		writeBytesPerSec: iops * 0.4 * 4096,
	}
}

func sequentialActivity(iops float64) diskActivity {
	// 256 KiB/op large sequential reads.
	return diskActivity{
		readsPerSec:     iops,
		readBytesPerSec: iops * 262144,
	}
}

func TestRandomnessEstimation(t *testing.T) {
	randIO := randomActivity(100)
	seqIO := sequentialActivity(100)
	if randIO.randomness() <= seqIO.randomness()+0.5 {
		t.Fatalf("expected random I/O to have much higher randomness than sequential: rand=%f seq=%f",
			randIO.randomness(), seqIO.randomness())
	}
}

func TestFillPCMSilenceAndDecay(t *testing.T) {
	g := newSoundGenerator(42, defaultProfile())
	buf := make([]int16, chunkSamples)

	if active := g.fillPCM(buf, diskActivity{}, 1.0, 1.0); active {
		t.Fatal("idle disk with zero resonator energy should be silent")
	}
	for _, s := range buf {
		if s != 0 {
			t.Fatalf("expected all zero samples, got %d", s)
		}
	}

	// Below threshold should not trigger new seeks.
	if active := g.fillPCM(buf, randomActivity(0.5), 1.0, 1.0); active {
		t.Fatal("activity below threshold should not trigger sound")
	}

	// Zero volume must immediately silence output.
	g.thumpEnv = 1
	if active := g.fillPCM(buf, randomActivity(100), 1.0, 0); active || g.thumpEnv != 0 {
		t.Fatal("zero volume should produce silence and reset DSP state")
	}
}

func TestFillPCMVolumeScalingAndBounds(t *testing.T) {
	fullGen := newSoundGenerator(42, defaultProfile())
	halfGen := newSoundGenerator(42, defaultProfile())
	full := make([]int16, chunkSamples)
	half := make([]int16, chunkSamples)

	act := randomActivity(120)
	activeFull := fullGen.fillPCM(full, act, 1.0, 1.0)
	activeHalf := halfGen.fillPCM(half, act, 1.0, 0.5)
	if !activeFull || !activeHalf {
		t.Fatal("active random disk I/O should produce non-silent PCM")
	}

	var nonzero bool
	for i := range full {
		a := float64(full[i])
		b := float64(half[i])
		if math.Abs(a) > 26000 {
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
	g := newSoundGenerator(42, defaultProfile())
	buf := make([]int16, chunkSamples)

	var triggered bool
	for i := 0; i < 5; i++ {
		if g.fillPCM(buf, randomActivity(80), 1.0, 1.0) {
			triggered = true
		}
	}
	if !triggered {
		t.Fatal("expected sound to trigger during activity")
	}

	var becameSilent bool
	for i := 0; i < 10; i++ {
		if !g.fillPCM(buf, diskActivity{}, 1.0, 1.0) {
			becameSilent = true
			break
		}
	}
	if !becameSilent {
		t.Fatal("expected resonator tail to decay cleanly to silence")
	}
}

func TestRandomAccessSoundsLouderThanSequential(t *testing.T) {
	energy := func(act diskActivity) float64 {
		g := newSoundGenerator(42, defaultProfile())
		buf := make([]int16, chunkSamples)
		var total float64
		for i := 0; i < 40; i++ {
			g.fillPCM(buf, act, 1.0, 1.0)
			for _, s := range buf {
				total += math.Abs(float64(s))
			}
		}
		return total
	}
	seq := energy(sequentialActivity(80))
	rnd := energy(randomActivity(80))
	if rnd <= seq*1.5 {
		t.Fatalf("expected random access to produce noticeably more seek energy than sequential: random=%f sequential=%f", rnd, seq)
	}
}

func TestMoreActivityProducesMoreSound(t *testing.T) {
	energy := func(act diskActivity) float64 {
		g := newSoundGenerator(42, defaultProfile())
		buf := make([]int16, chunkSamples)
		var total float64
		for i := 0; i < 40; i++ {
			g.fillPCM(buf, act, 1.0, 1.0)
			for _, s := range buf {
				total += math.Abs(float64(s))
			}
		}
		return total
	}
	if low, high := energy(randomActivity(3)), energy(randomActivity(120)); high <= low {
		t.Fatalf("more I/O should produce more sound: low=%f high=%f", low, high)
	}
}
