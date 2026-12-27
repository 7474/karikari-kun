package main

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	winmm                  = syscall.NewLazyDLL("winmm.dll")
	waveOutOpen            = winmm.NewProc("waveOutOpen")
	waveOutPrepareHeader   = winmm.NewProc("waveOutPrepareHeader")
	waveOutUnprepareHeader = winmm.NewProc("waveOutUnprepareHeader")
	waveOutWrite           = winmm.NewProc("waveOutWrite")
	waveOutReset           = winmm.NewProc("waveOutReset")
	waveOutClose           = winmm.NewProc("waveOutClose")

	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	createEventW        = kernel32.NewProc("CreateEventW")
	waitForSingleObject = kernel32.NewProc("WaitForSingleObject")
	closeHandle         = kernel32.NewProc("CloseHandle")
)

const (
	waveMapper     = ^uintptr(0)
	waveFormatPCM  = 1
	callbackEvent  = 0x00050000
	whdrDone       = 0x00000001
	whdrPrepared   = 0x00000002
	mmSysErrNoErr  = 0
	numWaveBuffers = 3
	waitTimeoutMs  = 500
)

type waveFormatEx struct {
	wFormatTag      uint16
	nChannels       uint16
	nSamplesPerSec  uint32
	nAvgBytesPerSec uint32
	nBlockAlign     uint16
	wBitsPerSample  uint16
	cbSize          uint16
}

type waveHdr struct {
	lpData          uintptr
	dwBufferLength  uint32
	dwBytesRecorded uint32
	dwUser          uintptr
	dwFlags         uint32
	dwLoops         uint32
	lpNext          uintptr
	reserved        uintptr
}

type waveOutPlayer struct {
	handle  uintptr
	event   uintptr
	buffers [numWaveBuffers][]int16
	headers [numWaveBuffers]waveHdr
	inUse   [numWaveBuffers]bool
}

func newAudioPlayer() (audioPlayer, error) {
	p := &waveOutPlayer{}
	// Verify default audio device availability at startup.
	if err := p.open(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *waveOutPlayer) open() error {
	if p.handle != 0 {
		return nil
	}

	ev, _, err := createEventW.Call(0, 0, 0, 0)
	if ev == 0 {
		return fmt.Errorf("creating audio event failed: %w", err)
	}

	format := waveFormatEx{
		wFormatTag:      waveFormatPCM,
		nChannels:       1,
		nSamplesPerSec:  sampleRate,
		nAvgBytesPerSec: sampleRate * 2,
		nBlockAlign:     2,
		wBitsPerSample:  16,
		cbSize:          0,
	}

	var handle uintptr
	res, _, _ := waveOutOpen.Call(
		uintptr(unsafe.Pointer(&handle)),
		waveMapper,
		uintptr(unsafe.Pointer(&format)),
		ev,
		0,
		callbackEvent,
	)
	if res != mmSysErrNoErr {
		closeHandle.Call(ev)
		return fmt.Errorf("opening default audio device failed (MMRESULT %d)", res)
	}

	p.handle = handle
	p.event = ev
	for i := range p.buffers {
		if len(p.buffers[i]) != chunkSamples {
			p.buffers[i] = make([]int16, chunkSamples)
		}
		p.headers[i] = waveHdr{}
		p.inUse[i] = false
	}
	return nil
}

func (p *waveOutPlayer) acquireSlot() (int, error) {
	for attempt := 0; attempt < 4; attempt++ {
		for i := range p.headers {
			if !p.inUse[i] {
				return i, nil
			}
			if p.headers[i].dwFlags&whdrDone != 0 {
				if p.headers[i].dwFlags&whdrPrepared != 0 {
					waveOutUnprepareHeader.Call(p.handle, uintptr(unsafe.Pointer(&p.headers[i])), unsafe.Sizeof(p.headers[i]))
				}
				p.inUse[i] = false
				return i, nil
			}
		}
		waitForSingleObject.Call(p.event, waitTimeoutMs)
	}
	return -1, fmt.Errorf("audio output buffer timed out")
}

func (p *waveOutPlayer) Write(samples []int16) error {
	if len(samples) == 0 {
		return nil
	}
	if err := p.open(); err != nil {
		return err
	}

	slot, err := p.acquireSlot()
	if err != nil {
		return err
	}

	if len(p.buffers[slot]) < len(samples) {
		p.buffers[slot] = make([]int16, len(samples))
	}
	copy(p.buffers[slot], samples)

	hdr := &p.headers[slot]
	*hdr = waveHdr{
		lpData:         uintptr(unsafe.Pointer(&p.buffers[slot][0])),
		dwBufferLength: uint32(len(samples) * 2),
	}

	res, _, _ := waveOutPrepareHeader.Call(p.handle, uintptr(unsafe.Pointer(hdr)), unsafe.Sizeof(*hdr))
	if res != mmSysErrNoErr {
		return fmt.Errorf("preparing audio buffer failed (MMRESULT %d)", res)
	}

	res, _, _ = waveOutWrite.Call(p.handle, uintptr(unsafe.Pointer(hdr)), unsafe.Sizeof(*hdr))
	if res != mmSysErrNoErr {
		waveOutUnprepareHeader.Call(p.handle, uintptr(unsafe.Pointer(hdr)), unsafe.Sizeof(*hdr))
		return fmt.Errorf("writing audio buffer failed (MMRESULT %d)", res)
	}

	p.inUse[slot] = true
	return nil
}

func (p *waveOutPlayer) Close() error {
	if p.handle == 0 {
		return nil
	}

	waveOutReset.Call(p.handle)
	for i := range p.headers {
		if p.headers[i].dwFlags&whdrPrepared != 0 {
			waveOutUnprepareHeader.Call(p.handle, uintptr(unsafe.Pointer(&p.headers[i])), unsafe.Sizeof(p.headers[i]))
		}
		p.headers[i] = waveHdr{}
		p.inUse[i] = false
	}
	waveOutClose.Call(p.handle)
	p.handle = 0

	if p.event != 0 {
		closeHandle.Call(p.event)
		p.event = 0
	}
	return nil
}
