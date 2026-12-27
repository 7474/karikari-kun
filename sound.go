package main

import (
	"fmt"
	"math"
	"math/rand/v2"
	"time"
)

const (
	sampleRate    = 44100
	chunkSamples  = sampleRate / 10 // 100ms per streaming chunk
	silenceCutoff = 1e-5
)

// soundProfile controls the acoustic character and timing of the synthesized HDD.
type soundProfile struct {
	pitch     float64       // Resonator frequency multiplier (0.5 .. 2.0)
	crispness float64       // Transient sharpness & high-frequency edge (0 .. 1)
	thump     float64       // Low-frequency chassis brake weight (0 .. 2)
	rate      float64       // Seek event frequency multiplier (0.2 .. 3.0)
	parkAfter time.Duration // Idle duration before head park sound (0 disables)
}

func presetProfile(name string) (soundProfile, error) {
	switch name {
	case "desktop":
		return soundProfile{
			pitch:     1.0,
			crispness: 0.65,
			thump:     0.85,
			rate:      1.0,
			parkAfter: 12 * time.Second,
		}, nil
	case "vintage":
		return soundProfile{
			pitch:     1.18,
			crispness: 0.92,
			thump:     0.65,
			rate:      1.15,
			parkAfter: 10 * time.Second,
		}, nil
	case "heavy":
		return soundProfile{
			pitch:     0.80,
			crispness: 0.55,
			thump:     1.45,
			rate:      1.05,
			parkAfter: 15 * time.Second,
		}, nil
	case "laptop":
		return soundProfile{
			pitch:     1.38,
			crispness: 0.78,
			thump:     0.35,
			rate:      0.95,
			parkAfter: 8 * time.Second,
		}, nil
	default:
		return soundProfile{}, fmt.Errorf("unknown preset %q (valid: desktop, vintage, heavy, laptop)", name)
	}
}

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
	// Clamp below Nyquist to keep the filter unconditionally stable for all pitch settings.
	if freq > sampleRate*0.45 {
		freq = sampleRate * 0.45
	}
	if freq < 40 {
		freq = 40
	}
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
	age        int
	amp        float64
	decay      float64
	brightness float64
	polarity   float64
}

type soundGenerator struct {
	random  *rand.Rand
	profile soundProfile

	// Modal resonator bank modeling one physical HDD enclosure & head assembly.
	modes [5]biquadBPF

	// Low-frequency chassis thump oscillator (pitch-dropping mechanical brake impulse).
	thumpEnv   float64
	thumpPhase float64
	thumpFreq  float64

	// Virtual actuator state.
	headPos       float64
	idleSamples   int
	parkSamples   int
	parked        bool
	samplesToNext int
	burstLeft     int

	// Scheduled sub-chunk micro-impulses (e.g., accelerate -> brake pairs).
	events []impulseEvent
	active []activeExcitation
}

func newSoundGenerator(seed uint64, profile soundProfile) *soundGenerator {
	if profile.pitch <= 0 {
		profile, _ = presetProfile("desktop")
	}
	// Higher crispness tightens resonator Q slightly for drier, shorter transients.
	qScale := 1.25 - 0.45*profile.crispness
	p := profile.pitch

	var parkSamples int
	if profile.parkAfter > 0 {
		parkSamples = int(profile.parkAfter.Seconds() * sampleRate)
	}

	return &soundGenerator{
		random:  rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)),
		profile: profile,
		modes: [5]biquadBPF{
			newBiquadBPF(280*p, 2.0*qScale),  // Tight chassis knock
			newBiquadBPF(950*p, 3.2*qScale),  // Hard baseplate core ("ko")
			newBiquadBPF(2200*p, 4.2*qScale), // Crisp actuator body ("kari")
			newBiquadBPF(4300*p, 4.5*qScale), // Sharp head-stack click ("ka/ri")
			newBiquadBPF(7800*p, 3.0*qScale), // Dry mechanical transient edge
		},
		headPos:     0.25,
		parkSamples: parkSamples,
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
	crisp := g.profile.crispness

	if dist < 0.025 {
		// Gentle sequential track-to-track micro-step ("kot").
		g.events = append(g.events, impulseEvent{
			offset:     0,
			amp:        0.22 + 0.14*g.random.Float64(),
			brightness: math.Min(1.0, 0.25+0.35*crisp+0.15*g.random.Float64()),
			thump:      0.08,
			duration:   4 + g.random.IntN(4),
		})
		return
	}

	// 1. Acceleration pulse: ultra-short, dry click.
	accelAmp := (0.35 + 0.35*math.Sqrt(dist)) * (0.85 + 0.3*g.random.Float64())
	g.events = append(g.events, impulseEvent{
		offset:     0,
		amp:        accelAmp,
		brightness: math.Min(1.0, 0.45+0.45*crisp+0.15*g.random.Float64()),
		thump:      0.08 * dist,
		duration:   3 + g.random.IntN(4),
	})

	// 2. Deceleration / bang-bang braking impact after travel time (1.0ms - 4.8ms).
	travelMs := 1.0 + 3.6*math.Pow(dist, 0.7) + 0.5*g.random.Float64()
	brakeOffset := int(travelMs * sampleRate / 1000.0)
	brakeAmp := (0.55 + 0.70*math.Pow(dist, 0.6)) * (0.82 + 0.36*g.random.Float64())
	// Write bursts sound slightly crisper/tighter than long read seeks.
	bright := math.Min(1.0, 0.30+0.50*crisp+0.20*g.random.Float64()+0.12*writeRatio)
	g.events = append(g.events, impulseEvent{
		offset:     brakeOffset,
		amp:        brakeAmp,
		brightness: bright,
		thump:      0.20 + 0.42*dist,
		duration:   5 + g.random.IntN(6),
	})

	// 3. Occasional subtle settling click right after a long seek.
	if dist > 0.35 && g.random.Float64() < 0.50 {
		settleOffset := brakeOffset + int((0.8+1.1*g.random.Float64())*sampleRate/1000.0)
		g.events = append(g.events, impulseEvent{
			offset:     settleOffset,
			amp:        brakeAmp * 0.30,
			brightness: math.Min(1.0, 0.60+0.35*crisp),
			thump:      0.03,
			duration:   3,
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
		impulseEvent{offset: 0, amp: amp * 0.7, brightness: bright, thump: 0.35, duration: 6},
		impulseEvent{offset: sampleRate * 4 / 1000, amp: amp, brightness: bright * 0.7, thump: 0.45, duration: 8},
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
	seekScale := (0.22 + 0.78*randomness) * g.profile.rate
	seeksPerSec := (2.0 + 18.0*math.Log1p(excess*0.6)) * seekScale
	if seeksPerSec > 90 {
		seeksPerSec = 90
	}
	if seeksPerSec < 0.5 {
		seeksPerSec = 0.5
	}

	if g.burstLeft > 0 {
		g.burstLeft--
		// Inside a burst: tight 5ms - 18ms chatter ("karikari").
		meanMs := math.Max(5.0, 220.0/seeksPerSec)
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

	crisp := g.profile.crispness
	thumpScale := g.profile.thump
	var produced bool

	for i := range dst {
		if isActive {
			if g.parked {
				g.parked = false
				g.schedulePark(true)
			}
			g.idleSamples = 0

			if g.samplesToNext <= 0 {
				g.scheduleSeek(randomness, writeRatio)
				g.samplesToNext = g.nextGapSamples(transfers, threshold, randomness)
			} else {
				g.samplesToNext--
			}
		} else {
			g.burstLeft = 0
			g.samplesToNext = 0
			if g.parkSamples > 0 && !g.parked {
				g.idleSamples++
				if g.idleSamples == g.parkSamples {
					g.parked = true
					g.schedulePark(false)
				}
			}
		}

		// Fire any scheduled sub-chunk micro-impulses.
		nEvents := 0
		for _, ev := range g.events {
			if ev.offset <= 0 {
				pol := 1.0
				if g.random.IntN(2) == 0 {
					pol = -1.0
				}
				g.active = append(g.active, activeExcitation{
					remaining:  ev.duration,
					age:        0,
					amp:        ev.amp,
					decay:      0.58 + 0.18*(1-crisp) + 0.10*g.random.Float64(),
					brightness: ev.brightness,
					polarity:   pol,
				})
				if ev.thump > 0 && thumpScale > 0 {
					g.thumpEnv = math.Min(1.2, g.thumpEnv+ev.thump*thumpScale)
					g.thumpFreq = (240 + 60*g.random.Float64()) * math.Sqrt(g.profile.pitch)
				}
			} else {
				ev.offset--
				g.events[nEvents] = ev
				nEvents++
			}
		}
		g.events = g.events[:nEvents]

		// Sum active impulse excitations: sharp bipolar transient spike + ultra-short burst.
		var darkIn, midIn, highIn, directTick float64
		nActive := 0
		for _, ex := range g.active {
			if ex.remaining <= 0 {
				continue
			}
			var raw float64
			switch ex.age {
			case 0:
				raw = ex.polarity * ex.amp * (1.25 + 0.70*crisp)
				directTick += raw * (0.04 + 0.30*crisp) * (0.5 + 0.5*ex.brightness)
			case 1:
				raw = -ex.polarity * ex.amp * (0.85 + 0.45*crisp)
				directTick += raw * (0.03 + 0.22*crisp) * (0.5 + 0.5*ex.brightness)
			default:
				raw = (2*g.random.Float64() - 1) * ex.amp
			}
			darkIn += raw * (0.95 - 0.50*ex.brightness)
			midIn += raw * (0.75 + 0.40*ex.brightness)
			highIn += raw * (0.30 + 1.15*ex.brightness)

			ex.amp *= ex.decay
			ex.age++
			ex.remaining--
			if ex.remaining > 0 && ex.amp > 1e-4 {
				g.active[nActive] = ex
				nActive++
			}
		}
		g.active = g.active[:nActive]

		// Fast silence bypass when all resonators and thump have decayed.
		if darkIn == 0 && midIn == 0 && highIn == 0 && directTick == 0 && g.thumpEnv < silenceCutoff {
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
		m0 := g.modes[0].process(darkIn) * (0.45 + 0.35*thumpScale)
		m1 := g.modes[1].process(darkIn) * 0.95
		m2 := g.modes[2].process(midIn) * (1.20 + 0.40*crisp)
		m3 := g.modes[3].process(highIn) * (1.05 + 0.80*crisp)
		m4 := g.modes[4].process(highIn) * (0.55 + 0.90*crisp)

		// Tight pitch-dropping low-end mechanical brake thump.
		var thump float64
		if g.thumpEnv >= silenceCutoff {
			g.thumpPhase += 2 * math.Pi * g.thumpFreq / sampleRate
			if g.thumpPhase >= 2*math.Pi {
				g.thumpPhase -= 2 * math.Pi
			}
			thump = math.Sin(g.thumpPhase) * g.thumpEnv * 0.16
			g.thumpEnv *= 0.978
			targetFreq := 105 * math.Sqrt(g.profile.pitch)
			g.thumpFreq = targetFreq + (g.thumpFreq-targetFreq)*0.975
		}

		mixed := math.Tanh((m0 + m1 + m2 + m3 + m4 + thump + directTick) * 1.35)
		sample := int16(math.Round(mixed * volume * 26000))
		dst[i] = sample
		if sample != 0 {
			produced = true
		}
	}

	return produced
}
