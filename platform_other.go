//go:build !windows

package main

import "fmt"

func newDiskMonitor() (diskMonitor, error) {
	return nil, fmt.Errorf("karikari-kun is only supported on Windows")
}

func newAudioPlayer() (audioPlayer, error) {
	return nil, fmt.Errorf("karikari-kun is only supported on Windows")
}
