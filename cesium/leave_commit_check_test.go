// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"fmt"
	"math/rand/v2"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// leaveSample is a sample that a writer of the leave checks wrote.
type leaveSample struct {
	stamp telem.TimeStamp
	value int64
}

// leaveStep is one call of a leave check: writer w writes a sample at the next stamp,
// writes one again at the last stamp, commits, or takes the control of the index or the
// data channel from the other writer.
type leaveStep struct {
	w    int
	kind int
}

const (
	leaveNext = iota
	leaveAgain
	leaveCommit
	leaveTakeIndex
	leaveTakeData
)

func (s leaveStep) String() string {
	return fmt.Sprintf(
		"w%d:%s",
		s.w,
		[]string{"next", "again", "commit", "index", "data"}[s.kind],
	)
}

// leaveSteps returns every list of n steps of two writers in which writer 0 calls first
// and no writer writes again before a write. Only lists with again hold a write again
// at the last stamp.
func leaveSteps(n int, again bool) [][]leaveStep {
	lists := [][]leaveStep{nil}
	for range n {
		var next [][]leaveStep
		for _, l := range lists {
			wrote := false
			for _, s := range l {
				wrote = wrote || s.kind != leaveCommit
			}
			for w := range 2 {
				if len(l) == 0 && w == 1 {
					continue
				}
				for kind := leaveNext; kind <= leaveCommit; kind++ {
					if kind == leaveAgain && (!again || !wrote) {
						continue
					}
					next = append(
						next,
						append(append([]leaveStep(nil), l...), leaveStep{w, kind}),
					)
				}
			}
		}
		lists = next
	}
	return lists
}

// leaveTakes returns the steps of a control check that writer w may take next, when
// owner holds the writer that controls the index and the writer that controls the data
// channel. A writer takes only a channel that the other writer controls.
func leaveTakes(w int, owner [2]int) []leaveStep {
	steps := []leaveStep{{w, leaveNext}, {w, leaveCommit}}
	if owner[0] != w {
		steps = append(steps, leaveStep{w, leaveTakeIndex})
	}
	if owner[1] != w {
		steps = append(steps, leaveStep{w, leaveTakeData})
	}
	return steps
}

// leaveOwner returns owner after step s.
func leaveOwner(owner [2]int, s leaveStep) [2]int {
	switch s.kind {
	case leaveTakeIndex:
		owner[0] = s.w
	case leaveTakeData:
		owner[1] = s.w
	}
	return owner
}

// leaveControlSteps returns every list of n steps of a control check in which writer 0
// calls first, then count lists of long steps that r draws. Writer 0 controls both
// channels at the start.
func leaveControlSteps(n, count, long int, r *rand.Rand) [][]leaveStep {
	type list struct {
		steps []leaveStep
		owner [2]int
	}
	lists := []list{{}}
	for range n {
		var next []list
		for _, l := range lists {
			for w := range 2 {
				if len(l.steps) == 0 && w == 1 {
					continue
				}
				for _, s := range leaveTakes(w, l.owner) {
					next = append(next, list{
						steps: append(append([]leaveStep(nil), l.steps...), s),
						owner: leaveOwner(l.owner, s),
					})
				}
			}
		}
		lists = next
	}
	out := make([][]leaveStep, 0, len(lists)+count)
	for _, l := range lists {
		out = append(out, l.steps)
	}
	for range count {
		var owner [2]int
		steps := make([]leaveStep, 0, long)
		for range long {
			takes := leaveTakes(r.IntN(2), owner)
			s := takes[r.IntN(len(takes))]
			steps, owner = append(steps, s), leaveOwner(owner, s)
		}
		out = append(out, steps)
	}
	return out
}

// readLeaveKey returns the int64 samples that db holds for key.
func readLeaveKey(ctx context.Context, db *cesium.DB, key cesium.ChannelKey) []int64 {
	GinkgoHelper()
	fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, key))
	out := make([]int64, 0, fr.Get(key).Len())
	for _, s := range fr.Get(key).Series {
		out = append(out, s.Unmarshal[int64]()...)
	}
	return out
}

// readLeave returns the samples that db holds for the index idx and its data channel.
func readLeave(
	ctx context.Context,
	db *cesium.DB,
	idx, data cesium.ChannelKey,
) []leaveSample {
	GinkgoHelper()
	fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx, data))
	var (
		stamps = make([]telem.TimeStamp, 0, fr.Get(idx).Len())
		values = make([]int64, 0, fr.Get(data).Len())
	)
	for _, s := range fr.Get(idx).Series {
		stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
	}
	for _, s := range fr.Get(data).Series {
		values = append(values, s.Unmarshal[int64]()...)
	}
	Expect(values).To(HaveLen(len(stamps)))
	samples := make([]leaveSample, len(stamps))
	for i := range stamps {
		samples[i] = leaveSample{stamp: stamps[i], value: values[i]}
	}
	return samples
}

var _ = Describe("Check: a writer commit leaves only the samples that a later commit "+
	"stored", func() {
	var fs xfs.FS
	BeforeEach(func() {
		DeferCleanup(func() { fs = nil })
	})
	BeforeEach(func() { fs = xfs.NewMem() })
	open := func(ctx SpecContext, opts ...cesium.Option) *cesium.DB {
		GinkgoHelper()
		return mustOpenDBOnFS(ctx, fs, opts...)
	}
	channels := func(ctx SpecContext, db *cesium.DB) (idx, data cesium.ChannelKey) {
		GinkgoHelper()
		idx, data = GenerateChannelKey(), GenerateChannelKey()
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{Key: idx, IsIndex: true, DataType: telem.TimestampT},
			cesium.Channel{Key: data, Index: idx, DataType: telem.Int64T},
		)).To(Succeed())
		return idx, data
	}
	frame := func(idx, data cesium.ChannelKey, s leaveSample) cesium.Frame {
		return telem.MultiFrame([]cesium.ChannelKey{idx, data}, []telem.Series{
			telem.NewSeriesV(s.stamp),
			telem.NewSeriesV(s.value),
		})
	}

	// Two writers share each claim on the old layout, so the commit of one writer also
	// stores the samples that the other wrote before it. The samples on disk are then a
	// prefix of the samples that the two writers wrote, in the order of the writes.
	DescribeTable(
		"Should hold every sample of a writer whose commit returned, for every list of "+
			"steps of two writers",
		func(ctx SpecContext, n int, again bool, opts ...cesium.Option) {
			type outcome struct {
				idx, data cesium.ChannelKey
				steps     []leaveStep
				held      []leaveSample
			}
			var db *cesium.DB
			DeferCleanup(func(ctx SpecContext) {
				if db != nil {
					Expect(db.Close(ctx)).To(Succeed())
				}
			})
			// Each batch of lists opens on a new file system, which frees the channels
			// of the batches before it.
			for batch := range slices.Chunk(leaveSteps(n, again), 1024) {
				fs = xfs.NewMem()
				db = openDBOnFS(ctx, fs, opts...)
				stopRun := StartRun(db.Run)
				outcomes := make([]outcome, 0, len(batch))
				for _, steps := range batch {
					idx, data := channels(ctx, db)
					var ws [2]*cesium.Writer
					for i := range ws {
						ws[i] = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
							Channels: []cesium.ChannelKey{idx, data},
							Clock:    idx,
							Start:    telem.SecondTS,
						}))
					}
					var (
						wrote    = make([]leaveSample, 0, n)
						last     [2]int
						promised int
						stamp    telem.TimeStamp
					)
					for i, s := range steps {
						desc := fmt.Sprintf("%v at step %d", steps, i)
						switch s.kind {
						case leaveNext, leaveAgain:
							if s.kind == leaveNext {
								stamp += telem.SecondTS
							}
							smp := leaveSample{
								stamp: stamp,
								value: int64(len(wrote) + 1),
							}
							_, _, err := ws[s.w].Write(ctx, frame(idx, data, smp), nil)
							Expect(err).ToNot(HaveOccurred(), desc)
							wrote = append(wrote, smp)
							last[s.w] = len(wrote)
						case leaveCommit:
							_, skipped, err := ws[s.w].Commit(ctx, nil)
							Expect(err).ToNot(HaveOccurred(), desc)
							Expect(skipped).To(BeFalse(), desc)
							promised = max(promised, last[s.w])
							held := readLeave(ctx, db, idx, data)
							Expect(len(held)).To(BeNumerically(">=", promised), desc)
							Expect(held).To(Equal(wrote[:len(held)]), desc)
						}
					}
					for _, w := range ws {
						Expect(w.Close(ctx)).To(Succeed(), fmt.Sprint(steps))
					}
					held := readLeave(ctx, db, idx, data)
					Expect(
						len(held),
					).To(BeNumerically(">=", promised), fmt.Sprint(steps))
					Expect(held).To(Equal(wrote[:len(held)]), fmt.Sprint(steps))
					outcomes = append(outcomes, outcome{idx, data, steps, held})
				}
				stopRun()
				Expect(db.Close(ctx)).To(Succeed())
				db = openDBOnFS(ctx, fs, opts...)
				stopRun = StartRun(db.Run)
				for _, o := range outcomes {
					Expect(readLeave(ctx, db, o.idx, o.data)).
						To(Equal(o.held), fmt.Sprint(o.steps))
				}
				stopRun()
				Expect(db.Close(ctx)).To(Succeed())
			}
		},
		Entry("in one file", 6, true),
		Entry(
			"when commits roll the file over and each write has a new stamp",
			6,
			false,
			cesium.WithFileSizeCap(8*telem.Byte),
		),
	)

	// A writer passes Write and Commit a skip of each channel that the other writer
	// controls. A write that skips the index lands nothing, and one that skips the data
	// channel lands only the stamp. A skip ends the claim of the writer on what it
	// wrote before, so a commit promises only what the writer wrote since its last
	// skip, and only when it skips nothing and the writer skipped nothing since its
	// last commit. A skip of the index holds back the data of the writer's last full
	// write. Once a commit stored the stamps of the held data, a commit of a writer
	// that controls the data channel commits the held data.
	DescribeTable(
		"Should refuse no call and keep each channel a prefix of what landed on it, for "+
			"lists of steps of two writers that take control from each other",
		func(ctx SpecContext, n, count, long int, opts ...cesium.Option) {
			db := open(ctx, opts...)
			r := rand.New(rand.NewPCG(1, uint64(n)))
			const (
				noData = iota
				dataPending
				dataHeld
			)
			for _, steps := range leaveControlSteps(n, count, long, r) {
				idx, data := channels(ctx, db)
				var ws [2]*cesium.Writer
				for i := range ws {
					ws[i] = MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
						Channels: []cesium.ChannelKey{idx, data},
						Clock:    idx,
						Start:    telem.SecondTS,
					}))
				}
				var (
					owner        [2]int
					stamps       = make([]int64, 0, len(steps))
					values       = make([]int64, 0, len(steps))
					pending      [2][2]int
					skippedSince [2]bool
					promised     [2]int
					dataHold     [2]int
					heldAt       [2][2]int
					writeSkipped [2]bool
					stamp, value int64
				)
				lacks := func(w int) func(cesium.ChannelKey) bool {
					return func(k cesium.ChannelKey) bool {
						return (k == idx && owner[0] != w) ||
							(k == data && owner[1] != w)
					}
				}
				check := func(desc string) {
					GinkgoHelper()
					held := readLeaveKey(ctx, db, idx)
					Expect(len(held)).To(BeNumerically(">=", promised[0]), desc)
					Expect(held).To(Equal(stamps[:len(held)]), desc)
					held = readLeaveKey(ctx, db, data)
					Expect(len(held)).To(BeNumerically(">=", promised[1]), desc)
					Expect(held).To(Equal(values[:len(held)]), desc)
				}
				for i, s := range steps {
					desc := fmt.Sprintf("%v at step %d", steps, i)
					full := owner[0] == s.w && owner[1] == s.w
					switch s.kind {
					case leaveNext:
						stamp, value = stamp+int64(telem.SecondTS), value+1
						_, _, err := ws[s.w].Write(ctx, frame(idx, data, leaveSample{
							stamp: telem.TimeStamp(stamp),
							value: value,
						}), lacks(s.w))
						Expect(err).ToNot(HaveOccurred(), desc)
						if owner[0] == s.w {
							stamps = append(stamps, stamp)
							if owner[1] == s.w {
								values = append(values, value)
							}
						}
						if full {
							pending[s.w] = [2]int{len(stamps), len(values)}
							skippedSince[s.w] = false
						} else {
							pending[s.w], skippedSince[s.w] = [2]int{}, true
						}
						writeSkipped[s.w] = !full
						switch {
						case full:
							dataHold[s.w], heldAt[s.w] = dataPending, pending[s.w]
						case owner[0] == s.w:
							dataHold[s.w] = noData
						case dataHold[s.w] == dataPending:
							dataHold[s.w] = dataHeld
						}
					case leaveCommit:
						stored := len(readLeaveKey(ctx, db, idx)) >= heldAt[s.w][0]
						_, skipped, err := ws[s.w].Commit(ctx, lacks(s.w))
						Expect(err).ToNot(HaveOccurred(), desc)
						if full {
							Expect(skipped).To(BeFalse(), desc)
							if !skippedSince[s.w] {
								promised[0] = max(promised[0], pending[s.w][0])
								promised[1] = max(promised[1], pending[s.w][1])
							}
						}
						switch {
						case writeSkipped[s.w]:
							writeSkipped[s.w] = false
						case dataHold[s.w] == dataHeld && stored && owner[1] == s.w:
							Expect(skipped).To(BeFalse(), desc)
							promised[1] = max(promised[1], heldAt[s.w][1])
							dataHold[s.w] = noData
						case dataHold[s.w] != noData && owner[0] != s.w &&
							(dataHold[s.w] == dataPending || !stored):
							dataHold[s.w] = dataHeld
						default:
							dataHold[s.w] = noData
						}
						pending[s.w], skippedSince[s.w] = [2]int{}, false
						check(desc)
					default:
						owner = leaveOwner(owner, s)
					}
				}
				for _, w := range ws {
					Expect(w.Close(ctx)).To(Succeed(), fmt.Sprint(steps))
				}
				check(fmt.Sprint(steps))
			}
		},
		Entry("in one file", 5, 3000, 12),
		Entry(
			"when commits roll the file over",
			5,
			3000,
			12,
			cesium.WithFileSizeCap(8*telem.Byte),
		),
	)
})
