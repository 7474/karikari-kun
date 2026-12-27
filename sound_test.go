package main

import (
	"encoding/binary"
	"math"
	"math/rand"
	"testing"
)

func generator() *soundGenerator {
	return &soundGenerator{random: rand.New(rand.NewSource(42))}
}

func TestWaveSilence(t *testing.T) {
	g := generator()
	g.envelope = 1
	if wave := g.wave(0, 1); wave != nil || g.envelope != 0 {
		t.Fatal("idle disks should not produce sound")
	}
	if wave := g.wave(100, 0); wave != nil {
		t.Fatal("zero volume should not produce sound")
	}
}

func TestWaveFormatAndVolume(t *testing.T) {
	full := generator().wave(100, 1)
	half := generator().wave(100, 0.5)
	if len(full) != 44+samples*2 || string(full[:4]) != "RIFF" ||
		string(full[8:12]) != "WAVE" || string(full[36:40]) != "data" ||
		binary.LittleEndian.Uint32(full[4:8]) != uint32(len(full)-8) ||
		binary.LittleEndian.Uint32(full[24:28]) != sampleRate ||
		binary.LittleEndian.Uint32(full[40:44]) != samples*2 {
		t.Fatal("invalid PCM WAV header")
	}
	var nonzero bool
	for i := 44; i < len(full); i += 2 {
		a := int16(binary.LittleEndian.Uint16(full[i:]))
		b := int16(binary.LittleEndian.Uint16(half[i:]))
		if math.Abs(float64(a)) > 20000 || math.Abs(float64(b)-float64(a)/2) > 1 {
			t.Fatalf("unexpected volume scaling: full=%d half=%d", a, b)
		}
		nonzero = nonzero || a != 0
	}
	if !nonzero {
		t.Fatal("active disk should produce sound")
	}
}

func TestMoreActivityProducesMoreSound(t *testing.T) {
	energy := func(rate float64) float64 {
		g := generator()
		var total float64
		for i := 0; i < 20; i++ {
			wave := g.wave(rate, 1)
			for j := 44; j < len(wave); j += 2 {
				total += math.Abs(float64(int16(binary.LittleEndian.Uint16(wave[j:]))))
			}
		}
		return total
	}
	if low, high := energy(2), energy(50); high <= low {
		t.Fatalf("more I/O should produce more sound: low=%f high=%f", low, high)
	}
}
