package main

import (
	"math"
	"math/rand/v2"
)

const (
	sampleRate    = 22050
	chunkSamples  = sampleRate / 10 // 100ms per streaming chunk
	silenceCutoff = 1e-4
)

type soundGenerator struct {
	random     *rand.Rand
	clickEnv   float64
	bodyEnv    float64
	clickDecay float64
	bodyDecay  float64
	clickFreq  float64
	bodyFreq   float64
	clickPhase float64
	bodyPhase  float64
	clickGain  float64
}

func newSoundGenerator(seed uint64) *soundGenerator {
	return &soundGenerator{
		random:     rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)),
		clickDecay: 0.96,
		bodyDecay:  0.992,
		clickFreq:  2400,
		bodyFreq:   180,
		clickGain:  1,
	}
}

// clicksPerSecond maps disk IOPS to a plausible mechanical seek click rate.
func clicksPerSecond(transfersPerSecond, threshold float64) float64 {
	if transfersPerSecond <= 0 || transfersPerSecond < threshold {
		return 0
	}
	// Logarithmic scaling keeps light activity subtle while heavy I/O sounds busy.
	excess := transfersPerSecond - threshold
	rate := 2.5 + 12.0*math.Log1p(excess)
	return math.Min(65, rate)
}

// fillPCM synthesizes len(dst) 16-bit mono PCM samples into dst.
// It returns true if any non-zero sample was produced (including decaying tails).
func (g *soundGenerator) fillPCM(dst []int16, transfersPerSecond, threshold, volume float64) bool {
	if volume <= 0 {
		g.clickEnv = 0
		g.bodyEnv = 0
		clear(dst)
		return false
	}

	clickRate := clicksPerSecond(transfersPerSecond, threshold)
	triggerProb := clickRate / sampleRate
	var active bool

	for i := range dst {
		if triggerProb > 0 && g.random.Float64() < triggerProb {
			// Randomize each mechanical seek impulse slightly to avoid robotic repetition.
			g.clickGain = 0.55 + 0.45*g.random.Float64()
			g.clickEnv = 1.0
			g.bodyEnv = math.Min(1.0, g.bodyEnv+0.75*g.clickGain)
			g.clickFreq = 1800 + 1800*g.random.Float64()
			g.bodyFreq = 150 + 90*g.random.Float64()
			g.clickDecay = 0.94 + 0.03*g.random.Float64()
			g.bodyDecay = 0.988 + 0.006*g.random.Float64()
		}

		if g.clickEnv < silenceCutoff && g.bodyEnv < silenceCutoff {
			g.clickEnv = 0
			g.bodyEnv = 0
			dst[i] = 0
			continue
		}

		g.clickPhase += 2 * math.Pi * g.clickFreq / sampleRate
		if g.clickPhase >= 2*math.Pi {
			g.clickPhase -= 2 * math.Pi
		}
		g.bodyPhase += 2 * math.Pi * g.bodyFreq / sampleRate
		if g.bodyPhase >= 2*math.Pi {
			g.bodyPhase -= 2 * math.Pi
		}

		noise := 2*g.random.Float64() - 1
		// Sharp high-frequency actuator click + short low-frequency chassis thump.
		click := (0.55*noise + 0.45*math.Sin(g.clickPhase)) * g.clickEnv * g.clickGain
		body := math.Sin(g.bodyPhase) * g.bodyEnv * 0.35
		mixed := math.Tanh(click + body)

		g.clickEnv *= g.clickDecay
		g.bodyEnv *= g.bodyDecay

		sample := int16(math.Round(mixed * volume * 24000))
		dst[i] = sample
		if sample != 0 {
			active = true
		}
	}

	return active
}
