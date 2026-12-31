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
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	lateClock cesium.ChannelKey = 1
	lateData  cesium.ChannelKey = 2
	lateOther cesium.ChannelKey = 3
)

// lateGate is an executor that holds each step of a DB while it is shut.
type lateGate struct {
	mu   sync.Mutex
	shut chan struct{}
}

func (g *lateGate) run(f func()) {
	g.mu.Lock()
	shut := g.shut
	g.mu.Unlock()
	go func() {
		if shut != nil {
			<-shut
		}
		f()
	}()
}

// hold shuts g, and returns a function that opens it again and can be called twice.
func (g *lateGate) hold() (release func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	shut := make(chan struct{})
	g.shut = shut
	return sync.OnceFunc(func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.shut = nil
		close(shut)
	})
}

// lateSpan returns the time range of the ten samples from start.
func lateSpan(start int) telem.TimeRange {
	first := telem.TimeStamp(start) * telem.SecondTS
	return telem.TimeRange{Start: first, End: first + 9*telem.SecondTS + 1}
}

// lateWriter opens a bounded writer of keys at start and writes ten samples to each.
// The clock gets a stamp for each second.
func lateWriter(
	ctx context.Context,
	db *cesium.DB,
	start int,
	keys ...cesium.ChannelKey,
) *cesium.Writer {
	GinkgoHelper()
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    lateClock,
		Start:    lateSpan(start).Start,
		Bounded:  true,
		Types: testutil.Types(
			testutil.Channel{Key: lateClock, IsIndex: true, DataType: telem.TimestampT},
			testutil.Channel{Key: lateData, Index: lateClock, DataType: telem.Float64T},
			testutil.Channel{
				Key:      lateOther,
				Index:    lateClock,
				DataType: telem.Float64T,
			},
		),
	}))
	series := make([]telem.Series, len(keys))
	for i, key := range keys {
		if key != lateClock {
			series[i] = telem.NewSeries(make([]float64, 10))
			continue
		}
		stamps := make([]telem.TimeStamp, 10)
		for j := range stamps {
			stamps[j] = telem.TimeStamp(start+j) * telem.SecondTS
		}
		series[i] = telem.NewSeries(stamps)
	}
	MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, series), nil))
	return w
}

var _ = Describe("Check: the history change of a commit before newer samples", func() {
	DescribeTable("Should come only for the channel whose newer sample the state took "+
		"first",
		func(ctx SpecContext, held, laterFirst bool) {
			gate := &lateGate{}
			db := DeferCloseContext(MustSucceed(cesium.Open(
				ctx,
				"",
				cesium.WithFS(xfs.NewMem()),
				cesium.WithExecutor(gate.run),
			)))
			StartRun(db.Run)
			for _, start := range []int{100, 200} {
				w := lateWriter(ctx, db, start, lateClock)
				MustSucceed2(w.Commit(ctx, nil))
				Expect(w.Close(ctx)).To(Succeed())
			}
			earlier := DeferCloseContext(lateWriter(ctx, db, 100, lateData, lateOther))
			later := DeferCloseContext(lateWriter(ctx, db, 200, lateData))

			var (
				mu      sync.Mutex
				changes = []cesium.HistoryChange{}
			)
			DeferCleanup(db.OnHistoryChange(
				func(_ context.Context, c cesium.HistoryChange) {
					mu.Lock()
					defer mu.Unlock()
					changes = append(changes, c)
				},
			))
			first, second := earlier, later
			if laterFirst {
				first, second = later, earlier
			}
			if held {
				// Each commit waits for the state, in this order, before the state
				// takes any of them.
				release := gate.hold()
				defer release()
				commit := func(w *cesium.Writer) (wait func() error) {
					return GoRun(ctx, func(context.Context) error {
						_, _, err := w.Commit(ctx, nil)
						return err
					})
				}
				waitFirst, waitSecond := commit(first), commit(second)
				release()
				Expect(waitFirst()).To(Succeed())
				Expect(waitSecond()).To(Succeed())
			} else {
				MustSucceed2(first.Commit(ctx, nil))
				MustSucceed2(second.Commit(ctx, nil))
			}

			want := []cesium.HistoryChange{}
			if laterFirst {
				want = append(want, cesium.HistoryChange{
					Key: lateData, TimeRange: lateSpan(100),
					Kind: cesium.HistoryAdded,
				})
			}
			mu.Lock()
			defer mu.Unlock()
			Expect(changes).To(Equal(want))
		},
		Entry("when the earlier commit ends first",
			SpecTimeout(time.Minute), false, false),
		Entry("when the later commit ends first",
			SpecTimeout(time.Minute), false, true),
		Entry("when both wait, the earlier one first",
			SpecTimeout(time.Minute), true, false),
		Entry("when both wait, the later one first",
			SpecTimeout(time.Minute), true, true),
	)
})
