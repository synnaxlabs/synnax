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
	"fmt"
	"math/rand/v2"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// takeoverCrash is a DB on a disk that can crash, with two channels on it. Each sample
// is its second.
type takeoverCrash struct {
	disk  *fault.FS
	lease clockLease
	db    *cesium.DB
	keys  []cesium.ChannelKey
	// next is the second of the next sample.
	next int64
	// written holds the committed samples of each channel, and open each writer that
	// has not closed.
	written map[cesium.ChannelKey][]int64
	open    []*cesium.Writer
}

func newTakeoverCrash(ctx SpecContext) *takeoverCrash {
	GinkgoHelper()
	c := &takeoverCrash{
		disk:    MustSucceed(fault.New(fault.Config{})),
		keys:    []cesium.ChannelKey{GenerateChannelKey(), GenerateChannelKey()},
		next:    10,
		written: make(map[cesium.ChannelKey][]int64),
	}
	c.db = mustOpenDBOnFS(
		ctx,
		c.disk,
		cesium.WithRandom(rand.NewPCG(1, 2)),
		cesium.WithClockKeys(c.lease.take),
	)
	c.db.SetRecordedClocks(nil)
	return c
}

// writer opens a writer of keys from the next sample, on a clock that the DB picks.
func (c *takeoverCrash) writer(
	ctx SpecContext,
	keys ...cesium.ChannelKey,
) *cesium.Writer {
	GinkgoHelper()
	w := MustSucceed(c.db.OpenWriter(ctx, cesium.WriterConfig{
		Groups:     []cesium.Group{{Keys: keys}},
		Start:      telem.TimeStamp(c.next) * telem.SecondTS,
		Inheriting: true,
		Types: map[cesium.ChannelKey]telem.DataType{
			c.keys[0]: telem.Int64T,
			c.keys[1]: telem.Int64T,
		},
	}))
	c.open = append(c.open, w)
	return w
}

// write writes two samples of keys to w.
func (c *takeoverCrash) write(
	ctx SpecContext,
	w *cesium.Writer,
	keys ...cesium.ChannelKey,
) {
	GinkgoHelper()
	for range 2 {
		series := make([]telem.Series, 0, len(keys)+1)
		series = append(series, telem.NewSeriesSecondsTSV(telem.TimeStamp(c.next)))
		for _, key := range keys {
			series = append(series, telem.NewSeriesV(c.next))
			c.written[key] = append(c.written[key], c.next)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(
			slices.Concat([]cesium.ChannelKey{w.Clocks()[0]}, keys), series,
		), nil))
		c.next++
	}
}

func (c *takeoverCrash) close(ctx SpecContext, w *cesium.Writer) {
	GinkgoHelper()
	Expect(w.Close(ctx)).To(Succeed())
	c.open = slices.DeleteFunc(c.open, func(o *cesium.Writer) bool { return o == w })
}

// readSeconds returns the samples of key in db, after it checks that each one alone is
// at its second.
func readSeconds(
	ctx SpecContext,
	db *cesium.DB,
	key cesium.ChannelKey,
	about string,
) []int64 {
	GinkgoHelper()
	read := func(tr telem.TimeRange) []int64 {
		GinkgoHelper()
		series := MustSucceed(db.Read(ctx, tr, key)).Get(key)
		got := make([]int64, 0, series.Len())
		for _, s := range series.Series {
			got = append(got, s.Unmarshal[int64]()...)
		}
		return got
	}
	all := read(telem.TimeRangeMax)
	for _, s := range all {
		at := (telem.TimeStamp(s) * telem.SecondTS).SpanRange(telem.Second)
		Expect(read(at)).To(Equal([]int64{s}), about)
	}
	return all
}

var _ = Describe("Crash images after a takeover between open writers", func() {
	// crashes holds the image of only the durable state, and images that keep a random
	// part of the rest.
	crashes := make([]fault.CrashConfig, 1, 17)
	for k := range uint64(8) {
		for _, ordered := range []bool{false, true} {
			crashes = append(crashes, fault.CrashConfig{
				RunKey:            k,
				DataSurvivalRate:  0.5,
				TornRate:          0.5,
				EntrySurvivalRate: 0.5,
				EntriesOrdered:    ordered,
			})
		}
	}
	// durable returns the count of samples of each channel that the steps before it
	// made durable.
	durable := func(c *takeoverCrash) [2]int {
		return [2]int{len(c.written[c.keys[0]]), len(c.written[c.keys[1]])}
	}
	// steps goes on after the takeover of moved from from by to, and returns what is
	// durable at its end.
	type steps func(
		ctx SpecContext,
		c *takeoverCrash,
		from, to *cesium.Writer,
		moved []cesium.ChannelKey,
	) [2]int
	all := []TableEntry{
		Entry("right after the takeover", steps(func(
			_ SpecContext, c *takeoverCrash, _, _ *cesium.Writer, _ []cesium.ChannelKey,
		) [2]int {
			return durable(c)
		})),
		Entry("after a commit of the next writer that no sync covers", steps(func(
			ctx SpecContext,
			c *takeoverCrash,
			_, to *cesium.Writer,
			moved []cesium.ChannelKey,
		) [2]int {
			kept := durable(c)
			c.write(ctx, to, moved...)
			mustCommit(ctx, to)
			return kept
		})),
		Entry("after a sync of the next writer, with the old writer open", steps(func(
			ctx SpecContext,
			c *takeoverCrash,
			_, to *cesium.Writer,
			moved []cesium.ChannelKey,
		) [2]int {
			c.write(ctx, to, moved...)
			mustCommit(ctx, to)
			Expect(to.Sync(ctx)).To(Succeed())
			return durable(c)
		})),
		Entry("after a sync of the next writer, with the old writer closed", steps(func(
			ctx SpecContext,
			c *takeoverCrash,
			from, to *cesium.Writer,
			moved []cesium.ChannelKey,
		) [2]int {
			c.close(ctx, from)
			c.write(ctx, to, moved...)
			mustCommit(ctx, to)
			Expect(to.Sync(ctx)).To(Succeed())
			return durable(c)
		})),
		Entry("after a close of the next writer, with the old writer open", steps(func(
			ctx SpecContext,
			c *takeoverCrash,
			_, to *cesium.Writer,
			moved []cesium.ChannelKey,
		) [2]int {
			c.write(ctx, to, moved...)
			mustCommit(ctx, to)
			c.close(ctx, to)
			return durable(c)
		})),
		Entry("after a close of both writers, of which the next wrote nothing", steps(
			func(
				ctx SpecContext,
				c *takeoverCrash,
				from, to *cesium.Writer,
				_ []cesium.ChannelKey,
			) [2]int {
				c.close(ctx, from)
				c.close(ctx, to)
				return durable(c)
			},
		)),
		Entry("after a second takeover by a third writer", steps(func(
			ctx SpecContext,
			c *takeoverCrash,
			_, to *cesium.Writer,
			moved []cesium.ChannelKey,
		) [2]int {
			c.write(ctx, to, moved...)
			third := c.writer(ctx, moved...)
			Expect(c.db.Takeover(ctx, to, third, moved...)).To(Succeed())
			kept := durable(c)
			c.write(ctx, third, moved...)
			mustCommit(ctx, third)
			return kept
		})),
		Entry("after a takeover back by the old writer", steps(func(
			ctx SpecContext,
			c *takeoverCrash,
			from, to *cesium.Writer,
			moved []cesium.ChannelKey,
		) [2]int {
			c.write(ctx, to, moved...)
			Expect(c.db.Takeover(ctx, to, from, moved...)).To(Succeed())
			c.write(ctx, from, c.keys...)
			mustCommit(ctx, from)
			Expect(from.Sync(ctx)).To(Succeed())
			return durable(c)
		})),
	}
	for _, moves := range []struct {
		name string
		n    int
	}{{name: "one of two channels", n: 1}, {name: "both channels", n: 2}} {
		DescribeTable(
			"Should keep each durable sample at its stamp once, for "+moves.name,
			func(ctx SpecContext, run steps) {
				c := newTakeoverCrash(ctx)
				moved := c.keys[:moves.n]
				from := c.writer(ctx, c.keys...)
				c.write(ctx, from, c.keys...)
				mustCommit(ctx, from)
				Expect(from.Sync(ctx)).To(Succeed())
				c.write(ctx, from, c.keys...)
				mustCommit(ctx, from)
				// The takeover commits these.
				c.write(ctx, from, c.keys...)
				to := c.writer(ctx, moved...)
				Expect(c.db.Takeover(ctx, from, to, moved...)).To(Succeed())
				kept := run(ctx, c, from, to, moved)
				for _, cfg := range crashes {
					about := fmt.Sprintf("crash %+v", cfg)
					img := openDBOnFS(
						ctx,
						MustSucceed(c.disk.Crash(cfg)),
						cesium.WithRandom(rand.NewPCG(1, 2)),
						cesium.WithClockKeys(c.lease.take),
					)
					img.SetRecordedClocks(nil)
					stop := GoRun(ctx, img.Run)
					for i, key := range c.keys {
						got := readSeconds(ctx, img, key, about)
						Expect(len(got)).To(BeNumerically(">=", kept[i]), about)
						Expect(got).To(Equal(c.written[key][:len(got)]), about)
					}
					Expect(stop()).To(Succeed())
					Expect(img.Close(ctx)).To(Succeed())
				}
				for len(c.open) > 0 {
					c.close(ctx, c.open[len(c.open)-1])
				}
			},
			all,
		)
	}
})
