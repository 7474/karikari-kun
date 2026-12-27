package main

import (
	"math"
	"math/rand/v2"
)

const (
	sampleRate    = 44100
	chunkSamples  = sampleRate / 10 // 100ms per streaming chunk
	silenceCutoff = 1e-5
	parkAfterSec  = 12
)

// diskActivity holds sampled physical disk I/O metrics for a polling window.
type diskActivity struct {
	readsPerSec      float64
	writesPerSec     float64
	readBytesPerSec  float64
	writeBytesPerSec float64
}

func (a diskActivity) transfersPerSec() float64 {
	return a.readsPerSec + a.writesPerSec
}

func (a diskActivity) bytesPerSec() float64 {
	return a.readBytesPerSec + a.writeBytesPerSec
}

func (a diskActivity) avgTransferBytes() float64 {
	t := a.transfersPerSec()
	if t <= 0 {
		return 0
	}
	return a.bytesPerSec() / t
}

// randomness estimates how random (vs sequential) the current I/O pattern is, in [0, 1].
// Small average transfer sizes and mixed read/write workloads cause heavy VCA seeking.
func (a diskActivity) randomness() float64 {
	t := a.transfersPerSec()
	if t <= 0 {
		return 0
	}
	avg := a.avgTransferBytes()
	var r float64
	switch {
	case avg <= 0:
		r = 0.7
	case avg <= 8192: // <= 8 KiB/op: strongly random
		r = 1.0
	case avg >= 131072: // >= 128 KiB/op: mostly sequential
		r = 0.12
	default:
		// Smooth log2 interpolation between 8 KiB (2^13) and 128 KiB (2^17).
		norm := (math.Log2(avg) - 13.0) / 4.0
		r = 1.0 - 0.88*norm
	}
	// Concurrent reads and writes force the actuator arm to jump between regions.
	if a.readsPerSec > 0.5 && a.writesPerSec > 0.5 {
		mix := math.Min(a.readsPerSec, a.writesPerSec) / math.Max(a.readsPerSec, a.writesPerSec)
		r = math.Min(1.0, r+0.25*mix)
	}
	return r
}

// biquadBPF is a 2nd-order constant-peak-gain bandpass filter used to model
// a single structural resonance mode of an HDD aluminum chassis / actuator arm.
type biquadBPF struct {
	b0, b1, b2 float64
	a1, a2     float64
	z1, z2     float64
}

func newBiquadBPF(freq, q float64) biquadBPF {
	w0 := 2 * math.Pi * freq / sampleRate
	alpha := math.Sin(w0) / (2 * q)
	cosW0 := math.Cos(w0)
	a0 := 1 + alpha
	return biquadBPF{
		b0: alpha / a0,
		b1: 0,
		b2: -alpha / a0,
		a1: (-2 * cosW0) / a0,
		a2: (1 - alpha) / a0,
	}
}

func (f *biquadBPF) process(x float64) float64 {
	y := f.b0*x + f.z1
	f.z1 = f.b1*x - f.a1*y + f.z2
	f.z2 = f.b2*x - f.a2*y
	return y
}

func (f *biquadBPF) reset() {
	f.z1 = 0
	f.z2 = 0
}

func (f *biquadBPF) energy() float64 {
	return math.Abs(f.z1) + math.Abs(f.z2)
}

type impulseEvent struct {
	offset     int     // samples until trigger
	amp        float64 // excitation strength
	brightness float64 // 0 = dark chassis thud, 1 = sharp high-freq click
	thump      float64 // low-frequency pitch-drop body weight
	duration   int     // excitation burst length in samples
}

type activeExcitation struct {
	remaining  int
	amp        float64
	decay      float64
	brightness float64
}

type soundGenerator struct {
	random *rand.Rand

	// Modal resonator bank modeling one physical 3.5" HDD enclosure & head assembly.
	modes [5]biquadBPF

	// Low-frequency chassis thump oscillator (pitch-dropping mechanical brake impulse).
	thumpEnv   float64
	thumpPhase float64
	thumpFreq  float64

	// Virtual actuator state.
	headPos       float64
	idleSamples   int
	parked        bool
	samplesToNext int
	burstLeft     int
	lastRandom    float64

	// Scheduled sub-chunk micro-impulses (e.g., accelerate -> brake pairs).
	events []impulseEvent
	active []activeExcitation
}

func newSoundGenerator(seed uint64) *soundGenerator {
	return &soundGenerator{
		random: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)),
		modes: [5]biquadBPF{
			newBiquadBPF(215, 3.2),   // Chassis / mounting bay thump
			newBiquadBPF(720, 6.5),   // Aluminum baseplate knock
			newBiquadBPF(1620, 9.0),  // Actuator arm metallic body
			newBiquadBPF(3250, 11.0), // Head stack crisp click
			newBiquadBPF(6100, 7.5),  // Sharp mechanical transient edge
		},
		headPos: 0.25,
	}
}

// scheduleSeek models a single voice-coil actuator movement:
// an initial acceleration tick followed by a braking/settling impact whose delay
// and weight depend on seek distance.
func (g *soundGenerator) scheduleSeek(randomness, writeRatio float64) {
	var target float64
	if randomness < 0.28 {
		// Sequential access: tiny step to an adjacent track.
		step := 0.004 + 0.012*g.random.Float64()
		target = g.headPos + step
		if target > 0.98 {
			target = 0.02
		}
	} else {
		// Random access: jump across the platter weighted by randomness.
		jumpSpan := 0.08 + 0.88*randomness
		offset := (g.random.Float64()*2 - 1) * jumpSpan
		target = math.Max(0.01, math.Min(0.99, g.headPos+offset))
	}

	dist := math.Abs(target - g.headPos)
	g.headPos = target

	if dist < 0.025 {
		// Gentle sequential track-to-track micro-step ("kot").
		g.events = append(g.events, impulseEvent{
			offset:     0,
			amp:        0.18 + 0.14*g.random.Float64(),
			brightness: 0.25 + 0.2*g.random.Float64(),
			thump:      0.10,
			duration:   10 + g.random.IntN(8),
		})
		return
	}

	// 1. Acceleration pulse: short, crisp, lighter than the braking impact.
	accelAmp := (0.28 + 0.35*math.Sqrt(dist)) * (0.85 + 0.3*g.random.Float64())
	g.events = append(g.events, impulseEvent{
		offset:     0,
		amp:        accelAmp,
		brightness: 0.65 + 0.30*g.random.Float64(),
		thump:      0.12 * dist,
		duration:   8 + g.random.IntN(10),
	})

	// 2. Deceleration / bang-bang braking impact after travel time (1.5ms - 7.5ms).
	travelMs := 1.4 + 6.0*math.Pow(dist, 0.7) + 0.8*g.random.Float64()
	brakeOffset := int(travelMs * sampleRate / 1000.0)
	brakeAmp := (0.45 + 0.75*math.Pow(dist, 0.6)) * (0.82 + 0.36*g.random.Float64())
	// Write bursts sound slightly crisper/tighter than long read seeks.
	bright := 0.42 + 0.32*g.random.Float64() + 0.15*writeRatio
	if bright > 1.0 {
		bright = 1.0
	}
	g.events = append(g.events, impulseEvent{
		offset:     brakeOffset,
		amp:        brakeAmp,
		brightness: bright,
		thump:      0.28 + 0.55*dist,
		duration:   14 + g.random.IntN(18),
	})

	// 3. Occasional subtle settling click right after a long seek.
	if dist > 0.35 && g.random.Float64() < 0.55 {
		settleOffset := brakeOffset + int((1.0+1.5*g.random.Float64())*sampleRate/1000.0)
		g.events = append(g.events, impulseEvent{
			offset:     settleOffset,
			amp:        brakeAmp * 0.28,
			brightness: 0.75,
			thump:      0.05,
			duration:   8,
		})
	}
}

func (g *soundGenerator) schedulePark(unload bool) {
	// Soft mechanical latch / ramp load-unload sound ("kotsun").
	amp := 0.42
	bright := 0.45
	if unload {
		amp = 0.52
		bright = 0.65
	}
	g.events = append(g.events,
		impulseEvent{offset: 0, amp: amp * 0.7, brightness: bright, thump: 0.35, duration: 14},
		impulseEvent{offset: sampleRate * 4 / 1000, amp: amp, brightness: bright * 0.7, thump: 0.45, duration: 20},
	)
}

func (g *soundGenerator) resetDSP() {
	for i := range g.modes {
		g.modes[i].reset()
	}
	g.thumpEnv = 0
	g.events = g.events[:0]
	g.active = g.active[:0]
}

// nextGapSamples computes realistic clustered seek intervals (bursts with micro-pauses).
func (g *soundGenerator) nextGapSamples(transfers, threshold, randomness float64) int {
	excess := math.Max(0, transfers-threshold)
	// Effective seek rate scales logarithmically with IOPS and strongly with randomness.
	// Sequential workloads produce far fewer audible seeks than random workloads.
	seekScale := 0.22 + 0.78*randomness
	seeksPerSec := (2.0 + 18.0*math.Log1p(excess*0.6)) * seekScale
	if seeksPerSec > 75 {
		seeksPerSec = 75
	}

	if g.burstLeft > 0 {
		g.burstLeft--
		// Inside a burst: tight 5ms - 18ms chatter ("karikari").
		meanMs := math.Max(5.5, 220.0/seeksPerSec)
		ms := meanMs * (0.55 + 0.9*g.random.Float64())
		if ms > 28 {
			ms = 28
		}
		return int(ms * sampleRate / 1000.0)
	}

	// Start a new burst of 2..6 seeks on random workloads, or single gentle steps on sequential.
	if randomness > 0.35 && transfers > threshold*2 && g.random.Float64() < 0.72 {
		g.burstLeft = 1 + g.random.IntN(5)
	}

	// Pause between bursts so it sounds like real HDD activity rather than a steady metronome.
	meanSec := 1.0 / seeksPerSec
	// Exponential-like jitter clamped to reasonable bounds.
	u := math.Max(1e-4, g.random.Float64())
	gapSec := meanSec * (-math.Log(u)) * 0.85
	if gapSec < 0.006 {
		gapSec = 0.006
	}
	if gapSec > 0.35 {
		gapSec = 0.35
	}
	return int(gapSec * sampleRate)
}

// fillPCM synthesizes len(dst) 16-bit mono PCM samples into dst.
// It returns true if any non-zero sample was produced (including decaying tails).
func (g *soundGenerator) fillPCM(dst []int16, activity diskActivity, threshold, volume float64) bool {
	if volume <= 0 {
		g.resetDSP()
		clear(dst)
		return false
	}

	transfers := activity.transfersPerSec()
	isActive := transfers > 0 && transfers >= threshold
	randomness := activity.randomness()
	var writeRatio float64
	if transfers > 0 {
		writeRatio = activity.writesPerSec / transfers
	}

	var produced bool

	for i := range dst {
		if isActive {
			if g.parked {
				g.parked = false
				g.schedulePark(true)
			}
			g.idleSamples = 0
			g.lastRandom = randomness

			if g.samplesToNext <= 0 {
				g.scheduleSeek(randomness, writeRatio)
				g.samplesToNext = g.nextGapSamples(transfers, threshold, randomness)
			} else {
				g.samplesToNext--
			}
		} else {
			g.burstLeft = 0
			g.samplesToNext = 0
			if !g.parked {
				g.idleSamples++
				if g.idleSamples == parkAfterSec*sampleRate {
					g.parked = true
					g.schedulePark(false)
				}
			}
		}

		// Fire any scheduled sub-chunk micro-impulses.
		nEvents := 0
		for _, ev := range g.events {
			if ev.offset <= 0 {
				g.active = append(g.active, activeExcitation{
					remaining:  ev.duration,
					amp:        ev.amp,
					decay:      0.86 + 0.08*g.random.Float64(),
					brightness: ev.brightness,
				})
				if ev.thump > 0 {
					g.thumpEnv = math.Min(1.2, g.thumpEnv+ev.thump)
					g.thumpFreq = 240 + 60*g.random.Float64()
				}
			} else {
				ev.offset--
				g.events[nEvents] = ev
				nEvents++
			}
		}
		g.events = g.events[:nEvents]

		// Sum active impulse excitations (short broadband + crisp click spikes).
		var darkIn, midIn, highIn float64
		nActive := 0
		for _, ex := range g.active {
			if ex.remaining <= 0 {
				continue
			}
			// Broadband micro-burst weighted toward sharp impulse at onset.
			raw := (2*g.random.Float64() - 1) * ex.amp
			darkIn += raw * (1.15 - 0.55*ex.brightness)
			midIn += raw * (0.75 + 0.35*ex.brightness)
			highIn += raw * (0.25 + 1.05*ex.brightness)

			ex.amp *= ex.decay
			ex.remaining--
			if ex.remaining > 0 && ex.amp > 1e-4 {
				g.active[nActive] = ex
				nActive++
			}
		}
		g.active = g.active[:nActive]

		// Fast silence bypass when all resonators and thump have decayed.
		if darkIn == 0 && midIn == 0 && highIn == 0 && g.thumpEnv < silenceCutoff {
			var resEnergy float64
			for m := range g.modes {
				resEnergy += g.modes[m].energy()
			}
			if resEnergy < silenceCutoff {
				g.thumpEnv = 0
				for m := range g.modes {
					g.modes[m].reset()
				}
				dst[i] = 0
				continue
			}
		}

		// Drive the 5 modal resonators of the HDD enclosure & actuator assembly.
		m0 := g.modes[0].process(darkIn) * 1.10 // 215 Hz chassis thud
		m1 := g.modes[1].process(darkIn) * 1.25 // 720 Hz baseplate knock
		m2 := g.modes[2].process(midIn) * 1.35  // 1620 Hz actuator clack
		m3 := g.modes[3].process(highIn) * 1.20 // 3250 Hz crisp click
		m4 := g.modes[4].process(highIn) * 0.70 // 6100 Hz mechanical edge

		// Pitch-dropping low-end mechanical brake thump (240 Hz -> ~95 Hz).
		var thump float64
		if g.thumpEnv >= silenceCutoff {
			g.thumpPhase += 2 * math.Pi * g.thumpFreq / sampleRate
			if g.thumpPhase >= 2*math.Pi {
				g.thumpPhase -= 2 * math.Pi
			}
			thump = math.Sin(g.thumpPhase) * g.thumpEnv * 0.28
			g.thumpEnv *= 0.992
			g.thumpFreq = 95 + (g.thumpFreq-95)*0.985
		}

		mixed := math.Tanh((m0 + m1 + m2 + m3 + m4 + thump) * 1.35)
		sample := int16(math.Round(mixed * volume * 26000))
		dst[i] = sample
		if sample != 0 {
			produced = true
		}
	}

	return produced
}
