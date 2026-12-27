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
	"context"
	"slices"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Channels that sessions take from each other", func() {
	const low, high = control.Authority(10), control.Authority(200)
	var s *storeSpec
	BeforeEach(func(ctx SpecContext) { s = newStoreSpec(ctx) })
	// create creates n channels, in rising order of key.
	create := func(ctx context.Context, n int) channel.Keys {
		GinkgoHelper()
		keys := make(channel.Keys, n)
		for i := range keys {
			keys[i] = channel.Key(GenerateChannelKey())
			Expect(s.db.CreateChannel(ctx, storedChannel(keys[i]))).To(Succeed())
		}
		return keys
	}
	// open opens the session of cfg, which commits each write and syncs only when it
	// closes.
	open := func(ctx context.Context, cfg writer.Config) *writer.Writer {
		GinkgoHelper()
		cfg.Start = telem.SecondTS
		return s.open(ctx, autoCommits(cfg, telem.Hour))
	}
	grouped := func(cfg writer.Config) writer.Config {
		cfg.TimeGroups = []channel.Keys{cfg.Keys}
		return cfg
	}
	lead := func(w *writer.Writer, auth control.Authority, key channel.Key) {
		GinkgoHelper()
		Expect(w.SetAuthority(writer.Config{
			Keys:        channel.Keys{key},
			Authorities: []control.Authority{auth},
		})).To(Succeed())
	}
	upTo := func(n int) []telem.TimeStamp {
		return lo.RangeFrom(telem.TimeStamp(1), n)
	}
	// expectIn expects ts to hold a sample of key at each of seconds, and no other.
	expectIn := func(
		ctx context.Context,
		ts *cesium.DB,
		key channel.Key,
		seconds []telem.TimeStamp,
	) {
		GinkgoHelper()
		k := cesium.ChannelKey(key)
		Expect(storedValues(ctx, ts, telem.TimeRangeMax, k)).To(Equal(
			lo.Map(seconds, func(t telem.TimeStamp, _ int) int64 { return int64(t) }),
		))
		Expect(storedTimes(ctx, ts, k)).To(Equal(
			lo.Map(seconds, func(t telem.TimeStamp, _ int) telem.TimeStamp {
				return t * telem.SecondTS
			}),
		))
	}
	// expectStored expects the same of the store, and of a restart after a crash.
	expectStored := func(
		ctx context.Context,
		seconds []telem.TimeStamp,
		keys ...channel.Key,
	) {
		GinkgoHelper()
		for _, key := range keys {
			expectIn(ctx, s.db.DB, key, seconds)
		}
		s.afterCrash(ctx, func(ts *cesium.DB) {
			for _, key := range keys {
				expectIn(ctx, ts, key, seconds)
			}
		})
	}

	DescribeTable(
		"Should keep every sample when three sessions, each with a channel of its own, "+
			"take a shared one in turn",
		func(ctx SpecContext, at int, group bool) {
			own := create(ctx, 4)
			shared := own[at]
			own = slices.Delete(own, at, at+1)
			ws := make([]*writer.Writer, 3)
			for i, name := range []string{"first", "second", "third"} {
				cfg := controlConfig(name, low, own[i], shared)
				if group {
					cfg = grouped(cfg)
				}
				ws[i] = open(ctx, cfg)
			}
			var (
				second telem.TimeStamp
				want   []telem.TimeStamp
				wants  = make([][]telem.TimeStamp, 3)
			)
			for round := range 9 {
				leader := round * 2 % 3
				lead(ws[leader], high, shared)
				for i, w := range ws {
					second++
					wants[i] = append(wants[i], second)
					if i == leader {
						want = append(want, second)
					}
					keys := channel.Keys{own[i], shared}
					Expect(
						w.Write(clockedFrame(w, keys, second)),
					).To(Equal(i == leader))
				}
				lead(ws[leader], low, shared)
			}
			expectIn(ctx, s.db.DB, shared, want)
			for _, w := range ws {
				Expect(w.Close()).To(Succeed())
			}
			expectStored(ctx, want, shared)
			for i, key := range own {
				expectStored(ctx, wants[i], key)
			}
		},
		Entry("whose key is the first", 0, false),
		Entry("whose key is between the others", 2, false),
		Entry("whose key is the last", 3, false),
		Entry("whose key is the first of each time group", 0, true),
		Entry("whose key is the last of each time group", 3, true),
	)

	DescribeTable(
		"Should keep every sample, and hold no write back, when two sessions take a "+
			"channel from each other at the same time",
		func(ctx SpecContext, group, partial bool) {
			keys := create(ctx, 2)
			ws := make([]*writer.Writer, 2)
			for i, name := range []string{"first", "second"} {
				// The groups have different first channels.
				cfg := controlConfig(name, low, keys[i], keys[1-i])
				if group {
					cfg = grouped(cfg)
				}
				ws[i] = open(ctx, cfg)
			}
			type answer struct {
				authorized bool
				err        error
			}
			const rounds = 200
			for round := 1; round <= rounds; round++ {
				for i, w := range ws {
					lead(w, low, keys[(round+i+1)%2])
				}
				for i, w := range ws {
					lead(w, high, keys[(round+i)%2])
				}
				answers := make(chan answer, len(ws))
				for i, w := range ws {
					written := keys
					if partial {
						written = channel.Keys{keys[(round+i)%2]}
					}
					fr := clockedFrame(w, written, telem.TimeStamp(round))
					go func() {
						authorized, err := w.Write(fr)
						answers <- answer{authorized: authorized, err: err}
					}()
				}
				// A frame with the channel that the other session leads is not
				// authorized.
				for range ws {
					Eventually(answers).WithTimeout(10*time.Second).Should(
						Receive(Equal(answer{authorized: partial})), "round %d", round,
					)
				}
			}
			for _, w := range ws {
				Expect(w.Close()).To(Succeed())
			}
			expectStored(ctx, upTo(rounds), keys...)
		},
		Entry("with both channels in each frame", false, false),
		Entry("with both channels, one time group, in each frame", true, false),
		Entry(
			"with only the channel that the session leads in each frame",
			false,
			true,
		),
	)

	DescribeTable(
		"Should make the samples of a writer durable at its close when its source takes "+
			"its time from a channel that moved",
		func(ctx SpecContext, back bool) {
			keys := create(ctx, 5)
			k, source, root := keys[0], keys[1], keys[2]
			// The groups that write the root have different first channels.
			first := open(ctx, controlConfig("first", low, root, keys[3]))
			second := open(ctx, controlConfig("second", low, keys[4], root))
			var (
				middle *writer.Writer
				now    int
			)
			turn := func(w *writer.Writer, other channel.Key) {
				GinkgoHelper()
				lead(w, high, root)
				for range 2 {
					now++
					t := telem.TimeStamp(now)
					Expect(w.Write(clockedFrame(w, channel.Keys{root, other}, t))).
						To(BeTrue())
					if middle == nil {
						middle = open(
							ctx,
							timeOf(controlConfig("middle", low, source), root),
						)
					}
					Expect(middle.Write(clockedFrame(middle, channel.Keys{source}, t))).
						To(BeTrue())
				}
				lead(w, low, root)
			}
			turn(first, keys[3])
			turn(second, keys[4])
			if back {
				turn(first, keys[3])
			}
			last := open(ctx, timeOf(controlConfig("last", low, k), source))
			Expect(last.Write(clockedFrame(last, channel.Keys{k}, upTo(now)...))).
				To(BeTrue())
			// No other session syncs, so the close alone makes the samples durable.
			Expect(last.Close()).To(Succeed())
			expectStored(ctx, upTo(now), k)
			for _, w := range []*writer.Writer{middle, second, first} {
				Expect(w.Close()).To(Succeed())
			}
			expectStored(ctx, upTo(now), root, source, k)
		},
		Entry("to another session", false),
		Entry("to another session and back", true),
	)

	It(
		"Should make the samples of a chain of sources durable when their writers close "+
			"at the same time",
		func(ctx SpecContext) {
			for range 30 {
				keys := create(ctx, 3)
				ws := make([]*writer.Writer, 3)
				for i, name := range []string{"root", "middle", "last"} {
					cfg := controlConfig(name, low, keys[i])
					if i > 0 {
						cfg = timeOf(cfg, keys[i-1])
					}
					ws[i] = open(ctx, cfg)
					Expect(ws[i].Write(clockedFrame(ws[i], keys[i:i+1], upTo(2)...))).
						To(BeTrue())
				}
				closed := make(chan error, len(ws))
				for _, w := range ws {
					go func() { closed <- w.Close() }()
				}
				for range ws {
					Eventually(
						closed,
					).WithTimeout(10 * time.Second).
						Should(Receive(Succeed()))
				}
				expectStored(ctx, upTo(2), keys...)
			}
		},
	)
})
