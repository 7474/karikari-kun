package main

import (
	"encoding/binary"
	"math"
	"math/rand"
)

const (
	sampleRate = 22050
	samples    = sampleRate / 4
)

type soundGenerator struct {
	random   *rand.Rand
	envelope float64
	phase    float64
}

func (g *soundGenerator) wave(transfersPerSecond, volume float64) []byte {
	if transfersPerSecond <= 0 || volume <= 0 {
		g.envelope = 0
		return nil
	}

	// Each I/O raises the likelihood of a short, decaying mechanical click.
	clicksPerSecond := math.Min(50, math.Max(2, transfersPerSecond))
	data := make([]byte, 44+samples*2)
	copy(data, "RIFF")
	binary.LittleEndian.PutUint32(data[4:], uint32(len(data)-8))
	copy(data[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(data[16:], 16)
	binary.LittleEndian.PutUint16(data[20:], 1)
	binary.LittleEndian.PutUint16(data[22:], 1)
	binary.LittleEndian.PutUint32(data[24:], sampleRate)
	binary.LittleEndian.PutUint32(data[28:], sampleRate*2)
	binary.LittleEndian.PutUint16(data[32:], 2)
	binary.LittleEndian.PutUint16(data[34:], 16)
	copy(data[36:], "data")
	binary.LittleEndian.PutUint32(data[40:], samples*2)

	for i := 0; i < samples; i++ {
		if g.random.Float64() < clicksPerSecond/sampleRate {
			g.envelope = 1
		}
		g.phase += 2 * math.Pi * 170 / sampleRate
		value := (0.65*(2*g.random.Float64()-1) + 0.35*math.Sin(g.phase)) * g.envelope
		g.envelope *= 0.994
		sample := int16(value * volume * 20000)
		binary.LittleEndian.PutUint16(data[44+i*2:], uint16(sample))
	}
	return data
}
