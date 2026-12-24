// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"fmt"
	"math/rand/v2"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// Each value in these specs is the second of the source sample that it belongs to, so a
// value stored at another second has a wrong time. After a session that only streams
// writes the source, each write of the time_of writer fails and stores nothing. A
// session that stores its samples leaves a time for each of them, so a value that comes
// late still gets its own.
var _ = Describe("Check: the time of a value whose source changes its writer", func() {
	var (
		db                          *testDB
		data, other, third, derived cesium.ChannelKey
		pair, live, timed           *writer.Writer
	)
	// write writes second as the value of each of keys at that second, and returns
	// whether w has control of them all.
	write := func(w *writer.Writer, second int64, keys ...cesium.ChannelKey) bool {
		GinkgoHelper()
		chs := make(channel.Keys, len(keys))
		series := make([]telem.Series, len(keys))
		for i, k := range keys {
			chs[i], series[i] = channel.Key(k), telem.NewSeriesV(second)
		}
		return MustSucceed(w.Write(timedFrame(
			w, []telem.TimeStamp{telem.TimeStamp(second)}, chs, series...,
		)))
	}
	sendTimed := func(value int64) (bool, error) {
		return timed.Write(frame.NewUnary(
			channel.Key(derived), telem.NewSeriesV(value),
		))
	}
	writeTimed := func(values ...int64) {
		GinkgoHelper()
		for _, v := range values {
			Expect(sendTimed(v)).To(BeTrue(), "the value of %d s", v)
		}
	}
	// followTurn writes values, which follow a turn of a session with mode m.
	followTurn := func(m writer.Mode, values ...int64) {
		GinkgoHelper()
		if m == writer.ModePersistStream {
			writeTimed(values...)
			return
		}
		for _, v := range values {
			Expect(sendTimed(v)).Error().To(
				MatchError(cesium.ErrSamplesDropped), "the value of %d s", v,
			)
		}
	}
	open := func(
		ctx SpecContext,
		name string,
		auth control.Authority,
		change func(*writer.Config),
		keys ...cesium.ChannelKey,
	) *writer.Writer {
		GinkgoHelper()
		chs := make(channel.Keys, len(keys))
		for i, k := range keys {
			chs[i] = channel.Key(k)
		}
		cfg := controlConfig(name, auth, chs...)
		cfg.EnableAutoCommit = new(true)
		if change != nil {
			change(&cfg)
		}
		return MustSucceed(db.svc.Open(ctx, cfg))
	}
	mode := func(m writer.Mode) func(*writer.Config) {
		return func(cfg *writer.Config) { cfg.Mode = m }
	}
	openTimed := func(ctx SpecContext) {
		GinkgoHelper()
		timed = open(ctx, "timed", 200, func(cfg *writer.Config) {
			cfg.TimeOf = channel.Key(data)
		}, derived)
	}
	setAuthority := func(w *writer.Writer, auth control.Authority) {
		GinkgoHelper()
		Expect(w.SetAuthority(writer.Config{
			Authorities: []control.Authority{auth},
		})).To(Succeed())
	}
	// wrongTimes returns each stored value of derived that is not at its own second.
	wrongTimes := func(ctx SpecContext) []string {
		GinkgoHelper()
		values := db.values(ctx, telem.TimeRangeMax, derived)
		stamps := db.stamps(ctx, derived)
		Expect(stamps).To(HaveLen(len(values)))
		var wrong []string
		for i, v := range values {
			if at := int64(stamps[i] / telem.SecondTS); at != v {
				wrong = append(
					wrong,
					fmt.Sprintf("the value of %d s is at %d s", v, at),
				)
			}
		}
		return wrong
	}
	// expectTimes closes timed and expects it to store want, each value at its own
	// second. A close that dropped values says so.
	expectTimes := func(ctx SpecContext, dropped bool, want ...int64) {
		GinkgoHelper()
		err := timed.Close()
		Expect(wrongTimes(ctx)).To(BeEmpty(), "the close gave %v", err)
		Expect(db.values(ctx, telem.TimeRangeMax, derived)).To(Equal(want))
		if dropped {
			Expect(err).To(MatchError(cesium.ErrSamplesDropped))
		}
	}
	BeforeEach(func(ctx SpecContext) {
		db = openTestDB(ctx, fs.NewMem())
		data = db.createStored(ctx, telem.Int64T)
		other = db.createStored(ctx, telem.Int64T)
		third = db.createStored(ctx, telem.Int64T)
		derived = db.createStored(ctx, telem.Int64T)
	})

	DescribeTable(
		"Should not use the time of another channel while a second writer has the source",
		func(ctx SpecContext, m writer.Mode, want ...int64) {
			pair = DeferClose(open(ctx, "pair", 200, nil, data, other))
			Expect(write(pair, 10, data, other)).To(BeTrue())
			openTimed(ctx)
			writeTimed(10)
			live = DeferClose(open(ctx, "live", 250, mode(m), data))
			for _, second := range []int64{11, 13} {
				Expect(write(live, second, data)).To(BeTrue())
				followTurn(m, second)
				Expect(write(pair, second+1, data, other)).To(BeFalse())
			}
			expectTimes(ctx, false, want...)
		},
		Entry("that only streams", writer.ModeStreamOnly, int64(10)),
		Entry(
			"that stores", writer.ModePersistStream, int64(10), int64(11), int64(13),
		),
	)

	It("Should not give a waiting value the time of the other channel of a pair", func(
		ctx SpecContext,
	) {
		pair = DeferClose(open(ctx, "pair", 200, nil, data, other))
		Expect(write(pair, 10, data, other)).To(BeTrue())
		openTimed(ctx)
		writeTimed(10, 11)
		live = DeferClose(open(ctx, "live", 250, mode(writer.ModeStreamOnly), data))
		Expect(write(live, 11, data)).To(BeTrue())
		Expect(write(pair, 12, data, other)).To(BeFalse())
		expectTimes(ctx, true, 10)
		Expect(db.values(ctx, telem.TimeRangeMax, other)).To(Equal([]int64{10, 12}))
	})

	DescribeTable(
		"Should not store a late value at the next sample of the source",
		func(ctx SpecContext, m writer.Mode, want ...int64) {
			pair = DeferClose(open(ctx, "pair", 200, nil, data))
			Expect(write(pair, 10, data)).To(BeTrue())
			openTimed(ctx)
			writeTimed(10)
			live = open(ctx, "live", 250, mode(m), data)
			Expect(write(live, 11, data)).To(BeTrue())
			Expect(live.Close()).To(Succeed())
			Expect(write(pair, 12, data)).To(BeTrue())
			followTurn(m, 11, 12)
			expectTimes(ctx, false, want...)
		},
		Entry("after a writer that only streams", writer.ModeStreamOnly, int64(10)),
		Entry(
			"after a writer that stores",
			writer.ModePersistStream, int64(10), int64(11), int64(12),
		),
	)

	DescribeTable(
		"Should not store the value of a sample that the source streamed and lost",
		func(ctx SpecContext, early bool) {
			pair = open(ctx, "pair", 200, nil, data)
			Expect(write(pair, 10, data)).To(BeTrue())
			openTimed(ctx)
			writeTimed(10)
			Expect(pair.Close()).To(Succeed())
			pair = open(ctx, "pair", 200, func(cfg *writer.Config) {
				cfg.Start, cfg.EnableAutoCommit = 11*telem.SecondTS, new(false)
			}, data)
			Expect(write(pair, 11, data)).To(BeTrue())
			if early {
				writeTimed(11)
			}
			Expect(pair.Close()).To(Succeed())
			pair = DeferClose(open(ctx, "pair", 200, func(cfg *writer.Config) {
				cfg.Start = 12 * telem.SecondTS
			}, data))
			Expect(write(pair, 12, data)).To(BeTrue())
			Expect(db.values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{10, 12}))
			if !early {
				followTurn(writer.ModeStreamOnly, 11, 12)
			}
			expectTimes(ctx, early, 10)
		},
		Entry("when the value comes before the close", true),
		Entry("when the value comes after the next sample", false),
	)

	// The last session starts less than 1.5 steps after the last stored sample, so it
	// goes on in the domain of the first one.
	DescribeTable(
		"Should not give a waiting value the time of a session that goes on with the source",
		func(ctx SpecContext, name string, m writer.Mode, commit bool) {
			pair = open(ctx, "pair", 200, nil, data)
			for _, second := range []int64{10, 20, 30} {
				Expect(write(pair, second, data)).To(BeTrue())
			}
			openTimed(ctx)
			writeTimed(10, 20, 30, 40)
			Expect(pair.Close()).To(Succeed())
			live = open(ctx, name, 200, func(cfg *writer.Config) {
				cfg.Mode, cfg.EnableAutoCommit = m, new(commit)
				cfg.Start = 40 * telem.SecondTS
			}, data)
			Expect(write(live, 40, data)).To(BeTrue())
			Expect(live.Close()).To(Succeed())
			pair = DeferClose(open(ctx, "pair", 200, func(cfg *writer.Config) {
				cfg.Start = 44 * telem.SecondTS
			}, data))
			Expect(write(pair, 44, data)).To(BeTrue())
			Expect(db.values(ctx, telem.TimeRangeMax, data)).
				To(Equal([]int64{10, 20, 30, 44}))
			expectTimes(ctx, true, 10, 20, 30)
		},
		Entry(
			"after a session that lost its sample",
			"pair", writer.ModePersistStream, false,
		),
		Entry(
			"after another writer that only streams",
			"live", writer.ModeStreamOnly, true,
		),
	)

	DescribeTable(
		"Should keep the times while control moves back and forth",
		func(ctx SpecContext, m writer.Mode, want ...int64) {
			pair = DeferClose(open(ctx, "pair", 200, nil, data))
			Expect(write(pair, 10, data)).To(BeTrue())
			openTimed(ctx)
			writeTimed(10)
			live = DeferClose(open(ctx, "live", 100, mode(m), data))
			for second := int64(11); second < 15; second += 2 {
				setAuthority(live, 250)
				Expect(write(live, second, data)).To(BeTrue())
				followTurn(m, second)
				setAuthority(live, 100)
				Expect(write(pair, second+1, data)).To(BeTrue())
				followTurn(m, second+1)
			}
			expectTimes(ctx, false, want...)
		},
		Entry("with a writer that only streams", writer.ModeStreamOnly, int64(10)),
		Entry(
			"with a writer that stores", writer.ModePersistStream,
			int64(10), int64(11), int64(12), int64(13), int64(14),
		),
	)

	DescribeTable(
		"Should not use the time of a later sample after a restart of the source",
		func(ctx SpecContext, m writer.Mode, before bool, want ...int64) {
			pair = open(ctx, "pair", 200, nil, data)
			for second := int64(10); second < 13; second++ {
				Expect(write(pair, second, data)).To(BeTrue())
			}
			openTimed(ctx)
			writeTimed(10, 11, 12)
			if before {
				live = open(ctx, "live", 250, mode(m), data)
			}
			Expect(pair.Close()).To(Succeed())
			if !before {
				live = open(ctx, "live", 250, func(cfg *writer.Config) {
					cfg.Mode, cfg.Start = m, 13*telem.SecondTS
				}, data)
			}
			Expect(write(live, 13, data)).To(BeTrue())
			followTurn(m, 13)
			Expect(live.Close()).To(Succeed())
			pair = DeferClose(open(ctx, "pair", 200, func(cfg *writer.Config) {
				cfg.Start = 14 * telem.SecondTS
			}, data))
			Expect(write(pair, 14, data)).To(BeTrue())
			followTurn(m, 14)
			expectTimes(ctx, false, want...)
		},
		Entry(
			"the other only streams, open before",
			writer.ModeStreamOnly, true, int64(10), int64(11), int64(12),
		),
		Entry(
			"the other only streams, open after",
			writer.ModeStreamOnly, false, int64(10), int64(11), int64(12),
		),
		Entry(
			"the other stores, open before", writer.ModePersistStream, true,
			int64(10), int64(11), int64(12), int64(13), int64(14),
		),
		Entry(
			"the other stores, open after", writer.ModePersistStream, false,
			int64(10), int64(11), int64(12), int64(13), int64(14),
		),
	)

	It("Should drop no value of a group whose channels no other writer takes", func(
		ctx SpecContext,
	) {
		pair = DeferClose(open(ctx, "pair", 200, func(cfg *writer.Config) {
			cfg.TimeGroups = []channel.Keys{
				{channel.Key(data), channel.Key(other)}, {channel.Key(third)},
			}
		}, data, other, third))
		Expect(write(pair, 10, data, other, third)).To(BeTrue())
		openTimed(ctx)
		writeTimed(10, 11, 13)
		Expect(write(pair, 11, data, other, third)).To(BeTrue())
		live = open(ctx, "live", 250, mode(writer.ModeStreamOnly), third)
		Expect(write(live, 12, third)).To(BeTrue())
		Expect(live.Close()).To(Succeed())
		Expect(write(pair, 13, data, other, third)).To(BeTrue())
		Expect(timed.Close()).To(Succeed())
		Expect(db.values(ctx, telem.TimeRangeMax, derived)).
			To(Equal([]int64{10, 11, 13}))
		Expect(wrongTimes(ctx)).To(BeEmpty())
	})

	It("Should end the turn while a third writer stores the other channel", func(
		ctx SpecContext,
	) {
		pair = DeferClose(open(ctx, "pair", 200, nil, data, other))
		Expect(write(pair, 10, data, other)).To(BeTrue())
		openTimed(ctx)
		writeTimed(10)
		holder := DeferClose(open(ctx, "holder", 250, nil, other))
		Expect(write(holder, 11, other)).To(BeTrue())
		live = open(ctx, "live", 250, mode(writer.ModeStreamOnly), data)
		Expect(write(live, 12, data)).To(BeTrue())
		followTurn(writer.ModeStreamOnly, 12)
		Expect(live.Close()).To(Succeed())
		Expect(write(pair, 13, data, other)).To(BeFalse())
		followTurn(writer.ModeStreamOnly, 13)
		expectTimes(ctx, false, 10)
		Expect(db.values(ctx, telem.TimeRangeMax, data)).To(Equal([]int64{10, 13}))
		Expect(db.values(ctx, telem.TimeRangeMax, other)).To(Equal([]int64{10, 11}))
	})

	// The writers of the source take turns in a random order. The time_of writer writes
	// one value for each sample of the source, in order, at once or some samples late.
	DescribeTable("Should store each value at its own time in random turns", func(
		ctx SpecContext, m writer.Mode, keep bool,
	) {
		faults := map[string]int{}
		var first string
		for trial := range uint64(150) {
			rng := rand.New(rand.NewPCG(trial, 7))
			db = openTestDB(ctx, fs.NewMem())
			data = db.createStored(ctx, telem.Int64T)
			other = db.createStored(ctx, telem.Int64T)
			derived = db.createStored(ctx, telem.Int64T)
			keys := []cesium.ChannelKey{data}
			if keep {
				keys = append(keys, other)
			}
			pair = open(ctx, "pair", 200, nil, keys...)
			Expect(write(pair, 10, keys...)).To(BeTrue())
			openTimed(ctx)
			writeTimed(10)
			live = open(ctx, "live", 100, mode(m), data)
			steps := []string{"10 pair"}
			inData, inOther := []int64{10}, []int64{10}
			count := 1
			var late []int64
			var turned, high bool
			var refusal error
			for second := int64(11); second < 31; second++ {
				if rng.IntN(3) == 0 {
					high = !high
					setAuthority(live, map[bool]control.Authority{
						true: 250, false: 100,
					}[high])
				}
				var name string
				var got bool
				if rng.IntN(2) == 0 {
					name, got = "live", write(live, second, data)
				} else {
					name, got = "pair", write(pair, second, keys...)
				}
				Expect(got).To(Equal(high == (name == "live")))
				if !got {
					name += " refused"
				}
				steps = append(steps, fmt.Sprintf("%d %s", second, name))
				if got {
					late = append(late, second)
					turned = turned || name == "live" && m == writer.ModeStreamOnly
				}
				for refusal == nil && len(late) > 0 && rng.IntN(3) > 0 {
					if _, refusal = sendTimed(late[0]); refusal == nil {
						Expect(turned).To(
							BeFalse(), "%d s taken after %v", late[0], steps,
						)
						count++
					}
					late = late[1:]
				}
				if got && (name == "pair" || m == writer.ModePersistStream) {
					inData = append(inData, second)
				}
				if strings.HasPrefix(name, "pair") {
					inOther = append(inOther, second)
				}
			}
			err := timed.Close()
			Expect(live.Close()).To(Succeed())
			Expect(pair.Close()).To(Succeed())
			Expect(db.values(ctx, telem.TimeRangeMax, data)).To(Equal(inData))
			if keep {
				Expect(db.values(ctx, telem.TimeRangeMax, other)).To(Equal(inOther))
			}
			stored := len(db.values(ctx, telem.TimeRangeMax, derived))
			wrong := wrongTimes(ctx)
			var fault string
			switch {
			case refusal != nil && !turned:
				fault = "a refusal with no turn"
			case refusal != nil && !errors.Is(refusal, cesium.ErrSamplesDropped):
				fault = "a refusal with another error"
			case stored < count:
				fault = "a drop of a value whose sample is stored"
			case len(wrong) > 0 && err == nil:
				fault = "a wrong time with no error"
			case len(wrong) > 0:
				fault = "a wrong time"
			case refusal == nil && err != nil:
				fault = "an error with no drop"
			default:
				continue
			}
			faults[fault]++
			if first == "" {
				first = fmt.Sprintf(
					"trial %d: %s; %s; stored %d of %d; refusal %v; close %v",
					trial, strings.Join(steps, ", "), strings.Join(wrong, ", "),
					stored, count, refusal, err,
				)
			}
		}
		Expect(faults).To(BeEmpty(), first)
	},
		Entry("one channel, a writer that only streams", writer.ModeStreamOnly, false),
		Entry("one channel, a writer that stores", writer.ModePersistStream, false),
		Entry("two channels, a writer that only streams", writer.ModeStreamOnly, true),
		Entry("two channels, a writer that stores", writer.ModePersistStream, true),
	)
})
