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
	"math/rand/v2"
	"slices"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: takeovers of channels with no index", func() {
	const low, high = control.Authority(10), control.Authority(200)
	var (
		fsys      fs.FS
		db        *testDB
		clockKeys atomic.Uint32
	)
	BeforeEach(func(ctx SpecContext) {
		fsys = fs.NewMem()
		db = openTestDB(ctx, fsys, true, cesium.WithClockKeys(
			func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
				keys := make([]cesium.ChannelKey, n)
				for i := range keys {
					keys[i] = uint32(channel.NewKey(
						1,
						channel.LocalKey(1_000_000+clockKeys.Add(1)),
					))
				}
				return keys, nil
			},
		))
		db.SetRecordedClocks(nil)
	})
	// data creates n channels with no index, in rising order of key.
	data := func(ctx SpecContext, n int) channel.Keys {
		GinkgoHelper()
		keys := make(channel.Keys, n)
		for i := range keys {
			key := GenerateChannelKey()
			Expect(db.CreateChannel(ctx, cesiumtestutil.Channel{
				Key:      key,
				DataType: telem.Int64T,
			})).To(Succeed())
			keys[i] = channel.Key(key)
		}
		return keys
	}
	// open opens the session name, which commits each write and never syncs on its own.
	open := func(ctx SpecContext, name string, cfg writer.Config) *writer.Writer {
		GinkgoHelper()
		cfg.ControlSubject = control.Subject{Key: name, Name: name}
		cfg.Authorities = []control.Authority{low}
		cfg.Start = telem.SecondTS
		cfg.EnableAutoCommit = new(true)
		cfg.AutoIndexPersistInterval = telem.Hour
		cfg.Sync = new(true)
		return MustSucceed(db.svc.Open(context.WithoutCancel(ctx), cfg))
	}
	lead := func(w *writer.Writer, auth control.Authority, keys ...channel.Key) {
		GinkgoHelper()
		auths := make([]control.Authority, len(keys))
		for i := range auths {
			auths[i] = auth
		}
		Expect(w.SetAuthority(writer.Config{Keys: keys, Authorities: auths})).
			To(Succeed())
	}
	// frameAt holds the second at as the time and as the sample of each of keys.
	frameAt := func(w *writer.Writer, at int64, keys ...channel.Key) frame.Frame {
		var fr frame.Frame
		stamped := make(set.Set[channel.Key])
		for _, key := range keys {
			if clock := w.Clocks[key]; !stamped.Contains(clock) {
				stamped.Add(clock)
				fr = fr.Append(clock, telem.NewSeriesSecondsTSV(telem.TimeStamp(at)))
			}
			fr = fr.Append(key, telem.NewSeriesV(at))
		}
		return fr
	}
	samplesOf := func(fr cesium.Frame, key channel.Key) []int64 {
		got := fr.Get(uint32(key))
		out := make([]int64, 0, got.Len())
		for _, s := range got.Series {
			out = append(out, s.Unmarshal[int64]()...)
		}
		return out
	}
	live := func(ctx SpecContext, key channel.Key) []int64 {
		GinkgoHelper()
		return samplesOf(
			MustSucceed(db.Read(ctx, telem.TimeRangeMax, uint32(key))),
			key,
		)
	}
	// crashed returns the samples of key that a DB opened on a copy of the files holds.
	crashed := func(ctx SpecContext, key channel.Key) []int64 {
		GinkgoHelper()
		image := fs.NewMem()
		Expect(fs.CopyDir(fsys, image, "")).To(Succeed())
		probe := MustSucceed(cesium.Open(
			ctx,
			"",
			cesium.WithFS(image),
			cesium.WithIdentity(db.Identity().DB),
			cesium.WithLogFileSize(logFileSize),
		))
		stop := StartRun(probe.Run)
		samples := samplesOf(
			MustSucceed(probe.Read(ctx, telem.TimeRangeMax, uint32(key))),
			key,
		)
		stop()
		Expect(probe.Close(ctx)).To(Succeed())
		return samples
	}
	upTo := func(n int64) []int64 {
		out := make([]int64, n)
		for i := range out {
			out[i] = int64(i) + 1
		}
		return out
	}

	DescribeTable(
		"Should keep every sample when three sessions whose groups share one "+
			"channel take it in turn",
		func(ctx SpecContext, at int, grouped bool) {
			keys := data(ctx, 4)
			shared := keys[at]
			own := append(append(channel.Keys{}, keys[:at]...), keys[at+1:]...)
			ws := make([]*writer.Writer, 3)
			for i, name := range []string{"first", "second", "third"} {
				cfg := writer.Config{Keys: channel.Keys{own[i], shared}}
				if grouped {
					cfg.TimeGroups = []channel.Keys{cfg.Keys}
				}
				ws[i] = open(ctx, name, cfg)
			}
			var (
				sec    int64
				want   []int64
				wants  = make([][]int64, 3)
				rounds = 9
			)
			for round := range rounds {
				leader := (round * 2) % 3
				lead(ws[leader], high, shared)
				for i, w := range ws {
					sec++
					wants[i] = append(wants[i], sec)
					if i == leader {
						want = append(want, sec)
					}
					Expect(w.Write(frameAt(w, sec, own[i], shared))).
						To(Equal(i == leader))
				}
				lead(ws[leader], low, shared)
			}
			Expect(live(ctx, shared)).To(Equal(want))
			for _, w := range ws {
				Expect(w.Close()).To(Succeed())
			}
			Expect(crashed(ctx, shared)).To(Equal(want))
			for i, key := range own {
				Expect(live(ctx, key)).To(Equal(wants[i]))
				Expect(crashed(ctx, key)).To(Equal(wants[i]))
			}
		},
		Entry("before each other channel", 0, false),
		Entry("between the other channels", 2, false),
		Entry("after each other channel", 3, false),
		Entry("before each other channel, in time groups", 0, true),
		Entry("after each other channel, in time groups", 3, true),
	)

	// Control of one channel moves at random between three sessions by authorities and
	// closes. The sessions without control are silent, or write and are refused.
	// Between
	// them come new sessions, which start in the present, and deletes with no session
	// open.
	DescribeTable(
		"Should keep every sample of a channel that moves between sessions at random",
		func(ctx SpecContext, silent bool) {
			for walk := range uint64(60) {
				var (
					rng    = rand.New(rand.NewPCG(walk, 12898))
					shared = data(ctx, 1)[0]
					sec    int64
					want   []int64
					ws     = make([]*writer.Writer, 3)
					own    = make(channel.Keys, 3)
					wants  = make(map[channel.Key][]int64)
					leader = -1
				)
				start := func(i int) {
					GinkgoHelper()
					own[i] = data(ctx, 1)[0]
					name := string(rune('a' + i))
					ws[i] = MustSucceed(db.svc.Open(
						context.WithoutCancel(ctx),
						writer.Config{
							Keys:       channel.Keys{own[i], shared},
							TimeGroups: []channel.Keys{{own[i], shared}},
							Start: telem.TimeStamp(
								sec+1,
							) * telem.SecondTS,
							Authorities: []control.Authority{low},
							ControlSubject: control.Subject{
								Key:  name,
								Name: name,
							},
							EnableAutoCommit:         new(true),
							AutoIndexPersistInterval: telem.Hour,
							Sync:                     new(true),
						},
					))
				}
				for i := range ws {
					start(i)
				}
				for range 5 + walk/2 {
					i := rng.IntN(len(ws))
					switch at := rng.IntN(20); {
					case at < 8:
						if leader < 0 {
							continue
						}
						sec++
						if i != leader && silent {
							i = leader
						}
						Expect(ws[i].Write(frameAt(ws[i], sec, own[i], shared))).
							To(Equal(i == leader), "walk %d", walk)
						wants[own[i]] = append(wants[own[i]], sec)
						if i == leader {
							want = append(want, sec)
						}
					case at < 14:
						lead(ws[i], high, shared)
						if leader >= 0 && leader != i {
							lead(ws[leader], low, shared)
						}
						leader = i
					case at < 19:
						Expect(ws[i].Close()).To(Succeed(), "walk %d", walk)
						if i == leader {
							leader = -1
						}
						start(i)
					default:
						for _, w := range ws {
							Expect(w.Close()).To(Succeed(), "walk %d", walk)
						}
						Expect(db.DeleteTimeRange(
							ctx,
							[]cesium.ChannelKey{uint32(shared)},
							nil,
							telem.TimeRangeMax,
						)).To(Succeed())
						want, leader = nil, -1
						for i := range ws {
							start(i)
						}
					}
				}
				check := func(
					read func(SpecContext, channel.Key) []int64,
					when string,
				) {
					GinkgoHelper()
					Expect(slices.Equal(read(ctx, shared), want)).
						To(BeTrue(), "walk %d, shared, %s", walk, when)
					for key, values := range wants {
						Expect(slices.Equal(read(ctx, key), values)).
							To(BeTrue(), "walk %d, own, %s", walk, when)
					}
				}
				check(live, "live")
				for _, w := range ws {
					Expect(w.Close()).To(Succeed(), "walk %d", walk)
				}
				if walk%10 == 0 {
					check(crashed, "after a crash")
				}
			}
		},
		Entry("while the others are silent", SpecTimeout(2*time.Minute), true),
		Entry("while the others write too", SpecTimeout(2*time.Minute), false),
	)

	It("Should store the samples of a waiting session after a session that got the "+
		"channel back closes with no commit", func(ctx SpecContext) {
		keys := data(ctx, 4)
		shared := keys[3]
		start := func(i int, at int64, commits bool) *writer.Writer {
			GinkgoHelper()
			name := string(rune('a' + i))
			return MustSucceed(db.svc.Open(context.WithoutCancel(ctx), writer.Config{
				Keys:             channel.Keys{keys[i], shared},
				TimeGroups:       []channel.Keys{{keys[i], shared}},
				Start:            telem.TimeStamp(at) * telem.SecondTS,
				Authorities:      []control.Authority{low},
				ControlSubject:   control.Subject{Key: name, Name: name},
				EnableAutoCommit: new(commits),
				Sync:             new(true),
			}))
		}
		write := func(w *writer.Writer, i int, at int64) {
			GinkgoHelper()
			Expect(w.Write(frameAt(w, at, keys[i], shared))).To(BeTrue())
		}
		first, second := start(0, 1, false), start(1, 1, true)
		lead(first, high, shared)
		write(first, 0, 1)
		MustSucceed2(first.Commit())
		lead(first, low, shared)
		lead(second, high, shared)
		write(second, 1, 2)
		third := start(2, 3, true)
		write(second, 1, 4)
		Expect(second.Close()).To(Succeed())
		lead(first, high, shared)
		write(first, 0, 5)
		Expect(first.Close()).To(Succeed())
		lead(third, high, shared)
		write(third, 2, 6)
		Expect(third.Close()).To(Succeed())
		Expect(live(ctx, shared)).To(Equal([]int64{1, 2, 4, 6}))
		Expect(crashed(ctx, shared)).To(Equal([]int64{1, 2, 4, 6}))
	})

	It("Should move two channels between a session that groups them and one that does "+
		"not", func(ctx SpecContext) {
		keys := data(ctx, 2)
		apart := open(ctx, "apart", writer.Config{
			Keys:       keys,
			TimeGroups: []channel.Keys{{keys[0]}, {keys[1]}},
		})
		joined := open(ctx, "joined", writer.Config{
			Keys:       keys,
			TimeGroups: []channel.Keys{keys},
		})
		ws := []*writer.Writer{apart, joined}
		for sec := int64(1); sec <= 8; sec++ {
			w := ws[sec%2]
			lead(w, high, keys...)
			Expect(w.Write(frameAt(w, sec, keys...))).To(BeTrue())
			lead(w, low, keys...)
		}
		for _, w := range ws {
			Expect(w.Close()).To(Succeed())
		}
		for _, key := range keys {
			Expect(live(ctx, key)).To(Equal(upTo(8)))
			Expect(crashed(ctx, key)).To(Equal(upTo(8)))
		}
	})

	DescribeTable(
		"Should keep every sample when two sessions take a channel from each "+
			"other at the same time",
		func(specCtx SpecContext, grouped, partial bool) {
			keys := data(specCtx, 2)
			ws := make([]*writer.Writer, 2)
			for i, name := range []string{"first", "second"} {
				// The groups have different first channels.
				cfg := writer.Config{Keys: channel.Keys{keys[i], keys[1-i]}}
				if grouped {
					cfg.TimeGroups = []channel.Keys{cfg.Keys}
				}
				ws[i] = open(specCtx, name, cfg)
			}
			const rounds = 200
			for sec := int64(1); sec <= rounds; sec++ {
				for i, w := range ws {
					lead(w, low, keys[(int(sec)+i+1)%2])
				}
				for i, w := range ws {
					lead(w, high, keys[(int(sec)+i)%2])
				}
				done := make(chan error, len(ws))
				for i, w := range ws {
					led := keys[(int(sec)+i)%2]
					fr := frameAt(w, sec, keys...)
					if partial {
						fr = frameAt(w, sec, led)
					}
					go func() {
						authorized, err := w.Write(fr)
						if err == nil && authorized != partial {
							err = errors.Newf("authorized is %t", authorized)
						}
						done <- err
					}()
				}
				for range ws {
					Eventually(done).WithTimeout(10*time.Second).
						Should(Receive(Succeed()), "at second %d", sec)
				}
			}
			for _, w := range ws {
				Expect(w.Close()).To(Succeed())
			}
			for _, key := range keys {
				Expect(live(specCtx, key)).To(Equal(upTo(rounds)))
				Expect(crashed(specCtx, key)).To(Equal(upTo(rounds)))
			}
		},
		Entry("with both channels in each frame", false, false),
		Entry("with both channels in each frame, in a time group", true, false),
		Entry(
			"with only the channel that the session leads in each frame",
			false,
			true,
		),
	)

	DescribeTable(
		"Should keep the samples of a writer whose source takes its time from "+
			"a channel that a takeover moves",
		func(ctx SpecContext, back bool) {
			keys := data(ctx, 5)
			root, source, k := keys[2], keys[1], keys[0]
			// The groups that write the root have different first channels.
			first := open(
				ctx,
				"first",
				writer.Config{Keys: channel.Keys{root, keys[3]}},
			)
			second := open(
				ctx,
				"second",
				writer.Config{Keys: channel.Keys{keys[4], root}},
			)
			middle := (*writer.Writer)(nil)
			var sec int64
			step := func(w *writer.Writer, other channel.Key) {
				GinkgoHelper()
				lead(w, high, root)
				for range 2 {
					sec++
					Expect(w.Write(frameAt(w, sec, root, other))).To(BeTrue())
					if middle == nil {
						middle = open(ctx, "middle", writer.Config{
							Keys:   channel.Keys{source},
							TimeOf: root,
						})
					}
					Expect(middle.Write(frame.NewUnary(source, telem.NewSeriesV(sec)))).
						To(BeTrue())
				}
				lead(w, low, root)
			}
			step(first, keys[3])
			step(second, keys[4])
			if back {
				step(first, keys[3])
			}
			last := open(ctx, "last", writer.Config{
				Keys:   channel.Keys{k},
				TimeOf: source,
			})
			Expect(last.Write(frame.NewUnary(k, telem.NewSeries(upTo(sec))))).
				To(BeTrue())
			Expect(last.Close()).To(Succeed())
			// No other session synced, so the close alone makes the samples durable.
			Expect(live(ctx, k)).To(Equal(upTo(sec)))
			Expect(crashed(ctx, k)).To(Equal(upTo(sec)))
			for _, w := range []*writer.Writer{middle, second, first} {
				Expect(w.Close()).To(Succeed())
			}
			for _, key := range (channel.Keys{root, source, k}) {
				Expect(crashed(ctx, key)).To(Equal(upTo(sec)))
			}
		},
		Entry("to another session", false),
		Entry("to another session and back", true),
	)

	It("Should keep the samples of a chain of sources whose writers close at the same "+
		"time", func(ctx SpecContext) {
		for range 30 {
			keys := data(ctx, 3)
			root := open(ctx, "root", writer.Config{Keys: keys[:1]})
			Expect(root.Write(frameAt(root, 1, keys[0]))).To(BeTrue())
			Expect(root.Write(frameAt(root, 2, keys[0]))).To(BeTrue())
			ws := make([]*writer.Writer, 1, 3)
			ws[0] = root
			for i, name := range []string{"middle", "last"} {
				w := open(ctx, name, writer.Config{
					Keys:   keys[i+1 : i+2],
					TimeOf: keys[i],
				})
				Expect(w.Write(frame.NewUnary(keys[i+1], telem.NewSeries(upTo(2))))).
					To(BeTrue())
				ws = append(ws, w)
			}
			done := make(chan error, len(ws))
			for _, w := range ws {
				go func() { done <- w.Close() }()
			}
			for range ws {
				Eventually(done).WithTimeout(10 * time.Second).
					Should(Receive(Succeed()))
			}
			for _, key := range keys {
				Expect(crashed(ctx, key)).To(Equal(upTo(2)))
			}
		}
	})
})
