package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"time"
)

var version = "dev"

type diskMonitor interface {
	Sample() (diskActivity, error)
	Reset() error
	Close() error
}

type audioPlayer interface {
	Write(samples []int16) error
	Close() error
}

type config struct {
	volume      float64
	threshold   float64
	verbose     bool
	showVersion bool
	interval    time.Duration
}

const (
	defaultPollInterval = 100 * time.Millisecond
	idleCloseChunks     = 5
	retryBackoff        = time.Second
)

func parseFlags(args []string, stderr io.Writer) (config, error) {
	fs := flag.NewFlagSet("karikari-kun", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var cfg config
	fs.Float64Var(&cfg.volume, "volume", 0.5, "sound volume from 0 to 1")
	fs.Float64Var(&cfg.threshold, "threshold", 1.0, "minimum Disk Transfers/sec to trigger sound")
	fs.BoolVar(&cfg.verbose, "verbose", false, "print sampled disk I/O metrics")
	fs.BoolVar(&cfg.showVersion, "version", false, "print version and exit")
	cfg.interval = defaultPollInterval

	if err := fs.Parse(args); err != nil {
		return config{}, err
	}
	if cfg.showVersion {
		return cfg, nil
	}
	if fs.NArg() != 0 {
		return config{}, fmt.Errorf("no positional arguments are accepted")
	}
	if math.IsNaN(cfg.volume) || cfg.volume < 0 || cfg.volume > 1 {
		return config{}, fmt.Errorf("volume must be between 0 and 1")
	}
	if math.IsNaN(cfg.threshold) || math.IsInf(cfg.threshold, 0) || cfg.threshold < 0 {
		return config{}, fmt.Errorf("threshold must be a non-negative finite number")
	}
	return cfg, nil
}

func run(ctx context.Context, cfg config, monitor diskMonitor, player audioPlayer, stdout, stderr io.Writer) error {
	defer monitor.Close()
	defer player.Close()

	interval := cfg.interval
	if interval <= 0 {
		interval = defaultPollInterval
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	generator := newSoundGenerator(uint64(time.Now().UnixNano()))
	pcm := make([]int16, chunkSamples)

	var (
		silentChunks     int
		monitorWarned    bool
		audioWarned      bool
		nextMonitorRetry time.Time
		nextAudioRetry   time.Time
	)

	fmt.Fprintln(stdout, "Monitoring disk activity. Press Ctrl+C to stop.")
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-ticker.C:
			if !nextMonitorRetry.IsZero() && now.Before(nextMonitorRetry) {
				continue
			}

			activity, err := monitor.Sample()
			if err != nil {
				if !monitorWarned {
					fmt.Fprintf(stderr, "warning: %v (retrying...)\n", err)
					monitorWarned = true
				}
				_ = monitor.Reset()
				nextMonitorRetry = now.Add(retryBackoff)
				continue
			}
			monitorWarned = false
			nextMonitorRetry = time.Time{}

			if cfg.verbose {
				fmt.Fprintf(
					stdout,
					"IOPS: %.1f (R:%.1f W:%.1f) | Avg: %.1f KiB/op | Random: %.0f%%\n",
					activity.transfersPerSec(),
					activity.readsPerSec,
					activity.writesPerSec,
					activity.avgTransferBytes()/1024.0,
					activity.randomness()*100.0,
				)
			}

			active := generator.fillPCM(pcm, activity, cfg.threshold, cfg.volume)
			if !active {
				silentChunks++
				if silentChunks == idleCloseChunks {
					_ = player.Close()
				}
				continue
			}

			silentChunks = 0
			if !nextAudioRetry.IsZero() && now.Before(nextAudioRetry) {
				continue
			}
			if err := player.Write(pcm); err != nil {
				if !audioWarned {
					fmt.Fprintf(stderr, "warning: %v (retrying...)\n", err)
					audioWarned = true
				}
				_ = player.Close()
				nextAudioRetry = now.Add(retryBackoff)
				continue
			}
			audioWarned = false
			nextAudioRetry = time.Time{}
		}
	}
}

func main() {
	cfg, err := parseFlags(os.Args[1:], os.Stderr)
	if err != nil {
		if err == flag.ErrHelp {
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if cfg.showVersion {
		fmt.Println(version)
		return
	}

	monitor, err := newDiskMonitor()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	player, err := newAudioPlayer()
	if err != nil {
		_ = monitor.Close()
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if err := run(ctx, cfg, monitor, player, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
