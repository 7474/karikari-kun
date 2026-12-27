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
	pdhStatusValidData = 0
	pdhStatusNewData   = 1

	counterReadsPerSec      = `\PhysicalDisk(_Total)\Disk Reads/sec`
	counterWritesPerSec     = `\PhysicalDisk(_Total)\Disk Writes/sec`
	counterReadBytesPerSec  = `\PhysicalDisk(_Total)\Disk Read Bytes/sec`
	counterWriteBytesPerSec = `\PhysicalDisk(_Total)\Disk Write Bytes/sec`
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
	query         uintptr
	readsCounter  uintptr
	writesCounter uintptr
	readBytesCtr  uintptr
	writeBytesCtr uintptr
}

func newDiskMonitor() (diskMonitor, error) {
	m := &pdhMonitor{}
	if err := m.open(); err != nil {
		return nil, err
	}
	return m, nil
}

func addCounter(query uintptr, counterPath string) (uintptr, error) {
	path, err := syscall.UTF16PtrFromString(counterPath)
	if err != nil {
		return 0, err
	}
	var counter uintptr
	status, _, _ := pdhAddEnglishCounter.Call(query, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&counter)))
	if err := pdhError("adding disk counter "+counterPath, status); err != nil {
		return 0, err
	}
	return counter, nil
}

func readCounter(counter uintptr) (float64, error) {
	var value counterValue
	status, _, _ := pdhGetFormattedCounter.Call(counter, pdhFmtDouble, 0, uintptr(unsafe.Pointer(&value)))
	if err := pdhError("reading disk counter", status); err != nil {
		return 0, err
	}
	if (value.status != pdhStatusValidData && value.status != pdhStatusNewData) ||
		math.IsNaN(value.value) || math.IsInf(value.value, 0) {
		return 0, fmt.Errorf("disk counter returned invalid data (status 0x%08x)", value.status)
	}
	if value.value < 0 {
		return 0, nil
	}
	return value.value, nil
}

func (m *pdhMonitor) open() error {
	var query uintptr
	status, _, _ := pdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&query)))
	if err := pdhError("opening performance query", status); err != nil {
		return err
	}

	readsCtr, err := addCounter(query, counterReadsPerSec)
	if err != nil {
		pdhCloseQuery.Call(query)
		return err
	}
	writesCtr, err := addCounter(query, counterWritesPerSec)
	if err != nil {
		pdhCloseQuery.Call(query)
		return err
	}
	readBytesCtr, err := addCounter(query, counterReadBytesPerSec)
	if err != nil {
		pdhCloseQuery.Call(query)
		return err
	}
	writeBytesCtr, err := addCounter(query, counterWriteBytesPerSec)
	if err != nil {
		pdhCloseQuery.Call(query)
		return err
	}

	status, _, _ = pdhCollectQueryData.Call(query)
	if err := pdhError("collecting initial disk data", status); err != nil {
		pdhCloseQuery.Call(query)
		return err
	}

	m.query = query
	m.readsCounter = readsCtr
	m.writesCounter = writesCtr
	m.readBytesCtr = readBytesCtr
	m.writeBytesCtr = writeBytesCtr
	return nil
}

func (m *pdhMonitor) Sample() (diskActivity, error) {
	if m.query == 0 {
		if err := m.open(); err != nil {
			return diskActivity{}, err
		}
	}

	status, _, _ := pdhCollectQueryData.Call(m.query)
	if err := pdhError("collecting disk data", status); err != nil {
		return diskActivity{}, err
	}

	reads, err := readCounter(m.readsCounter)
	if err != nil {
		return diskActivity{}, err
	}
	writes, err := readCounter(m.writesCounter)
	if err != nil {
		return diskActivity{}, err
	}
	readBytes, err := readCounter(m.readBytesCtr)
	if err != nil {
		return diskActivity{}, err
	}
	writeBytes, err := readCounter(m.writeBytesCtr)
	if err != nil {
		return diskActivity{}, err
	}

	return diskActivity{
		readsPerSec:      reads,
		writesPerSec:     writes,
		readBytesPerSec:  readBytes,
		writeBytesPerSec: writeBytes,
	}, nil
}

func (m *pdhMonitor) Reset() error {
	_ = m.Close()
	return m.open()
}

func (m *pdhMonitor) Close() error {
	if m.query != 0 {
		pdhCloseQuery.Call(m.query)
		m.query = 0
		m.readsCounter = 0
		m.writesCounter = 0
		m.readBytesCtr = 0
		m.writeBytesCtr = 0
	}
	return nil
}
