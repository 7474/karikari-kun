package main

import (
	"fmt"
	"math"
	"syscall"
	"unsafe"
)

var (
	pdh                    = syscall.NewLazyDLL("pdh.dll")
	pdhOpenQuery           = pdh.NewProc("PdhOpenQueryW")
	pdhAddEnglishCounter   = pdh.NewProc("PdhAddEnglishCounterW")
	pdhCollectQueryData    = pdh.NewProc("PdhCollectQueryData")
	pdhGetFormattedCounter = pdh.NewProc("PdhGetFormattedCounterValue")
	pdhCloseQuery          = pdh.NewProc("PdhCloseQuery")
)

const (
	pdhFmtDouble       = 0x00000200
	diskCounterPath    = `\PhysicalDisk(_Total)\Disk Transfers/sec`
	pdhStatusValidData = 0
	pdhStatusNewData   = 1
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

type pdhMonitor struct {
	query   uintptr
	counter uintptr
}

func newDiskMonitor() (diskMonitor, error) {
	m := &pdhMonitor{}
	if err := m.open(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *pdhMonitor) open() error {
	var query, counter uintptr
	status, _, _ := pdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&query)))
	if err := pdhError("opening performance query", status); err != nil {
		return err
	}

	path, err := syscall.UTF16PtrFromString(diskCounterPath)
	if err != nil {
		pdhCloseQuery.Call(query)
		return err
	}
	status, _, _ = pdhAddEnglishCounter.Call(query, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&counter)))
	if err := pdhError("adding disk counter", status); err != nil {
		pdhCloseQuery.Call(query)
		return err
	}
	status, _, _ = pdhCollectQueryData.Call(query)
	if err := pdhError("collecting initial disk data", status); err != nil {
		pdhCloseQuery.Call(query)
		return err
	}

	m.query = query
	m.counter = counter
	return nil
}

func (m *pdhMonitor) Sample() (float64, error) {
	if m.query == 0 {
		if err := m.open(); err != nil {
			return 0, err
		}
	}

	status, _, _ := pdhCollectQueryData.Call(m.query)
	if err := pdhError("collecting disk data", status); err != nil {
		return 0, err
	}

	var value counterValue
	status, _, _ = pdhGetFormattedCounter.Call(m.counter, pdhFmtDouble, 0, uintptr(unsafe.Pointer(&value)))
	if err := pdhError("reading disk counter", status); err != nil {
		return 0, err
	}
	if (value.status != pdhStatusValidData && value.status != pdhStatusNewData) ||
		math.IsNaN(value.value) || math.IsInf(value.value, 0) {
		return 0, fmt.Errorf("disk counter returned invalid data (status 0x%08x)", value.status)
	}
	return value.value, nil
}

func (m *pdhMonitor) Reset() error {
	_ = m.Close()
	return m.open()
}

func (m *pdhMonitor) Close() error {
	if m.query != 0 {
		pdhCloseQuery.Call(m.query)
		m.query = 0
		m.counter = 0
	}
	return nil
}
