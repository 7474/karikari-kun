package main

import (
	"flag"
	"fmt"
	"math"
	"math/rand"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"
	"unsafe"
)

var (
	pdh                    = syscall.NewLazyDLL("pdh.dll")
	pdhOpenQuery           = pdh.NewProc("PdhOpenQueryW")
	pdhAddEnglishCounter   = pdh.NewProc("PdhAddEnglishCounterW")
	pdhCollectQueryData    = pdh.NewProc("PdhCollectQueryData")
	pdhGetFormattedCounter = pdh.NewProc("PdhGetFormattedCounterValue")
	pdhCloseQuery          = pdh.NewProc("PdhCloseQuery")
	playSound              = syscall.NewLazyDLL("winmm.dll").NewProc("PlaySoundW")
)

type counterValue struct {
	status uint32
	_      uint32
	value  float64
}

func pdhError(operation string, status uintptr) error {
	if status != 0 {
		return fmt.Errorf("%s: PDH status 0x%08x", operation, uint32(status))
	}
	return nil
}

func run(volume float64) error {
	var query, counter uintptr
	status, _, _ := pdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&query)))
	if err := pdhError("opening performance query", status); err != nil {
		return err
	}
	defer pdhCloseQuery.Call(query)

	path, err := syscall.UTF16PtrFromString(`\PhysicalDisk(_Total)\Disk Transfers/sec`)
	if err != nil {
		return err
	}
	status, _, _ = pdhAddEnglishCounter.Call(query, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&counter)))
	if err := pdhError("adding disk counter", status); err != nil {
		return err
	}
	status, _, _ = pdhCollectQueryData.Call(query)
	if err := pdhError("collecting initial disk data", status); err != nil {
		return err
	}

	interrupt := make(chan os.Signal, 1)
	signal.Notify(interrupt, os.Interrupt)
	defer signal.Stop(interrupt)
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	generator := soundGenerator{random: rand.New(rand.NewSource(time.Now().UnixNano()))}
	fmt.Println("Monitoring disk activity. Press Ctrl+C to stop.")
	for {
		select {
		case <-interrupt:
			return nil
		case <-ticker.C:
			status, _, _ = pdhCollectQueryData.Call(query)
			if err := pdhError("collecting disk data", status); err != nil {
				return err
			}
			var value counterValue
			status, _, _ = pdhGetFormattedCounter.Call(counter, 0x00000200, 0, uintptr(unsafe.Pointer(&value)))
			if err := pdhError("reading disk counter", status); err != nil {
				return err
			}
			if value.status > 1 || math.IsNaN(value.value) || math.IsInf(value.value, 0) {
				return fmt.Errorf("disk counter returned invalid data (status 0x%08x)", value.status)
			}
			wave := generator.wave(value.value, volume)
			if wave != nil {
				ok, _, _ := playSound.Call(uintptr(unsafe.Pointer(&wave[0])), 0, 0x0004|0x0002)
				runtime.KeepAlive(wave)
				if ok == 0 {
					return fmt.Errorf("playing sound failed; check the default audio device")
				}
			}
		}
	}
}

func main() {
	volume := flag.Float64("volume", 0.5, "sound volume from 0 to 1")
	flag.Parse()
	if flag.NArg() != 0 || math.IsNaN(*volume) || *volume < 0 || *volume > 1 {
		fmt.Fprintln(os.Stderr, "volume must be between 0 and 1; no positional arguments are accepted")
		os.Exit(2)
	}
	if err := run(*volume); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
