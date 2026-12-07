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
// writes one again at the last stamp, or commits.
type leaveStep struct {
	w    int
	kind int
}

const (
	leaveNext = iota
	leaveAgain
	leaveCommit
)

func (s leaveStep) String() string {
	return fmt.Sprintf("w%d:%s", s.w, []string{"next", "again", "commit"}[s.kind])
}

// leaveSteps returns every list of n steps of two writers in which writer 0 calls
// first and no writer writes again before a write. Only lists with again hold a write
// again at the last stamp.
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

// readLeave returns the samples that db holds for the index idx and its data channel.
func readLeave(
	ctx context.Context,
	db *cesium.DB,
	idx, data cesium.ChannelKey,
) []leaveSample {
	GinkgoHelper()
	fr := MustSucceed(db.Read(ctx, telem.TimeRangeMax, idx, data))
	var (
		stamps []telem.TimeStamp
		values []int64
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
	BeforeEach(func() { fs = xfs.NewMem() })
	open := func(ctx SpecContext, opts ...cesium.Option) *cesium.DB {
		GinkgoHelper()
		return DeferClose(openDBOnFS(ctx, fs, opts...))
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
			db := open(ctx, opts...)
			type outcome struct {
				idx, data cesium.ChannelKey
				steps     []leaveStep
				held      []leaveSample
			}
			var outcomes []outcome
			for _, steps := range leaveSteps(n, again) {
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
						smp := leaveSample{stamp: stamp, value: int64(len(wrote) + 1)}
						_, _, err := ws[s.w].Write(ctx, frame(idx, data, smp), nil)
						Expect(err).To(Succeed(), desc)
						wrote = append(wrote, smp)
						last[s.w] = len(wrote)
					case leaveCommit:
						_, skipped, err := ws[s.w].Commit(ctx, nil)
						Expect(err).To(Succeed(), desc)
						Expect(skipped).To(BeFalse(), desc)
						promised = max(promised, last[s.w])
						held := readLeave(ctx, db, idx, data)
						Expect(len(held)).To(BeNumerically(">=", promised), desc)
						Expect(held).To(Equal(wrote[:len(held)]), desc)
					}
				}
				for _, w := range ws {
					Expect(w.Close()).To(Succeed(), fmt.Sprint(steps))
				}
				held := readLeave(ctx, db, idx, data)
				Expect(len(held)).To(BeNumerically(">=", promised), fmt.Sprint(steps))
				Expect(held).To(Equal(wrote[:len(held)]), fmt.Sprint(steps))
				outcomes = append(outcomes, outcome{idx, data, steps, held})
			}
			Expect(db.Close()).To(Succeed())
			db = open(ctx, opts...)
			for _, o := range outcomes {
				Expect(readLeave(ctx, db, o.idx, o.data)).
					To(Equal(o.held), fmt.Sprint(o.steps))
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
})
