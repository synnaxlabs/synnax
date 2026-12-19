// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint_test

import (
	"math/rand/v2"
	"os"
	"slices"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/set"
	. "github.com/synnaxlabs/x/testutil"
)

var errCutFault = errors.New("disk fault of the check")

// cutFaultPlan says which calls that change the root fail: count calls in a row, once
// after calls passed since the open of the file from, or since the start when from is
// empty.
type cutFaultPlan struct {
	from         string
	after, count int
	// late makes each call reach the disk before it fails.
	late bool
}

type cutFault struct {
	mu sync.Mutex
	cutFaultPlan
}

func (f *cutFault) set(plan cutFaultPlan) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cutFaultPlan = plan
}

func (f *cutFault) opens(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.from == name {
		f.from = ""
	}
}

// do makes call, or fails it.
func (f *cutFault) do(call func() error) error {
	f.mu.Lock()
	var fails bool
	if f.from == "" && f.count > 0 {
		if fails = f.after == 0; fails {
			f.count--
		} else {
			f.after--
		}
	}
	late := f.late
	f.mu.Unlock()
	if !fails {
		return call()
	}
	if late {
		return errors.Join(errCutFault, call())
	}
	return errCutFault
}

type cutFaultFS struct {
	xfs.FS
	fault *cutFault
}

func (f cutFaultFS) Open(name string, flag int) (file xfs.File, err error) {
	if flag&os.O_CREATE == 0 {
		return f.FS.Open(name, flag)
	}
	f.fault.opens(name)
	err = f.fault.do(func() error {
		file, err = f.FS.Open(name, flag)
		return err
	})
	if err != nil {
		if file != nil {
			err = errors.Join(err, file.Close())
		}
		return nil, err
	}
	return cutFaultFile{File: file, fault: f.fault}, nil
}

func (f cutFaultFS) Remove(name string) error {
	return f.fault.do(func() error { return f.FS.Remove(name) })
}

func (f cutFaultFS) SyncDir(name string) error {
	return f.fault.do(func() error { return f.FS.SyncDir(name) })
}

type cutFaultFile struct {
	xfs.File
	fault *cutFault
}

func (f cutFaultFile) WriteAt(p []byte, off int64) (n int, err error) {
	err = f.fault.do(func() error {
		n, err = f.File.WriteAt(p, off)
		return err
	})
	return n, err
}

func (f cutFaultFile) Truncate(size int64) error {
	return f.fault.do(func() error { return f.File.Truncate(size) })
}

func (f cutFaultFile) Sync() error {
	return f.fault.do(f.File.Sync)
}

// cutOutcome is how the switch of generation ended: with its head, or with err.
type cutOutcome struct {
	generation uint64
	err        error
}

// cutFileCalls is the number of calls that a switch makes to write one file.
const cutFileCalls = 7

// cutFaultPlanOf returns the fault of head generation under runKey. Seven of eight run
// keys fail the head, each at its own call, and the last fails a part. The next calls
// remove the file and sync the root: with a count of 2, a head whose last sync fails
// stays whole on disk.
func cutFaultPlanOf(runKey, generation uint64, rng *rand.Rand) cutFaultPlan {
	plan := cutFaultPlan{
		from:  checkpoint.Name(generation),
		after: int(runKey % (cutFileCalls + 1)),
		count: 1 + int(runKey/(cutFileCalls+1))%3,
	}
	if plan.after == cutFileCalls {
		plan.from, plan.after = "", rng.IntN(cutFileCalls)
	}
	plan.late = plan.count != 2 && rng.IntN(2) == 0
	return plan
}

var _ = Describe("Check: a switch after switches that failed, over cut, buried, and "+
	"dropped parted segments", func() {
	DescribeTable(
		"Should commit the state as it is now, and open the exact pointers of "+
			"the newest whole head from each crash image",
		func(runKey uint64) {
			disk := MustSucceed(fault.New(fault.Config{}))
			for g := uint64(1); g <= cutGenerations; g++ {
				f := MustSucceed(disk.Open(log.Name(g), os.O_CREATE|os.O_RDWR))
				Expect(f.Close()).To(Succeed())
			}
			rng := rand.New(rand.NewPCG(runKey, 0xfa17))
			m := newCutModel(runKey)
			want := map[uint64]cutView{}
			s, view := m.snapshot(1)
			want[1] = view
			Expect(checkpoint.Write(disk, cutDB, 1, s)).To(Succeed())
			Expect(disk.SyncDir("")).To(Succeed())
			im := &cutImages{disk: disk, runKey: runKey}
			faults := &cutFault{}
			outcomes := make(chan cutOutcome, 16)
			c := MustSucceed(checkpoint.New(checkpoint.Config{
				FS:         cutFaultFS{FS: cutFS{FS: disk, im: im}, fault: faults},
				DB:         cutDB,
				LogSize:    1 << 20,
				OnPrepared: func(uint64, error) {},
				OnFailed: func(g uint64, err error) {
					if errors.Is(err, checkpoint.ErrWriteFailed) {
						outcomes <- cutOutcome{generation: g, err: err}
					}
				},
				OnParted: func(
					g uint64,
					_ []state.Tag,
					_ []state.PartRange,
					_ []state.Part,
					_ []uint64,
				) {
					outcomes <- cutOutcome{generation: g}
				},
				Executor: func(f func()) { f() },
				PartSize: 1,
			}))
			stop := start(c)
			// end switches to head g of s and returns the error of its switch.
			end := func(g uint64, s *state.Snapshot) error {
				GinkgoHelper()
				c.Head(g, s)
				var o cutOutcome
				Eventually(outcomes).Should(Receive(&o))
				Expect(o.generation).To(Equal(g))
				return o.err
			}

			// kept are the kills of the failed switches, which the state keeps, and
			// parted the segments that the last head holds in parts.
			var kept []state.Kill
			parted := set.New[uint64]()
			committed := func(g uint64) {
				kept = nil
				parted = set.New[uint64]()
				for _, segs := range want[g] {
					for _, seg := range segs {
						if seg.Sealed {
							parted.Add(seg.ID)
						}
					}
				}
			}
			// next moves the model to the snapshot of head g.
			next := func(g uint64) *state.Snapshot {
				s, want[g] = m.snapshot(g)
				s.Kills = append(slices.Clone(kept), s.Kills...)
				return s
			}

			m.log = 1
			m.step()
			Expect(end(2, next(2))).To(Succeed())
			committed(2)

			m.log = 2
			m.step()
			s = next(3)
			faults.set(cutFaultPlanOf(runKey, 3, rng))
			Expect(end(3, s)).To(MatchError(errCutFault))
			faults.set(cutFaultPlan{})
			kept = s.Kills

			// The next switch breaks the rule that each segment which leaves the state
			// has a kill.
			m.log = 3
			m.step()
			var key uint32
			at := -1
			for _, k := range m.keys() {
				if i := slices.IndexFunc(m.channels[k], func(c cutSeg) bool {
					return parted.Contains(c.seg.ID)
				}); i >= 0 {
					key, at = k, i
				}
			}
			Expect(
				at,
			).To(BeNumerically(">=", 0), "a parted segment that the state holds")
			broken := m.channels[key][at].seg.ID
			m.remove(key, at)
			s = next(4)
			kept = slices.Clone(s.Kills)
			s.Kills = slices.DeleteFunc(s.Kills, func(k state.Kill) bool {
				return k.Key == key && k.Segment == broken
			})
			images := len(im.list)
			Expect(end(4, s)).To(MatchError(ContainSubstring(
				"holds a live record of segment %d of key %d that the state does not hold",
				broken,
				key,
			)))
			Expect(
				im.list,
			).To(HaveLen(images), "a switch that breaks a rule writes nothing")

			for g := uint64(5); g <= cutGenerations; g++ {
				m.log = g - 1
				m.step()
				Expect(end(g, next(g))).To(Succeed())
				committed(g)
				newest, view := MustSucceed2(cutNewest(disk))
				Expect(newest).To(Equal(g))
				Expect(view).To(Equal(want[g]))
			}
			stop()
			Expect(im.check(want)).To(BeEmpty())
		},
		cutEntries(),
	)
})
