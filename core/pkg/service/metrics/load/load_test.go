// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package load_test

import (
	"context"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/metrics/load"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

const interval = 2 * time.Second

// host is the computer that a monitor measures.
type host struct {
	mu       sync.Mutex
	cpuErr   error
	disk     *storage.DiskSpace
	cpu      []cpu.TimesStat
	recorded telem.Size
}

func (h *host) diskSpace() (storage.DiskSpace, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.disk == nil {
		return storage.DiskSpace{}, false
	}
	return *h.disk, true
}

func (h *host) recordedSize() telem.Size {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.recorded
}

func (h *host) cpuTimes(bool) ([]cpu.TimesStat, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cpu, h.cpuErr
}

func (h *host) set(change func(*host)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	change(h)
}

var _ = Describe("Monitor", func() {
	var (
		h       *host
		clock   *timetestutil.Clock
		monitor *load.Monitor
	)
	BeforeEach(func() {
		h = &host{
			disk: &storage.DiskSpace{
				Size:    1000 * telem.Gigabyte,
				Free:    500 * telem.Gigabyte,
				Reserve: 5 * telem.Gigabyte,
			},
			cpu: []cpu.TimesStat{{User: 100, Idle: 100}},
		}
		clock = timetestutil.NewClock(time.Unix(1000, 0))
		monitor = MustSucceed(load.NewMonitor(load.Config{
			DiskSpace: h.diskSpace,
			Recorded:  h.recordedSize,
			CPUTimes:  h.cpuTimes,
			Clock:     clock,
		}))
	})
	run := func(ctx context.Context) {
		GinkgoHelper()
		ctx, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			monitor.Run(ctx)
		}()
		DeferCleanup(func() {
			cancel()
			Eventually(done).Should(BeClosed())
		})
		Eventually(clock.Pending).Should(Equal(1))
	}
	// passIn lets d go by with one measure after each step, and calls each before it.
	// pass does so with the steps of a Core.
	passIn := func(d, step time.Duration, each func(*host)) {
		GinkgoHelper()
		for range d / step {
			if each != nil {
				h.set(each)
			}
			clock.Advance(step)
			Eventually(clock.Pending).
				WithPolling(20 * time.Microsecond).
				Should(Equal(1))
		}
	}
	pass := func(d time.Duration, each func(*host)) {
		GinkgoHelper()
		passIn(d, interval, each)
	}

	Describe("NewMonitor", func() {
		DescribeTable("Should refuse a configuration without an input",
			func(field string, clearInput func(*load.Config)) {
				cfg := load.Config{DiskSpace: h.diskSpace, Recorded: h.recordedSize}
				clearInput(&cfg)
				Expect(load.NewMonitor(cfg)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(field)),
				))
			},
			Entry("the space of the disk", "disk_space", func(c *load.Config) {
				c.DiskSpace = nil
			}),
			Entry("the recorded bytes", "recorded", func(c *load.Config) {
				c.Recorded = nil
			}),
		)

		It("Should measure nothing before Run", func() {
			Expect(monitor.Load()).To(Equal(load.Load{}))
		})
	})

	Describe("CPU", func() {
		It(
			"Should tell the share in use since the last measure",
			func(ctx SpecContext) {
				run(ctx)
				Expect(monitor.Load().CPU).To(BeZero())
				pass(interval, func(h *host) {
					h.cpu = []cpu.TimesStat{{
						User: 101, Nice: 1, System: 1, Irq: 1, Softirq: 1, Steal: 1,
						Idle: 112, Iowait: 2,
					}}
				})
				Expect(monitor.Load().CPU).To(BeNumerically("~", 30, 0.001))
				pass(interval, func(h *host) {
					h.cpu = []cpu.TimesStat{{User: 126, Idle: 114}}
				})
				Expect(monitor.Load().CPU).To(BeNumerically("~", 100, 0.001))
			},
		)

		DescribeTable("Should keep the last share when the host tells none",
			func(ctx SpecContext, fail func(*host)) {
				run(ctx)
				pass(interval, func(h *host) {
					h.cpu = []cpu.TimesStat{{User: 101, Idle: 103}}
				})
				pass(interval, fail)
				Expect(monitor.Load().CPU).To(BeNumerically("~", 25, 0.001))
			},
			Entry("for an error", func(h *host) { h.cpuErr = errors.New("no times") }),
			Entry("for no entry", func(h *host) { h.cpu = nil }),
		)

		It("Should read the computer by default", func(ctx SpecContext) {
			monitor = MustSucceed(load.NewMonitor(load.Config{
				DiskSpace: h.diskSpace,
				Recorded:  h.recordedSize,
				Clock:     clock,
			}))
			run(ctx)
			pass(interval, nil)
			Expect(monitor.Load().CPU).To(BeNumerically(">=", 0))
			Expect(monitor.Load().CPU).To(BeNumerically("<=", 100))
		})
	})

	It("Should tell the share of the memory in use", func(ctx SpecContext) {
		run(ctx)
		Expect(monitor.Load().Memory).To(BeNumerically(">", 0))
		Expect(monitor.Load().Memory).To(BeNumerically("<=", 100))
	})

	Describe("Recording", func() {
		record := func(size telem.Size) func(*host) {
			return func(h *host) { h.recorded += size }
		}

		It("Should tell the bytes of a second", func(ctx SpecContext) {
			h.recorded = telem.Gigabyte
			run(ctx)
			Expect(monitor.Load().Recording).To(BeZero())
			pass(interval, record(6*telem.Megabyte))
			Expect(monitor.Load().Recording).To(Equal(3 * telem.Megabyte))
		})

		It("Should forget what is older than 10 seconds", func(ctx SpecContext) {
			run(ctx)
			pass(20*time.Second, record(20*telem.Megabyte))
			Expect(monitor.Load().Recording).To(Equal(10 * telem.Megabyte))
			pass(4*time.Second, nil)
			Expect(monitor.Load().Recording).To(Equal(6 * telem.Megabyte))
			pass(6*time.Second, nil)
			Expect(monitor.Load().Recording).To(BeZero())
		})
	})

	Describe("Disk", func() {
		// fill takes size from the free space in each measure.
		fill := func(size telem.Size) func(*host) {
			return func(h *host) { h.disk.Free -= size }
		}
		// perDay is what a size in each minute makes in 24 hours.
		const perDay = telem.Size(24 * 60)
		about := func(size telem.Size) OmegaMatcher {
			return HaveValue(BeNumerically("~", size, telem.Kilobyte))
		}

		It("Should tell the last space", func(ctx SpecContext) {
			run(ctx)
			pass(interval, fill(telem.Gigabyte))
			Expect(monitor.Load().Disk).To(HaveValue(Equal(framer.DiskSpace{
				Size:    1000 * telem.Gigabyte,
				Free:    499 * telem.Gigabyte,
				Reserve: 5 * telem.Gigabyte,
			})))
		})

		It("Should tell no disk for samples in memory", func(ctx SpecContext) {
			h.disk = nil
			run(ctx)
			pass(10*time.Minute, nil)
			Expect(monitor.Load().Disk).To(BeNil())
			Expect(monitor.Load().Filling).To(BeNil())
		})

		It("Should tell how fast it fills after an hour", func(ctx SpecContext) {
			run(ctx)
			passIn(59*time.Minute, time.Minute, fill(telem.Megabyte))
			Expect(monitor.Load().Filling).To(BeNil())
			passIn(time.Minute, time.Minute, fill(telem.Megabyte))
			Expect(monitor.Load().Filling).To(about(perDay * telem.Megabyte))
		})

		It("Should go by the last 6 hours", func(ctx SpecContext) {
			run(ctx)
			passIn(3*time.Hour, time.Minute, fill(4*telem.Megabyte))
			passIn(3*time.Hour, time.Minute, nil)
			Expect(monitor.Load().Filling).To(about(perDay * 2 * telem.Megabyte))
			passIn(6*time.Hour, time.Minute, fill(telem.Megabyte))
			Expect(monitor.Load().Filling).To(about(perDay * telem.Megabyte))
		})

		DescribeTable("Should tell zero when it does not fill",
			func(ctx SpecContext, size telem.Size) {
				run(ctx)
				passIn(time.Hour, time.Minute, fill(size))
				Expect(monitor.Load().Filling).To(HaveValue(BeZero()))
			},
			Entry("with the same free space", telem.Size(0)),
			Entry("with more free space", -telem.Megabyte),
		)

		It("Should not overflow on a large disk", func(ctx SpecContext) {
			h.disk.Free = 5_000_000 * telem.Gigabyte
			run(ctx)
			passIn(time.Hour, time.Minute, fill(30*telem.Gigabyte))
			Expect(monitor.Load().Filling).To(HaveValue(
				BeNumerically("~", perDay*30*telem.Gigabyte, telem.Megabyte),
			))
		})

		It("Should tell the forecast of the disk", func(ctx SpecContext) {
			run(ctx)
			Expect(monitor.Load().DiskFullIn).To(BeNil())
			pass(interval, func(h *host) { h.disk.FullIn = new(3 * telem.Hour) })
			Expect(monitor.Load().DiskFullIn).To(HaveValue(Equal(3 * telem.Hour)))
			pass(interval, func(h *host) { h.disk = nil })
			Expect(monitor.Load().DiskFullIn).To(BeNil())
		})
	})
})
