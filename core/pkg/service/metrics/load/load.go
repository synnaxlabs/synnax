// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package load measures how much of its computer a Core uses, and how fast its disk
// fills.
package load

import (
	"context"
	"sync/atomic"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

const (
	interval = 2 * time.Second
	// recordingSpan is the time that Load.Recording covers.
	recordingSpan = 10 * time.Second
	// fillingSpan is the longest time that Load.Filling covers, and minFillingSpan the
	// shortest.
	fillingSpan    = 6 * time.Hour
	minFillingSpan = time.Hour
	day            = 24 * time.Hour
)

// Config is the configuration of a Monitor.
type Config struct {
	// DiskSpace returns the space of the disk that holds the samples, or false when it
	// is not known.
	//
	// [REQUIRED]
	DiskSpace func() (storage.DiskSpace, bool)
	// Recorded returns the bytes of samples that the Core wrote to storage since it
	// started.
	//
	// [REQUIRED]
	Recorded func() telem.Size
	// CPUTimes returns the time that the CPUs spent in each state since the computer
	// started, as one entry for all of them when perCPU is false.
	//
	// [OPTIONAL] - Defaults to cpu.Times.
	CPUTimes func(perCPU bool) ([]cpu.TimesStat, error)
	// Clock times the measures. It must be monotonic.
	//
	// [OPTIONAL] - Defaults to xtime.Real.
	Clock xtime.Clock
	// Instrumentation is for logging.
	//
	// [OPTIONAL] - Defaults to noop instrumentation.
	alamos.Instrumentation
}

var _ config.Config[Config] = Config{}

// Override implements config.Config.
func (c Config) Override(other Config) Config {
	c.DiskSpace = override.Nil(c.DiskSpace, other.DiskSpace)
	c.Recorded = override.Nil(c.Recorded, other.Recorded)
	c.CPUTimes = override.Nil(c.CPUTimes, other.CPUTimes)
	c.Clock = override.Nil(c.Clock, other.Clock)
	c.Instrumentation = override.Zero(c.Instrumentation, other.Instrumentation)
	return c
}

// Validate implements config.Config.
func (c Config) Validate() error {
	v := validate.New()
	v.NotNil("disk_space", c.DiskSpace)
	v.NotNil("recorded", c.Recorded)
	v.NotNil("cpu_times", c.CPUTimes)
	v.NotNil("clock", c.Clock)
	return v.Error()
}

// Monitor measures the load of a Core while Run runs.
type Monitor struct {
	last      atomic.Pointer[Load]
	cfg       Config
	recorded  window
	free      window
	cpuBefore cpuTime
}

// NewMonitor returns a Monitor that measures nothing until Run.
func NewMonitor(cfgs ...Config) (*Monitor, error) {
	cfg, err := config.New(Config{CPUTimes: cpu.Times, Clock: xtime.Real}, cfgs...)
	if err != nil {
		return nil, err
	}
	m := &Monitor{
		cfg:      cfg,
		recorded: window{span: recordingSpan},
		free:     window{span: fillingSpan, every: time.Minute},
	}
	m.last.Store(&Load{})
	return m, nil
}

// Load returns the last measure. It is zero before Run. It is safe for concurrent use.
func (m *Monitor) Load() Load { return *m.last.Load() }

// Run measures the load now and every 2 seconds, until ctx ends. Only one Run may run.
func (m *Monitor) Run(ctx context.Context) {
	due := make(chan struct{}, 1)
	for {
		m.measure()
		timer := m.cfg.Clock.RunAt(
			m.cfg.Clock.Now().Add(interval),
			func() { due <- struct{}{} },
		)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-due:
		}
	}
}

func (m *Monitor) measure() {
	now := m.cfg.Clock.Now()
	// A share that cannot be read keeps its last value.
	next := Load{CPU: m.Load().CPU, Memory: m.Load().Memory}
	if share, err := m.cpuShare(); err != nil {
		m.cfg.L.Warn("failed to read the CPU use of the host", zap.Error(err))
	} else {
		next.CPU = share
	}
	if memory, err := mem.VirtualMemory(); err != nil {
		m.cfg.L.Warn("failed to read the memory use of the host", zap.Error(err))
	} else {
		next.Memory = float32(memory.UsedPercent)
	}
	if stored, over := m.recorded.change(now, m.cfg.Recorded()); over > 0 {
		next.Recording = scale(stored, over, time.Second)
	}
	if disk, ok := m.cfg.DiskSpace(); ok {
		next.Disk = &framer.DiskSpace{
			Size: disk.Size, Free: disk.Free, Reserve: disk.Reserve,
		}
		next.DiskFullIn = disk.FullIn
		if freed, over := m.free.change(now, disk.Free); over >= minFillingSpan {
			next.Filling = new(max(0, scale(-freed, over, day)))
		}
	}
	m.last.Store(&next)
}

// cpuTime is the time that the CPUs of a computer spent, in seconds.
type cpuTime struct{ busy, total float64 }

// cpuShare returns the share of the CPUs in use since the last call, or 0 on the first.
// It does not use cpu.Percent, which measures from the last call of any caller in the
// process.
func (m *Monitor) cpuShare() (float32, error) {
	times, err := m.cfg.CPUTimes(false)
	if err != nil {
		return 0, err
	}
	if len(times) == 0 {
		return 0, errors.New("the host tells no CPU times")
	}
	t := times[0]
	// User and Nice hold the time of guests.
	now := cpuTime{busy: t.User + t.System + t.Nice + t.Irq + t.Softirq + t.Steal}
	now.total = now.busy + t.Idle + t.Iowait
	before := m.cpuBefore
	m.cpuBefore = now
	if before.total == 0 || now.total <= before.total {
		return 0, nil
	}
	share := 100 * (now.busy - before.busy) / (now.total - before.total)
	return float32(min(max(share, 0), 100)), nil
}

// window holds readings of a size over the last span, to tell how the size changed.
type window struct {
	readings []reading
	span     time.Duration
	// every is the least time between two readings that the window holds.
	every time.Duration
}

type reading struct {
	at   time.Time
	size telem.Size
}

// change returns how much size grew since the oldest reading that w holds, and the time
// since then. That time is span once the window is full, or a little more. It is zero
// for the first reading.
func (w *window) change(now time.Time, size telem.Size) (telem.Size, time.Duration) {
	if n := len(w.readings); n == 0 || now.Sub(w.readings[n-1].at) >= w.every {
		w.readings = append(w.readings, reading{at: now, size: size})
	}
	old := 0
	for old+1 < len(w.readings) && now.Sub(w.readings[old+1].at) >= w.span {
		old++
	}
	w.readings = append(w.readings[:0], w.readings[old:]...)
	oldest := w.readings[0]
	return size - oldest.size, now.Sub(oldest.at)
}

// scale returns what size over the time over makes in the time to.
func scale(size telem.Size, over, to time.Duration) telem.Size {
	return telem.Size(float64(size) * (float64(to) / float64(over)))
}
