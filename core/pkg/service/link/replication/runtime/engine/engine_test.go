// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package engine_test

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/late"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/writer"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// remote calls to over its real routes, with faults that a spec sets.
type remote struct {
	to testutil.Core
	mu sync.Mutex
	// delay is how long each write waits for the line.
	delay time.Duration
	// loseCommits is how many streams end in place of the answer to a commit.
	loseCommits int
	// loseLates is how many writers of late spans the line cuts before they open.
	loseLates int
	// lives counts the live writers that opened.
	lives int
	// onLate is called with the copies of each writer of late spans before it opens.
	onLate func(copies channel.Keys)
	// onLiveClose is called after each live writer ended.
	onLiveClose func()
	// asked counts the questions for the times that to holds.
	asked int
	// askedBefore holds what asked was at each delete.
	askedBefore []int
	// lastDelete is the time of the newest delete that the Engine asked for.
	lastDelete telem.TimeRange
	// onAnswer is called once to has an answer, before the Engine gets it.
	onAnswer func(held []telem.TimeRange) []telem.TimeRange
}

func (r *remote) Stream(
	ctx context.Context,
	path string,
	codec http.Codec,
) (freighter.ClientStream[writer.Request, writer.Response], error) {
	s, err := r.to.Client.Stream[writer.Request, writer.Response](ctx, path, "", codec)
	if err != nil {
		return nil, err
	}
	return &stream{ClientStream: s, remote: r}, nil
}

func (r *remote) TimesWithData(
	ctx context.Context,
	key channel.Key,
	tr telem.TimeRange,
) ([]telem.TimeRange, error) {
	r.mu.Lock()
	r.asked++
	onAnswer := r.onAnswer
	r.mu.Unlock()
	held, err := r.to.Channel.TimesWithData(ctx, key, tr)
	if err == nil && onAnswer != nil {
		held = onAnswer(held)
	}
	return held, err
}

func (r *remote) DeleteTimeRange(
	ctx context.Context,
	keys channel.Keys,
	tr telem.TimeRange,
) error {
	r.set(func() {
		r.askedBefore = append(r.askedBefore, r.asked)
		r.lastDelete = tr
	})
	return r.to.Framer.DeleteTimeRange(ctx, keys, tr)
}

func (r *remote) set(fn func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fn()
}

type stream struct {
	freighter.ClientStream[writer.Request, writer.Response]
	remote *remote
	// live is set once the stream opens a live writer.
	live bool
}

var errCut = errors.New("the line was cut")

func (s *stream) Send(req writer.Request) error {
	s.remote.mu.Lock()
	delay, onLate := s.remote.delay, s.remote.onLate
	opens := req.Command == svcframer.WriterCommandOpen
	live := req.Config.Mode == svcframer.WriterModePersistStream
	if opens && live {
		s.live = true
		s.remote.lives++
	}
	cut := opens && !live && s.remote.loseLates > 0
	if cut {
		s.remote.loseLates--
	}
	s.remote.mu.Unlock()
	if cut {
		return errCut
	}
	if opens && !live && onLate != nil {
		onLate(req.Config.Keys)
	}
	if req.Command == svcframer.WriterCommandWrite && delay > 0 {
		time.Sleep(delay)
	}
	return s.ClientStream.Send(req)
}

func (s *stream) Receive() (writer.Response, error) {
	res, err := s.ClientStream.Receive()
	if err != nil {
		s.remote.mu.Lock()
		onLiveClose := s.remote.onLiveClose
		s.remote.mu.Unlock()
		if s.live && onLiveClose != nil {
			onLiveClose()
		}
		return res, err
	}
	if res.Command != svcframer.WriterCommandCommit {
		return res, nil
	}
	s.remote.mu.Lock()
	defer s.remote.mu.Unlock()
	if s.remote.loseCommits > 0 {
		s.remote.loseCommits--
		return writer.Response{}, errCut
	}
	return res, nil
}

var _ = Describe("Engine", func() {
	var (
		from, to     testutil.Core
		keys, copies channel.Keys
		line         *remote
		fills        *late.Fills
		deletes      *engine.Deletes
		cfg          engine.Config
		// attempts counts the starts of the Engine, first and after each failure.
		attempts atomic.Int32
		// slot is how many ticks each slot of a copy takes, or zero for a copy of every
		// sample, and aggregation is what the copy holds of it.
		slot        int64
		aggregation telem.Aggregation
		// since is engine.Copy.Since, in ticks. Zero stands for the epoch.
		since int64
		// replaced says that the copies can hold other samples than they get now.
		replaced bool
		// tick is the time that specs count samples in.
		tick telem.TimeSpan
		// first is how many ticks after the epoch tick zero is.
		first int64
	)
	// at returns the time of tick n.
	at := func(n int64) telem.TimeStamp {
		return telem.TimeStamp((n + first) * int64(tick))
	}
	// crossesNone makes the copies keep what is deleted here.
	crossesNone := func(context.Context, channel.Keys) (channel.Keys, error) {
		return nil, nil
	}

	// connect sets up the copy of two new channels of source to target.
	connect := func(ctx context.Context, source, target testutil.Core) {
		GinkgoHelper()
		from, to = source, target
		slot, aggregation, tick = 0, telem.AggregationDecimate, telem.Second
		since, first = 0, 0
		replaced = false
		keys, copies = from.CreateChannels(ctx, 2), to.CreateChannels(ctx, 2)
		line = &remote{to: to}
		fills, deletes = late.NewFills(0), engine.NewDeletes()
		fills.Track(keys)
		deletes.Track(keys)
		fills.Start(0)
		attempts.Store(0)
		cfg = engine.Config{
			Remote:   line,
			Framer:   from.Framer,
			Channel:  from.Channel,
			Fills:    fills,
			Deletes:  deletes,
			Asked:    engine.NewAsked(),
			AskFirst: engine.NewAskFirst(),
			Copies: func(ctx context.Context) (map[channel.Key]engine.Copy, error) {
				attempts.Add(1)
				held := make(map[channel.Key]engine.Copy, len(keys))
				for i, key := range keys {
					ok, err := to.Channel.NewRetrieve().
						Where(channel.MatchKeys(copies[i])).
						Exists(ctx, to.DB)
					if err != nil {
						return nil, err
					}
					if ok {
						held[key] = engine.Copy{
							Key: copies[i], DataType: telem.Int64T,
							Slot:        slotOf(slot, tick),
							Aggregation: aggregation, Replaced: replaced,
							Since: lo.Ternary(since == 0, 0, at(since)),
						}
					}
				}
				return held, nil
			},
			Crosses: func(
				_ context.Context, keys channel.Keys,
			) (channel.Keys, error) {
				return keys, nil
			},
			GiveUnits: func(context.Context, map[channel.Key]uint16) error {
				return nil
			},
			Positions:      map[channel.Key]telem.TimeStamp{keys[0]: 0, keys[1]: 0},
			Name:           "Copy of Core A",
			Retry:          breaker.Config{BaseInterval: 10 * time.Millisecond},
			CommitInterval: 50 * telem.Millisecond,
			MaxLag:         200 * telem.Millisecond,
			ScanInterval:   400 * telem.Millisecond,
		}
		disconnect := from.Framer.OnHistoryChange(
			func(_ context.Context, c svcframer.HistoryChange) {
				switch c.Kind {
				case svcframer.HistoryAdded:
					fills.Add(late.Fill{Channel: c.Key, TimeRange: c.TimeRange})
				case svcframer.HistoryDeleted:
					deletes.Add(c.Key, c.TimeRange, source.Channel.End(c.Key))
				case svcframer.HistoryLost, svcframer.HistoryExpired:
					if end := source.Channel.End(c.Key); end < c.TimeRange.End {
						deletes.AddKept(c.Key, c.TimeRange, end)
					}
				default:
				}
			},
		)
		DeferCleanup(func() { disconnect() })
	}
	BeforeEach(func(ctx SpecContext) { connect(ctx, here, other) })
	// start starts an Engine that copies until stop, or the end of the spec.
	start := func(ctx context.Context) (e *engine.Engine, stop func()) {
		GinkgoHelper()
		e = MustSucceed(engine.New(cfg))
		runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
		done := make(chan error, 1)
		go func() { done <- e.Run(runCtx) }()
		stop = sync.OnceFunc(func() {
			GinkgoHelper()
			cancel()
			Eventually(done).WithTimeout(10 * time.Second).Should(Receive(BeNil()))
		})
		DeferCleanup(stop)
		return e, stop
	}
	// openOn opens a writer of keys on c, which closes at the end of the spec.
	openOn := func(
		ctx context.Context,
		c testutil.Core,
		keys channel.Keys,
		mode svcframer.WriterMode,
	) *svcframer.Writer {
		GinkgoHelper()
		return MustOpen(c.Framer.OpenWriter(
			context.WithoutCancel(ctx),
			svcframer.WriterConfig{
				Keys:           keys,
				TimeGroups:     []channel.Keys{keys},
				ControlSubject: control.Subject{Name: "Recorder"},
				Mode:           mode,
			},
		))
	}
	open := func(ctx context.Context, mode svcframer.WriterMode) *svcframer.Writer {
		GinkgoHelper()
		return openOn(ctx, from, keys, mode)
	}
	// frameFor returns a frame for w with the ticks as the samples of each of keys.
	frameFor := func(
		w *svcframer.Writer,
		keys channel.Keys,
		ticks ...int64,
	) svcframer.Frame {
		values := telem.NewSeries(ticks)
		fr := svcframer.Frame{}.Append(
			w.Clocks()[keys[0]],
			telem.NewSeries(lo.Map(
				ticks, func(n int64, _ int) telem.TimeStamp { return at(n) },
			)),
		)
		for _, key := range keys {
			fr = fr.Append(key, values)
		}
		return fr
	}
	// writeTo writes the number of each tick as the value of keys, and stores it.
	writeTo := func(w *svcframer.Writer, keys channel.Keys, ticks ...int64) {
		GinkgoHelper()
		MustSucceed(w.Write(frameFor(w, keys, ticks...)))
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
	}
	write := func(w *svcframer.Writer, ticks ...int64) {
		GinkgoHelper()
		writeTo(w, keys, ticks...)
	}
	// storeThere stores samples of the copies on to, in a domain of their own.
	storeThere := func(ctx context.Context, seconds ...int64) {
		GinkgoHelper()
		w := openOn(ctx, to, copies, svcframer.WriterModePersistOnly)
		writeTo(w, copies, seconds...)
		Expect(w.Close()).To(Succeed())
	}
	// store stores samples in a domain of their own.
	store := func(ctx context.Context, mode svcframer.WriterMode, seconds ...int64) {
		GinkgoHelper()
		w := open(ctx, mode)
		write(w, seconds...)
		Expect(w.Close()).To(Succeed())
	}
	// storeLate stores samples of keys with a writer that names its start, so they can
	// have a time that the clock of their newer samples holds for other channels.
	storeLate := func(ctx context.Context, keys channel.Keys, ticks ...int64) {
		GinkgoHelper()
		w := MustOpen(from.Framer.OpenWriter(
			context.WithoutCancel(ctx),
			svcframer.WriterConfig{
				Start:          at(ticks[0]),
				Keys:           keys,
				TimeGroups:     []channel.Keys{keys},
				ControlSubject: control.Subject{Name: "Import"},
				Mode:           svcframer.WriterModePersistOnly,
			},
		))
		writeTo(w, keys, ticks...)
		Expect(w.Close()).To(Succeed())
	}
	// arrive waits until to stores exactly values, and the Engine owes nothing.
	arrive := func(ctx context.Context, values ...int64) {
		GinkgoHelper()
		Eventually(func(g Gomega) {
			for _, key := range copies {
				g.Expect(to.Stored(ctx, key)).To(Equal(values))
			}
			g.Expect(fills.All()).To(BeEmpty())
		}).WithTimeout(20 * time.Second).Should(Succeed())
	}

	// deleteThere deletes the channels of to with keys.
	deleteThere := func(ctx context.Context, keys ...channel.Key) {
		GinkgoHelper()
		Expect(to.DB.WithTx(ctx, func(tx gorp.Tx) error {
			for _, key := range keys {
				if err := to.Channel.NewWriter(tx).
					Delete(ctx, key, false); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
	}

	It("Should go back to the end of what is stored when its position is past it", func(
		ctx SpecContext,
	) {
		store(ctx, svcframer.WriterModePersistStream, 1)
		// A sample that this Core lost took the positions there.
		cfg.Positions = map[channel.Key]telem.TimeStamp{keys[0]: at(7), keys[1]: at(7)}
		e, _ := start(ctx)
		Eventually(func() map[channel.Key]telem.TimeStamp {
			return e.State().Positions
		}).WithTimeout(10 * time.Second).Should(HaveEach(at(1) + 1))
		store(ctx, svcframer.WriterModePersistOnly, 3)
		arrive(ctx, 3)
	})

	It("Should send what is stored before the start, then the live samples", func(
		ctx SpecContext,
	) {
		store(ctx, svcframer.WriterModePersistStream, 10, 11, 12)
		store(ctx, svcframer.WriterModePersistStream, 16, 17)
		start(ctx)
		arrive(ctx, 10, 11, 12, 16, 17)
		w := open(ctx, svcframer.WriterModePersistStream)
		write(w, 20)
		write(w, 21, 22)
		arrive(ctx, 10, 11, 12, 16, 17, 20, 21, 22)
	})

	It("Should say when it has counted the samples from before the start", func(
		ctx SpecContext,
	) {
		store(ctx, svcframer.WriterModePersistStream, 10, 11, 12)
		copies, reached := cfg.Copies, make(chan struct{})
		cfg.Copies = func(ctx context.Context) (map[channel.Key]engine.Copy, error) {
			select {
			case <-reached:
				return copies(ctx)
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		e, _ := start(ctx)
		Consistently(e.State).Should(HaveField("Counted", BeFalse()))
		close(reached)
		Eventually(e.State).Should(HaveField("Counted", BeTrue()))
		arrive(ctx, 10, 11, 12)
	})

	It("Should have nothing to count without a copy", func(ctx SpecContext) {
		cfg.Copies = func(context.Context) (map[channel.Key]engine.Copy, error) {
			return map[channel.Key]engine.Copy{}, nil
		}
		e, _ := start(ctx)
		Eventually(e.State).Should(HaveField("Counted", BeTrue()))
	})

	It("Should show no failure of an attempt from before every copy waits", func(
		ctx SpecContext,
	) {
		store(ctx, svcframer.WriterModePersistStream, 10, 11)
		copies := cfg.Copies
		cfg.Copies = func(ctx context.Context) (map[channel.Key]engine.Copy, error) {
			held, err := copies(ctx)
			for key, c := range held {
				// The copies have no unit with this key.
				c.Unit, c.Waits = 9, attempts.Load() > 1
				held[key] = c
			}
			return held, err
		}
		e, _ := start(ctx)
		Eventually(e.State).WithTimeout(10 * time.Second).Should(SatisfyAll(
			HaveField("Counted", BeTrue()),
			HaveField("Err", Succeed()),
		))
		Expect(attempts.Load()).To(BeEquivalentTo(2))
	})

	It("Should try again at once after a failure when it is woken", func(
		ctx SpecContext,
	) {
		store(ctx, svcframer.WriterModePersistStream, 10, 11)
		cfg.Retry.BaseInterval, cfg.Retry.MaxInterval = time.Hour, time.Hour
		wake := make(chan struct{})
		cfg.Woken = func() <-chan struct{} {
			if attempts.Load() > 0 {
				return nil
			}
			return wake
		}
		copies := cfg.Copies
		cfg.Copies = func(ctx context.Context) (map[channel.Key]engine.Copy, error) {
			held, err := copies(ctx)
			if attempts.Load() == 1 {
				return nil, errors.New("the link is down")
			}
			return held, err
		}
		e, _ := start(ctx)
		Eventually(e.State).WithTimeout(10 * time.Second).
			Should(HaveField("Err", MatchError("the link is down")))
		close(wake)
		arrive(ctx, 10, 11)
		Expect(attempts.Load()).To(BeEquivalentTo(2))
	})

	It("Should send nothing to a copy that waits, and make its deletes later", func(
		ctx SpecContext,
	) {
		store(ctx, svcframer.WriterModePersistStream, 10, 11, 12)
		e, stop := start(ctx)
		arrive(ctx, 10, 11, 12)
		stop()
		cfg.Positions = e.State().Positions
		all := cfg.Copies
		cfg.Copies = func(ctx context.Context) (map[channel.Key]engine.Copy, error) {
			held, err := all(ctx)
			c := held[keys[1]]
			c.Waits = true
			held[keys[1]] = c
			return held, err
		}
		// One delete is there at the start, and one comes while the copy waits.
		Expect(from.Framer.DeleteTimeRange(ctx, keys, at(11).Range(at(12)))).
			To(Succeed())
		e, stop = start(ctx)
		store(ctx, svcframer.WriterModePersistStream, 13)
		Expect(from.Framer.DeleteTimeRange(ctx, keys, at(12).Range(at(13)))).
			To(Succeed())
		Eventually(to.Stored).WithArguments(ctx, copies[0]).
			WithTimeout(10 * time.Second).
			Should(Equal([]int64{10, 13}))
		Expect(to.Stored(ctx, copies[1])).To(Equal([]int64{10, 11, 12}))
		stop()
		cfg.Positions, cfg.Copies = e.State().Positions, all
		start(ctx)
		arrive(ctx, 10, 13)
	})

	It("Should send samples from between two domains here that came live", func(
		ctx SpecContext,
	) {
		start(ctx)
		store(ctx, svcframer.WriterModePersistStream, 10, 11, 12)
		store(ctx, svcframer.WriterModePersistStream, 16, 17)
		arrive(ctx, 10, 11, 12, 16, 17)
		store(ctx, svcframer.WriterModePersistOnly, 13, 14, 15)
		arrive(ctx, 10, 11, 12, 13, 14, 15, 16, 17)
	})

	It("Should send samples from between two domains here that came late", func(
		ctx SpecContext,
	) {
		store(ctx, svcframer.WriterModePersistStream, 10, 11, 12)
		store(ctx, svcframer.WriterModePersistStream, 16, 17)
		start(ctx)
		arrive(ctx, 10, 11, 12, 16, 17)
		store(ctx, svcframer.WriterModePersistOnly, 13, 14, 15)
		arrive(ctx, 10, 11, 12, 13, 14, 15, 16, 17)
	})

	It("Should fill the time after its last live sample without a new start", func(
		ctx SpecContext,
	) {
		start(ctx)
		store(ctx, svcframer.WriterModePersistStream, 10, 11)
		arrive(ctx, 10, 11)
		store(ctx, svcframer.WriterModePersistOnly, 13, 14)
		arrive(ctx, 10, 11, 13, 14)
		store(ctx, svcframer.WriterModePersistStream, 16)
		arrive(ctx, 10, 11, 13, 14, 16)
		Expect(attempts.Load()).To(BeEquivalentTo(1))
	})

	It("Should send samples that this Core stored at the end without a stream", func(
		ctx SpecContext,
	) {
		start(ctx)
		store(ctx, svcframer.WriterModePersistStream, 10)
		arrive(ctx, 10)
		store(ctx, svcframer.WriterModePersistOnly, 11, 12)
		arrive(ctx, 10, 11, 12)
	})

	It("Should fill a late span that ends at the last sample that ever comes", func(
		ctx SpecContext,
	) {
		line.set(func() { line.delay = 150 * time.Millisecond })
		e, _ := start(ctx)
		w := open(ctx, svcframer.WriterModePersistStream)
		values := make([]int64, 0, 50)
		for s := range int64(50) {
			values = append(values, 10+s)
			write(w, 10+s)
			time.Sleep(10 * time.Millisecond)
		}
		Expect(w.Close()).To(Succeed())
		Eventually(func() telem.TimeStamp { return e.State().Dropped }).
			ShouldNot(BeZero())
		line.set(func() { line.delay = 0 })
		arrive(ctx, values...)
	})

	It("Should send each sample of two late spans that overlap in part", func(
		ctx SpecContext,
	) {
		values := lo.RangeFrom[int64](10, 51)
		store(ctx, svcframer.WriterModePersistOnly, values...)
		owe := func(start, last telem.TimeStamp) {
			for _, key := range keys {
				fills.Add(late.Fill{Channel: key, TimeRange: (start * telem.SecondTS).
					Range(last*telem.SecondTS + 1)})
			}
		}
		fills.Start(0)
		owe(10, 40)
		for _, key := range keys {
			cfg.Positions[key] = 60*telem.SecondTS + 1
		}
		// The second span comes once the first one is taken.
		owed := sync.OnceFunc(func() { owe(30, 60) })
		line.set(func() { line.onLate = func(channel.Keys) { owed() } })
		start(ctx)
		arrive(ctx, values...)
	})

	// oweOld stores samples here and the same ones there, and makes one late span of
	// them, as if the copies had got them long ago.
	oweOld := func(ctx context.Context, values ...int64) {
		GinkgoHelper()
		store(ctx, svcframer.WriterModePersistOnly, values...)
		storeThere(ctx, values...)
		fills.Start(0)
		replaced = true
		for _, key := range keys {
			cfg.Positions[key] = at(values[len(values)-1]) + 1
			fills.Add(
				late.Fill{Channel: key, TimeRange: at(0).Range(cfg.Positions[key])},
			)
		}
	}

	// leaveLate deletes the sample at deleted here and expires those before end, once
	// the first writer of late samples opens. That writer goes on once the live sender
	// wants to make the delete there.
	leaveLate := func(ctx context.Context, deleted, end int64) {
		closed := make(chan struct{})
		onClose := sync.OnceFunc(func() { close(closed) })
		leave := sync.OnceFunc(func() {
			defer GinkgoRecover()
			line.set(func() { line.onLiveClose = onClose })
			Expect(from.Framer.DeleteTimeRange(
				ctx, keys, at(deleted).Range(at(deleted+1)),
			)).To(Succeed())
			Expect(from.Framer.ExpireTimeRange(ctx, keys, at(0).Range(at(end)))).
				To(Succeed())
			Eventually(closed).WithTimeout(10 * time.Second).Should(BeClosed())
			// The live sender does not take this frame while it waits for the part.
			store(ctx, svcframer.WriterModePersistStream, 70)
		})
		line.set(func() { line.onLate = func(channel.Keys) { leave() } })
	}

	It("Should write what it replaces though a delete waits for the part", func(
		ctx SpecContext,
	) {
		values := lo.RangeFrom[int64](10, 41)
		oweOld(ctx, values...)
		cfg.Asked.Add(keys...)
		leaveLate(ctx, 10, 60)
		start(ctx)
		arrive(ctx, append(values[1:], 70)...)
	})

	DescribeTable("Should keep there what leaves this Core while it replaces a copy",
		func(ctx SpecContext, end int64) {
			values := lo.RangeFrom[int64](10, 41)
			oweOld(ctx, values...)
			cfg.Asked.Add(keys...)
			// The copies lost the newest part when its writer opens.
			expire := sync.OnceFunc(func() {
				defer GinkgoRecover()
				Expect(from.Framer.ExpireTimeRange(ctx, keys, at(0).Range(at(end)))).
					To(Succeed())
			})
			line.set(func() { line.onLate = func(channel.Keys) { expire() } })
			start(ctx)
			arrive(ctx, values...)
		},
		Entry("before it got to the samples", int64(20)),
		Entry("between the delete there and the write", int64(60)),
	)

	It("Should replace a part that does not fit in memory in smaller ones", func(
		ctx SpecContext,
	) {
		tick = telem.Microsecond
		oweOld(ctx, lo.RangeFrom[int64](0, 900_000)...)
		cfg.Asked.Add(keys...)
		start(ctx)
		Eventually(fills.All).WithTimeout(30 * time.Second).Should(BeEmpty())
		for _, key := range copies {
			Expect(slices.IsSorted(to.Stored(ctx, key))).To(BeTrue())
			Expect(to.Stored(ctx, key)).To(HaveLen(900_000))
		}
		line.set(func() { Expect(len(line.askedBefore)).To(BeNumerically(">", 1)) })
	})

	It("Should delete nothing between two late samples when nobody asked", func(
		ctx SpecContext,
	) {
		By("Holding one late span for each channel, as with very many channels")
		fills = late.NewFills(len(keys))
		cfg.Fills = fills
		fills.Track(keys)
		var old []int64
		for _, stretch := range [][]int64{
			{10, 11}, lo.RangeFrom[int64](13, 35), {49, 50},
		} {
			store(ctx, svcframer.WriterModePersistOnly, stretch...)
			storeThere(ctx, stretch...)
			old = append(old, stretch...)
		}
		for _, key := range keys {
			cfg.Positions[key] = at(50) + 1
		}
		fills.Start(0)
		slot, since = 4, 52
		By("Storing two late samples far apart, which become one span")
		store(ctx, svcframer.WriterModePersistOnly, 12)
		store(ctx, svcframer.WriterModePersistOnly, 48)
		for _, key := range keys {
			Expect(fills.All()).To(ContainElement(SatisfyAll(
				HaveField("Channel", key),
				HaveField("TimeRange.Start", BeNumerically("<=", at(12))),
				HaveField("TimeRange.End", BeNumerically(">", at(48))),
			)))
		}
		start(ctx)
		Eventually(fills.All).WithTimeout(20 * time.Second).Should(BeEmpty())
		for _, key := range copies {
			Expect(to.Stored(ctx, key)).To(ContainElements(old))
		}
	})

	It("Should owe nothing once a delete removes the end of a late span", func(
		ctx SpecContext,
	) {
		store(ctx, svcframer.WriterModePersistStream, 10, 11, 12)
		Expect(from.Framer.DeleteTimeRange(
			ctx, keys, (11 * telem.SecondTS).Range(20*telem.SecondTS),
		)).To(Succeed())
		for _, key := range keys {
			fills.Add(late.Fill{
				Channel:   key,
				TimeRange: (10 * telem.SecondTS).Range(20 * telem.SecondTS),
			})
		}
		start(ctx)
		arrive(ctx, 10)
	})

	It("Should send only the samples that a writer without auto commit commits", func(
		ctx SpecContext,
	) {
		start(ctx)
		w := MustSucceed(from.Framer.OpenWriter(
			context.WithoutCancel(ctx),
			svcframer.WriterConfig{
				Keys:             keys,
				TimeGroups:       []channel.Keys{keys},
				ControlSubject:   control.Subject{Name: "Recorder"},
				EnableAutoCommit: new(false),
			},
		))
		write(w, 10, 11)
		arrive(ctx, 10, 11)
		By("Writing samples that no commit covers")
		stamps := telem.NewSeriesSecondsTSV(12, 13)
		fr := svcframer.Frame{}.Append(w.Clocks()[keys[0]], stamps)
		for _, key := range keys {
			fr = fr.Append(key, telem.NewSeriesV[int64](12, 13))
		}
		Expect(MustSucceed(w.Write(fr))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		store(ctx, svcframer.WriterModePersistStream, 14)
		arrive(ctx, 10, 11, 14)
		By("Taking later samples at the times of the ones that were never stored")
		store(ctx, svcframer.WriterModePersistOnly, 12)
		arrive(ctx, 10, 11, 12, 14)
	})

	It("Should send no sample of a writer that only streams", func(ctx SpecContext) {
		start(ctx)
		w := open(ctx, svcframer.WriterModeStreamOnly)
		fr := svcframer.Frame{}.Append(
			w.Clocks()[keys[0]], telem.NewSeriesSecondsTSV(10),
		)
		for _, key := range keys {
			fr = fr.Append(key, telem.NewSeriesV[int64](10))
		}
		Expect(MustSucceed(w.Write(fr))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		store(ctx, svcframer.WriterModePersistStream, 11)
		arrive(ctx, 11)
	})

	It("Should drop live samples on a slow line, and fill them later", func(
		ctx SpecContext,
	) {
		line.set(func() { line.delay = 150 * time.Millisecond })
		e, _ := start(ctx)
		w := open(ctx, svcframer.WriterModePersistStream)
		var values []int64
		for s := range int64(100) {
			values = append(values, 10+s)
			write(w, 10+s)
			time.Sleep(10 * time.Millisecond)
		}
		Eventually(func() telem.TimeStamp { return e.State().Dropped }).
			ShouldNot(BeZero())
		By("Keeping one late span for each channel")
		Expect(len(fills.All())).To(BeNumerically("<=", len(keys)))
		line.set(func() { line.delay = 0 })
		write(w, 200)
		arrive(ctx, append(values, 200)...)
		Expect(attempts.Load()).To(BeEquivalentTo(1))
	})

	It("Should keep its live writer open while a slow line leaves samples out", func(
		ctx SpecContext,
	) {
		cfg.CommitInterval = cfg.ScanInterval
		line.set(func() { line.delay = 100 * time.Millisecond })
		e, _ := start(ctx)
		w := open(ctx, svcframer.WriterModePersistStream)
		lives := func() int {
			line.mu.Lock()
			defer line.mu.Unlock()
			return line.lives
		}
		opened, values := 0, make([]int64, 0, 250)
		for s := range int64(250) {
			values = append(values, 10+s)
			write(w, 10+s)
			if opened == 0 && e.State().Dropped != 0 {
				opened = lives()
			}
			time.Sleep(10 * time.Millisecond)
		}
		Expect(opened).To(BeNumerically(">", 0))
		Expect(lives()).To(Equal(opened))
		line.set(func() { line.delay = 0 })
		arrive(ctx, values...)
	})

	It("Should send live values over a line with a long delay", func(ctx SpecContext) {
		cfg.MaxLag = 2 * telem.Second
		cfg.ScanInterval = 5 * telem.Second
		line.set(func() { line.delay = 600 * time.Millisecond })
		start(ctx)
		w := open(ctx, svcframer.WriterModePersistStream)
		// Two values a second come faster than this line takes them, so it must drop
		// some. The newest one still arrives while they go on.
		for s := range int64(12) {
			write(w, 10+s)
			time.Sleep(400 * time.Millisecond)
		}
		Eventually(func() int64 {
			return lo.Max(to.Stored(ctx, copies[0]))
		}).WithTimeout(4 * time.Second).Should(BeNumerically(">=", 20))
	})

	It("Should send nothing twice when a cut loses the answer to a commit", func(
		ctx SpecContext,
	) {
		store(ctx, svcframer.WriterModePersistStream, 10, 11, 12)
		line.set(func() { line.loseCommits = 2 })
		start(ctx)
		arrive(ctx, 10, 11, 12)
		Expect(line.asked).To(BeNumerically(">=", len(keys)))
	})

	Describe("AskFirst", func() {
		// lates counts the writers of late samples that opened.
		var lates atomic.Int64
		BeforeEach(func() {
			lates.Store(0)
			line.onLate = func(channel.Keys) { lates.Add(1) }
		})
		asked := func() (asked int) {
			line.set(func() { asked = line.asked })
			return asked
		}

		It("Should send nothing that the other Core holds", func(ctx SpecContext) {
			store(ctx, svcframer.WriterModePersistOnly, 10, 11)
			storeThere(ctx, 10, 11)
			cfg.AskFirst.Add(at(10).Range(at(12)), keys...)
			start(ctx)
			Eventually(asked).WithTimeout(10 * time.Second).Should(Equal(len(keys)))
			arrive(ctx, 10, 11)
			Expect(lates.Load()).To(BeZero())
		})

		It("Should send what the other Core lacks", func(ctx SpecContext) {
			storeThere(ctx, 10)
			store(ctx, svcframer.WriterModePersistOnly, 10)
			store(ctx, svcframer.WriterModePersistOnly, 12)
			cfg.AskFirst.Add(at(10).Range(at(13)), keys...)
			start(ctx)
			arrive(ctx, 10, 12)
			Expect(asked()).To(BeNumerically(">=", len(keys)))
			Expect(lates.Load()).To(BeNumerically(">", 0))
		})

		It("Should ask only once for the time of a sample", func(ctx SpecContext) {
			storeThere(ctx, 10)
			store(ctx, svcframer.WriterModePersistOnly, 10)
			cfg.AskFirst.Add(at(10).Range(at(11)), keys...)
			start(ctx)
			Eventually(asked).WithTimeout(10 * time.Second).Should(Equal(len(keys)))
			arrive(ctx, 10)
			Expect(from.Framer.DeleteTimeRange(ctx, keys, at(10).Range(at(11)))).
				To(Succeed())
			arrive(ctx)
			before := asked()
			store(ctx, svcframer.WriterModePersistOnly, 10)
			arrive(ctx, 10)
			Expect(asked()).To(Equal(before))
		})

		It("Should keep the time of samples that come after a question", func(
			ctx SpecContext,
		) {
			storeThere(ctx, 10)
			storeThere(ctx, 12)
			store(ctx, svcframer.WriterModePersistOnly, 10)
			cfg.AskFirst.Add(at(10).Range(at(13)), keys...)
			start(ctx)
			Eventually(asked).WithTimeout(10 * time.Second).Should(Equal(len(keys)))
			store(ctx, svcframer.WriterModePersistOnly, 12)
			Eventually(asked).WithTimeout(10 * time.Second).Should(Equal(2 * len(keys)))
			arrive(ctx, 10, 12)
			Expect(lates.Load()).To(BeZero())
		})

		It("Should ask for too much once it holds many times of a channel", func(
			ctx SpecContext,
		) {
			for n := range int64(17) {
				cfg.AskFirst.Add(at(100+10*n).Range(at(101+10*n)), keys...)
			}
			// No time holds this sample, which lies between two of them.
			store(ctx, svcframer.WriterModePersistOnly, 105)
			start(ctx)
			arrive(ctx, 105)
			Expect(asked()).To(Equal(len(keys)))
		})
	})

	It("Should go on when samples land there after an answer", func(ctx SpecContext) {
		store(ctx, svcframer.WriterModePersistStream, 10, 11)
		// The newest sample goes first, so the first question is for 11.
		storeThere(ctx, 11)
		land := sync.OnceFunc(func() { storeThere(ctx, 10) })
		line.onAnswer = func(held []telem.TimeRange) []telem.TimeRange {
			defer GinkgoRecover()
			land()
			return held
		}
		start(ctx)
		arrive(ctx, 10, 11)
	})

	It("Should stop when the other Core refuses samples that it does not hold", func(
		ctx SpecContext,
	) {
		store(ctx, svcframer.WriterModePersistStream, 10, 11)
		storeThere(ctx, 10)
		line.onAnswer = func([]telem.TimeRange) []telem.TimeRange { return nil }
		e := MustSucceed(engine.New(cfg))
		Expect(e.Run(ctx)).To(MatchError(engine.ErrRefused))
		Expect(fills.All()).ToNot(BeEmpty())
	}, SpecTimeout(20*time.Second))

	It("Should send nothing again after a stop", func(ctx SpecContext) {
		store(ctx, svcframer.WriterModePersistStream, 10, 11)
		e, stop := start(ctx)
		arrive(ctx, 10, 11)
		w := open(ctx, svcframer.WriterModePersistStream)
		write(w, 12)
		arrive(ctx, 10, 11, 12)
		stop()
		write(w, 13)
		cfg.Positions = e.State().Positions
		start(ctx)
		write(w, 14)
		arrive(ctx, 10, 11, 12, 13, 14)
		Expect(line.asked).To(BeZero())
	})

	It("Should send nothing twice when it starts while samples come", func(
		ctx SpecContext,
	) {
		// A line that is too slow for a loaded computer would send late spans.
		cfg.MaxLag, cfg.ScanInterval = 5*telem.Second, 6*telem.Second
		w := open(ctx, svcframer.WriterModePersistStream)
		write(w, 1)
		var (
			written = []int64{1}
			stopped = make(chan struct{})
			started = make(chan struct{})
		)
		go func() {
			defer GinkgoRecover()
			defer close(stopped)
			for next := int64(2); ; next++ {
				select {
				case <-started:
					return
				case <-time.After(2 * time.Millisecond):
					write(w, next)
					written = append(written, next)
				}
			}
		}()
		for range 5 {
			e, stop := start(ctx)
			// A stop that cuts a late part can lose an answer, and then the next start
			// asks what the other Core holds.
			Eventually(func(g Gomega) {
				g.Expect(e.State().Positions[keys[0]]).To(
					BeNumerically(">", cfg.Positions[keys[0]]),
				)
				g.Expect(fills.All()).To(BeEmpty())
			}).Should(Succeed())
			stop()
			cfg.Positions = e.State().Positions
		}
		start(ctx)
		close(started)
		Eventually(stopped).Should(BeClosed())
		arrive(ctx, written...)
		Expect(line.asked).To(BeZero())
	})

	It("Should send samples that this Core stores in the time of a delete", func(
		ctx SpecContext,
	) {
		e, stop := start(ctx)
		store(ctx, svcframer.WriterModePersistStream, 10, 11, 12, 13)
		arrive(ctx, 10, 11, 12, 13)
		remove := func() {
			GinkgoHelper()
			Expect(from.Framer.DeleteTimeRange(
				ctx, keys, (11 * telem.SecondTS).Range(20*telem.SecondTS),
			)).To(Succeed())
		}
		By("Storing one while the Engine works")
		remove()
		store(ctx, svcframer.WriterModePersistStream, 12)
		arrive(ctx, 10, 12)
		By("Storing one while the Engine does not work")
		stop()
		remove()
		store(ctx, svcframer.WriterModePersistStream, 11)
		cfg.Positions = e.State().Positions
		start(ctx)
		arrive(ctx, 10, 11)
	})

	It("Should make a delete of this Core beside its own live writer", func(
		ctx SpecContext,
	) {
		start(ctx)
		w := open(ctx, svcframer.WriterModePersistStream)
		write(w, 10, 11, 12)
		arrive(ctx, 10, 11, 12)
		Expect(w.Close()).To(Succeed())
		Expect(from.Framer.DeleteTimeRange(
			ctx, keys, (11 * telem.SecondTS).Range(20*telem.SecondTS),
		)).To(Succeed())
		arrive(ctx, 10)
		Eventually(deletes.All).Should(BeEmpty())
		store(ctx, svcframer.WriterModePersistStream, 21)
		arrive(ctx, 10, 21)
	})

	DescribeTable(
		"Should send samples that an import stores in place of deleted ones",
		func(
			ctx SpecContext, works bool, begin, end int64, imported, held []int64,
		) {
			e, stop := start(ctx)
			store(ctx, svcframer.WriterModePersistStream, 10, 11, 12)
			store(ctx, svcframer.WriterModePersistStream, 30, 31)
			arrive(ctx, 10, 11, 12, 30, 31)
			if !works {
				stop()
			}
			Expect(from.Framer.DeleteTimeRange(ctx, keys, at(begin).Range(at(end)))).
				To(Succeed())
			if works {
				Eventually(deletes.All).Should(BeEmpty())
			}
			// No reader of live samples gets these.
			store(ctx, svcframer.WriterModePersistOnly, imported...)
			if !works {
				cfg.Positions = e.State().Positions
				start(ctx)
			}
			arrive(ctx, held...)
		},
		Entry("at the same times", true, int64(30), int64(40),
			[]int64{30}, []int64{10, 11, 12, 30}),
		Entry("before their time", true, int64(30), int64(40),
			[]int64{25, 26}, []int64{10, 11, 12, 25, 26}),
		Entry("after a delete of all samples", true, int64(0), int64(40),
			[]int64{8, 9}, []int64{8, 9}),
		Entry("before their time, while the Engine does not work", false,
			int64(30), int64(40), []int64{25, 26}, []int64{10, 11, 12, 25, 26}),
	)

	It("Should take the positions back to what a delete left", func(ctx SpecContext) {
		e, _ := start(ctx)
		store(ctx, svcframer.WriterModePersistStream, 10, 11, 30)
		arrive(ctx, 10, 11, 30)
		Eventually(e.State).Should(HaveField("Positions", HaveEach(at(30)+1)))
		Expect(from.Framer.DeleteTimeRange(ctx, keys, at(11).Range(at(20)))).
			To(Succeed())
		Eventually(deletes.All).Should(BeEmpty())
		Expect(e.State().Positions).To(HaveEach(at(30) + 1))
		Expect(from.Framer.DeleteTimeRange(ctx, keys, at(30).Range(at(40)))).
			To(Succeed())
		Eventually(deletes.All).Should(BeEmpty())
		Expect(e.State().Positions).To(HaveEach(at(10) + 1))
	})

	DescribeTable("Should send late samples of one channel where the others have some",
		func(ctx SpecContext, live, copied bool) {
			holds := func(values ...int64) {
				GinkgoHelper()
				Eventually(func(g Gomega) {
					g.Expect(to.Stored(ctx, copies[0])).To(Equal(values))
					g.Expect(fills.All()).To(BeEmpty())
					g.Expect(deletes.All()).To(BeEmpty())
				}).WithTimeout(20 * time.Second).Should(Succeed())
			}
			remove := func() {
				GinkgoHelper()
				Expect(from.Framer.DeleteTimeRange(
					ctx, keys[:1], at(12).Range(at(13)),
				)).To(Succeed())
			}
			if live {
				start(ctx)
			}
			store(ctx, svcframer.WriterModePersistStream, 10, 11, 12, 13, 14)
			if !copied {
				remove()
			}
			if !live {
				start(ctx)
			}
			if copied {
				arrive(ctx, 10, 11, 12, 13, 14)
				remove()
			}
			holds(10, 11, 13, 14)
			storeLate(ctx, keys[:1], 12)
			arrive(ctx, 10, 11, 12, 13, 14)
			store(ctx, svcframer.WriterModePersistStream, 20, 21)
			arrive(ctx, 10, 11, 12, 13, 14, 20, 21)
		},
		Entry("when the copies never held them", false, false),
		Entry("when the copies from before the start lost them", false, true),
		Entry("when the copies of live samples lost them", true, true),
	)

	It("Should send samples older than deleted ones that the copies keep", func(
		ctx SpecContext,
	) {
		cfg.Crosses = crossesNone
		start(ctx)
		store(ctx, svcframer.WriterModePersistStream, 10, 11)
		store(ctx, svcframer.WriterModePersistStream, 30, 31)
		arrive(ctx, 10, 11, 30, 31)
		Expect(
			from.Framer.DeleteTimeRange(ctx, keys, at(30).Range(at(40))),
		).To(Succeed())
		Eventually(deletes.All).WithTimeout(10 * time.Second).Should(BeEmpty())
		store(ctx, svcframer.WriterModePersistOnly, 25, 26)
		arrive(ctx, 10, 11, 25, 26, 30, 31)
		store(ctx, svcframer.WriterModePersistStream, 40, 41)
		arrive(ctx, 10, 11, 25, 26, 30, 31, 40, 41)
	})

	It("Should ask right before a delete which copies must lose the samples", func(
		ctx SpecContext,
	) {
		cfg.Crosses = func(context.Context, channel.Keys) (channel.Keys, error) {
			return keys[:1], nil
		}
		start(ctx)
		store(ctx, svcframer.WriterModePersistStream, 10, 11, 12)
		arrive(ctx, 10, 11, 12)
		Expect(
			from.Framer.DeleteTimeRange(ctx, keys, at(11).Range(at(12))),
		).To(Succeed())
		Eventually(deletes.All).WithTimeout(10 * time.Second).Should(BeEmpty())
		Expect(to.Stored(ctx, copies[0])).To(Equal([]int64{10, 12}))
		Expect(to.Stored(ctx, copies[1])).To(Equal([]int64{10, 11, 12}))
	})

	It("Should make no delete while it cannot tell which copies must lose it", func(
		ctx SpecContext,
	) {
		var knows atomic.Bool
		cfg.Crosses = func(
			_ context.Context,
			keys channel.Keys,
		) (channel.Keys, error) {
			if !knows.Load() {
				return nil, errors.New("the policy cannot be read")
			}
			return keys, nil
		}
		e, _ := start(ctx)
		store(ctx, svcframer.WriterModePersistStream, 10, 11, 12)
		arrive(ctx, 10, 11, 12)
		Expect(
			from.Framer.DeleteTimeRange(ctx, keys, at(11).Range(at(12))),
		).To(Succeed())
		Eventually(func() error { return e.State().Err }).
			Should(MatchError("the policy cannot be read"))
		Expect(to.Stored(ctx, copies[0])).To(Equal([]int64{10, 11, 12}))
		knows.Store(true)
		arrive(ctx, 10, 12)
	})

	It("Should make a delete while a late part waits for live frames", func(
		ctx SpecContext,
	) {
		// No scan opens the live writer again, so only the delete closes it.
		cfg.ScanInterval = telem.Minute
		var (
			inPart, closed, goOn = make(chan struct{}), make(chan struct{}),
				make(chan struct{})
			release = sync.OnceFunc(func() { close(goOn) })
		)
		pause := sync.OnceFunc(func() {
			defer GinkgoRecover()
			close(inPart)
			Eventually(goOn).WithTimeout(time.Minute).Should(BeClosed())
		})
		line.onLate = func(channel.Keys) { pause() }
		line.onLiveClose = sync.OnceFunc(func() { close(closed) })
		store(ctx, svcframer.WriterModePersistStream, 10, 11)
		w := open(ctx, svcframer.WriterModePersistStream)
		e, _ := start(ctx)
		DeferCleanup(release)
		Eventually(inPart).WithTimeout(10 * time.Second).Should(BeClosed())
		Expect(from.Framer.DeleteTimeRange(
			ctx, keys, (10 * telem.SecondTS).Range(11*telem.SecondTS),
		)).To(Succeed())
		Eventually(closed).WithTimeout(10 * time.Second).Should(BeClosed())
		// The delete took the frames from before the close, and takes no later one. The
		// queue drops a frame only while it keeps a newer one, so it holds frames now.
		values := []int64{11}
		Eventually(func() telem.TimeStamp {
			values = append(values, 20+int64(len(values)))
			write(w, values[len(values)-1])
			return e.State().Dropped
		}).WithTimeout(10 * time.Second).WithPolling(50 * time.Millisecond).
			ShouldNot(BeZero())
		release()
		arrive(ctx, values...)
		Expect(deletes.All()).To(BeEmpty())
	})

	It(
		"Should ask for some channels at a time, and make a delete before the rest",
		func(
			ctx SpecContext,
		) {
			keys = append(keys, from.CreateChannels(ctx, engine.MaxAsks)...)
			copies = append(copies, to.CreateChannels(ctx, engine.MaxAsks)...)
			fills.Track(keys)
			deletes.Track(keys)
			for _, key := range keys {
				cfg.Positions[key] = 0
			}
			// No scan opens the live writer again, so only the delete closes it.
			cfg.ScanInterval = telem.Minute
			var (
				closed, goOn = make(chan struct{}), make(chan struct{})
				release      = sync.OnceFunc(func() { close(goOn) })
				waiting      atomic.Int32
			)
			line.onAnswer = func(held []telem.TimeRange) []telem.TimeRange {
				defer GinkgoRecover()
				waiting.Add(1)
				Eventually(goOn).WithTimeout(time.Minute).Should(BeClosed())
				return held
			}
			line.onLiveClose = sync.OnceFunc(func() { close(closed) })
			store(ctx, svcframer.WriterModePersistStream, 10, 11)
			storeThere(ctx, 10, 11)
			start(ctx)
			DeferCleanup(release)
			Eventually(waiting.Load).WithTimeout(20 * time.Second).
				Should(BeEquivalentTo(engine.MaxAsks))
			Expect(from.Framer.DeleteTimeRange(
				ctx, keys, (10 * telem.SecondTS).Range(11*telem.SecondTS),
			)).To(Succeed())
			Eventually(closed).WithTimeout(10 * time.Second).Should(BeClosed())
			// The delete waits for the part once the live writer ended.
			Consistently(waiting.Load).WithTimeout(300 * time.Millisecond).
				Should(BeEquivalentTo(engine.MaxAsks))
			release()
			arrive(ctx, 11)
			line.set(func() { Expect(line.askedBefore[0]).To(Equal(engine.MaxAsks)) })
		},
	)

	It("Should make a delete from before the start", func(ctx SpecContext) {
		store(ctx, svcframer.WriterModePersistStream, 10, 11, 12)
		e, stop := start(ctx)
		arrive(ctx, 10, 11, 12)
		stop()
		cfg.Positions = e.State().Positions
		Expect(from.Framer.DeleteTimeRange(
			ctx, keys, (11 * telem.SecondTS).Range(20*telem.SecondTS),
		)).To(Succeed())
		Expect(deletes.All()).To(HaveExactElements(
			HaveField("Channels", ConsistOf(keys[0], keys[1])),
		))
		start(ctx)
		arrive(ctx, 10)
	})

	It("Should keep the samples that another writer there keeps out", func(
		ctx SpecContext,
	) {
		// Of two writers with one authority, the one that opened first has control.
		operator := MustSucceed(to.Framer.OpenWriter(
			context.WithoutCancel(ctx),
			svcframer.WriterConfig{
				Keys: copies, ControlSubject: control.Subject{Name: "Operator"},
			},
		))
		e, _ := start(ctx)
		w := open(ctx, svcframer.WriterModePersistStream)
		var values []int64
		next := func() {
			values = append(values, 10+int64(len(values)))
			write(w, values[len(values)-1])
		}
		// The operator does not keep out a sample from before the Engine streams.
		Eventually(func() telem.TimeStamp {
			next()
			return e.State().Refused
		}).WithTimeout(10 * time.Second).WithPolling(50 * time.Millisecond).
			ShouldNot(BeZero())
		Expect(operator.Close()).To(Succeed())
		next()
		arrive(ctx, values...)
	})

	It("Should wait without a new start while a writer there holds the time", func(
		ctx SpecContext,
	) {
		w := openOn(ctx, to, copies, svcframer.WriterModePersistStream)
		writeTo(w, copies, 9)
		store(ctx, svcframer.WriterModePersistStream, 10, 11)
		e, _ := start(ctx)
		Eventually(func() error { return e.State().Err }).
			WithTimeout(10 * time.Second).
			Should(MatchError(control.ErrHeld))
		Expect(w.Close()).To(Succeed())
		arrive(ctx, 9, 10, 11)
		Expect(attempts.Load()).To(BeEquivalentTo(1))
	})

	It("Should report the writer that a late sample waits for while live ones go on",
		func(ctx SpecContext) {
			store(ctx, svcframer.WriterModePersistStream, 10)
			store(ctx, svcframer.WriterModePersistStream, 30)
			e, _ := start(ctx)
			arrive(ctx, 10, 30)
			there := openOn(ctx, to, copies, svcframer.WriterModePersistOnly)
			MustSucceed(there.Write(frameFor(there, copies, 20)))
			store(ctx, svcframer.WriterModePersistOnly, 20)
			failure := func() error { return e.State().Err }
			Eventually(failure).WithTimeout(10 * time.Second).
				Should(MatchError(control.ErrHeld))
			w, next := open(ctx, svcframer.WriterModePersistStream), int64(40)
			Consistently(func() error {
				write(w, next)
				next++
				return failure()
			}).WithTimeout(time.Second).WithPolling(50 * time.Millisecond).
				Should(MatchError(control.ErrHeld))
			Expect(there.Close()).To(Succeed())
			Eventually(failure).WithTimeout(10 * time.Second).Should(Succeed())
			Expect(to.Stored(ctx, copies[0])).To(ContainElements(int64(20), int64(40)))
		},
	)

	It("Should report no failure once the other Core has every sample", func(
		ctx SpecContext,
	) {
		store(ctx, svcframer.WriterModePersistStream, 10, 11)
		line.set(func() { line.loseCommits = 1 })
		e, _ := start(ctx)
		arrive(ctx, 10, 11)
		Eventually(func() int {
			line.mu.Lock()
			defer line.mu.Unlock()
			return line.loseCommits
		}).WithTimeout(10 * time.Second).Should(BeZero())
		Eventually(fills.All).WithTimeout(10 * time.Second).Should(BeEmpty())
		Eventually(func() error { return e.State().Err }).
			WithTimeout(10 * time.Second).
			Should(Succeed())
		Consistently(func() error { return e.State().Err }).Should(Succeed())
	})

	It("Should copy the live samples that this Core has no room to store", func(
		ctx SpecContext,
	) {
		source, setFree := testutil.OpenOnDisk(ctx)
		connect(ctx, source, other)
		start(ctx)
		w := open(ctx, svcframer.WriterModePersistStream)
		write(w, 10)
		arrive(ctx, 10)
		setFree(0)
		write(w, 11)
		write(w, 12)
		arrive(ctx, 10, 11, 12)
		setFree(testutil.DiskSize)
		write(w, 13)
		arrive(ctx, 10, 11, 12, 13)
		Expect(from.Stored(ctx, keys[0])).To(Equal([]int64{10, 13}))
	})

	It("Should stream to a Core with a full disk, and fill it once it has room", func(
		ctx SpecContext,
	) {
		target, setFree := testutil.OpenOnDisk(ctx)
		connect(ctx, here, target)
		e, _ := start(ctx)
		w := open(ctx, svcframer.WriterModePersistStream)
		write(w, 10)
		arrive(ctx, 10)
		hear := to.Listen(ctx, copies[0], time.Second)
		setFree(0)
		write(w, 11)
		Eventually(fills.All).ShouldNot(BeEmpty())
		By("Sending live samples while the late ones wait")
		for s := range int64(5) {
			write(w, 12+s)
			hear(12 + s)
			time.Sleep(200 * time.Millisecond)
		}
		Expect(e.State()).To(SatisfyAll(
			HaveField("Unsaved", Not(BeZero())), HaveField("Err", BeNil()),
		))
		Expect(to.Stored(ctx, copies[0])).To(Equal([]int64{10}))
		setFree(testutil.DiskSize)
		write(w, 20)
		arrive(ctx, 10, 11, 12, 13, 14, 15, 16, 20)
	})

	It("Should refuse a configuration without what it needs", func() {
		Expect(engine.New(engine.Config{ScanInterval: telem.Second})).Error().To(
			SatisfyAll(
				MatchError(ContainSubstring("remote")),
				MatchError(ContainSubstring("copies")),
				MatchError(ContainSubstring("give_units")),
				MatchError(ContainSubstring("scan_interval")),
			),
		)
	})

	It("Should move the positions past older samples when no live one comes", func(
		ctx SpecContext,
	) {
		store(ctx, svcframer.WriterModePersistStream, 10, 11)
		e, _ := start(ctx)
		arrive(ctx, 10, 11)
		end := 11*telem.SecondTS + 1
		Eventually(
			func() map[channel.Key]telem.TimeStamp { return e.State().Positions },
		).
			Should(Equal(map[channel.Key]telem.TimeStamp{keys[0]: end, keys[1]: end}))
	})

	It("Should leave out a channel that was deleted there, and copy the others", func(
		ctx SpecContext,
	) {
		_, stop := start(ctx)
		store(ctx, svcframer.WriterModePersistStream, 10, 11)
		arrive(ctx, 10, 11)
		stop()
		deleteThere(ctx, copies[1])
		store(ctx, svcframer.WriterModePersistStream, 20, 21)
		start(ctx)
		w := open(ctx, svcframer.WriterModePersistStream)
		write(w, 30)
		Eventually(func() []int64 { return to.Stored(ctx, copies[0]) }).
			WithTimeout(20 * time.Second).
			Should(Equal([]int64{10, 11, 20, 21, 30}))
		Eventually(fills.All).Should(BeEmpty())
	})

	It("Should copy nothing while the other Core holds no copy", func(
		ctx SpecContext,
	) {
		deleteThere(ctx, copies...)
		e, stop := start(ctx)
		store(ctx, svcframer.WriterModePersistStream, 10)
		Consistently(func() error { return e.State().Err }).Should(Succeed())
		Expect(e.State().Positions).To(Equal(cfg.Positions))
		stop()
	})

	Describe("Averages and extremes", func() {
		// point is a sample of a copy, with its time in ticks.
		type point struct{ At, Value int64 }
		// text is the Value of a point of text.
		const text = -1
		// reduceTo makes each copy hold a of each slot of 4 ticks, such as 10 to 13. A
		// slot is quiet for as long as it takes, so a tick is short.
		reduceTo := func(a telem.Aggregation) {
			slot, aggregation, tick, first = 4, a, 100*telem.Millisecond, 2
			cfg.MaxLag = 20 * telem.Millisecond
			cfg.ScanInterval = 50 * telem.Millisecond
			cfg.QuietTime = 400 * telem.Millisecond
		}
		stored := func(ctx context.Context, key channel.Key) []point {
			GinkgoHelper()
			it := MustSucceed(to.Framer.OpenIterator(ctx, svcframer.IteratorConfig{
				Keys: channel.Keys{key}, Bounds: telem.TimeRangeMax,
			}))
			var points []point
			for ok := it.SeekFirst(); ok && it.Next(svcframer.IteratorAutoSpan); {
				fr := it.Value()
				values, stamps := fr.Get(key).Series, fr.TimeOf(key).Series
				Expect(stamps).To(HaveLen(len(values)))
				for i, s := range values {
					if s.DataType == telem.StringT {
						s = telem.NewSeriesV(
							lo.Times(int(s.Len()), func(int) int64 { return text })...,
						)
					}
					for j, value := range s.Unmarshal[int64]() {
						when := stamps[i].ValueAt[telem.TimeStamp](j)
						points = append(points, point{
							At: int64(when)/int64(tick) - first, Value: value,
						})
					}
				}
			}
			Expect(it.Error()).To(Succeed())
			Expect(it.Close()).To(Succeed())
			return points
		}
		// arriveOn waits until the copy of keys[i] is points, and the Engine owes
		// nothing.
		arriveOn := func(ctx context.Context, i int, points ...point) {
			GinkgoHelper()
			Eventually(func(g Gomega) {
				g.Expect(stored(ctx, copies[i])).To(Equal(points))
				g.Expect(fills.All()).To(BeEmpty())
				g.Expect(deletes.All()).To(BeEmpty())
			}).WithTimeout(20 * time.Second).Should(Succeed())
		}
		arrive := func(ctx context.Context, points ...point) {
			GinkgoHelper()
			for i := range copies {
				arriveOn(ctx, i, points...)
			}
		}
		remove := func(ctx context.Context, keys channel.Keys, start, end int64) {
			GinkgoHelper()
			Expect(from.Framer.DeleteTimeRange(ctx, keys, at(start).Range(at(end)))).
				To(Succeed())
		}
		ticks := func(from, to int64) []int64 { return lo.RangeFrom(from, int(to-from)) }
		setDataType := func(ctx context.Context, dt telem.DataType) {
			GinkgoHelper()
			Expect(from.DB.WithTx(ctx, func(tx gorp.Tx) error {
				_, err := from.Channel.NewWriter(tx).Apply(
					ctx, keys[0], channel.NewSetAction(channel.SetPayload{
						Path: []string{"data_type"}, Value: dt,
					}),
				)
				return err
			})).To(Succeed())
		}
		// storeText stores two samples of text for keys[0].
		storeText := func(ctx context.Context, first, second int64) {
			GinkgoHelper()
			w := openOn(ctx, from, keys[:1], svcframer.WriterModePersistStream)
			MustSucceed(w.Write(svcframer.Frame{}.
				Append(w.Clocks()[keys[0]], telem.NewSeriesV(at(first), at(second))).
				Append(keys[0], telem.NewSeriesV("open", "closed"))))
			Expect(w.Close()).To(Succeed())
		}
		// pointsOf returns the values of samples.
		pointsOf := func(a telem.Aggregation, samples ...int64) []point {
			var points []point
			for _, group := range lo.PartitionBy(
				samples, func(n int64) int64 { return (n + 2) / 4 },
			) {
				first, last := group[0], group[len(group)-1]
				if a == telem.AggregationAverage {
					mean := lo.Sum(group) / int64(len(group))
					points = append(points, point{first, mean})
					continue
				}
				points = append(points, point{first, first})
				if last != first {
					points = append(points, point{last, last})
				}
			}
			return points
		}

		DescribeTable(
			"Should send each slot once it ended, or once its channel is quiet",
			func(
				ctx SpecContext, a telem.Aggregation, ended, quiet, later []point,
			) {
				reduceTo(a)
				// Nothing ends a slot early until the end of the first step.
				cfg.QuietTime = telem.Hour
				e, stop := start(ctx)
				w := open(ctx, svcframer.WriterModePersistStream)
				write(w, 10, 11, 12)
				write(w, 13, 14)
				arrive(ctx, ended...)
				Consistently(func() []point { return stored(ctx, copies[0]) }).
					WithTimeout(300 * time.Millisecond).Should(Equal(ended))
				stop()
				cfg.Positions = e.State().Positions
				cfg.QuietTime = 200 * telem.Millisecond
				start(ctx)
				arrive(ctx, quiet...)
				write(w, 15, 16, 18)
				arrive(ctx, later...)
			},
			Entry("averages", telem.AggregationAverage,
				[]point{{10, 11}},
				[]point{{10, 11}, {14, 14}},
				[]point{{10, 11}, {14, 15}, {18, 18}},
			),
			Entry("extremes", telem.AggregationMinMax,
				[]point{{10, 10}, {13, 13}},
				[]point{{10, 10}, {13, 13}, {14, 14}},
				[]point{{10, 10}, {13, 13}, {14, 14}, {16, 16}, {18, 18}},
			),
		)

		DescribeTable("Should send the slots from before the start",
			func(ctx SpecContext, a telem.Aggregation, points []point) {
				reduceTo(a)
				store(ctx, svcframer.WriterModePersistStream, ticks(10, 15)...)
				store(ctx, svcframer.WriterModePersistStream, ticks(20, 25)...)
				start(ctx)
				arrive(ctx, points...)
			},
			Entry("averages", telem.AggregationAverage,
				[]point{{10, 11}, {14, 14}, {20, 20}, {22, 23}}),
			Entry("extremes", telem.AggregationMinMax, []point{
				{10, 10}, {13, 13}, {14, 14}, {20, 20}, {21, 21}, {22, 22}, {24, 24},
			}),
		)

		It("Should send the value of a quiet channel once", func(ctx SpecContext) {
			reduceTo(telem.AggregationAverage)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 16)...)
			start(ctx)
			arrive(ctx, point{10, 11}, point{14, 14})
			var lives, asked int
			line.set(func() { lives, asked = line.lives, len(line.askedBefore) })
			Consistently(func() (now []int) {
				line.set(func() { now = []int{line.lives, len(line.askedBefore)} })
				return now
			}).WithTimeout(time.Second).Should(Equal([]int{lives, asked}))
			Expect(attempts.Load()).To(BeEquivalentTo(1))
		})

		It("Should keep the positions at the start of the last slot", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			cfg.QuietTime = telem.Hour
			e, stop := start(ctx)
			w := open(ctx, svcframer.WriterModePersistStream)
			position := func() telem.TimeStamp { return e.State().Positions[keys[0]] }
			write(w, ticks(10, 15)...)
			arrive(ctx, point{10, 11})
			Eventually(position).Should(Equal(at(14)))
			write(w, ticks(15, 19)...)
			arrive(ctx, point{10, 11}, point{14, 15})
			Eventually(position).Should(Equal(at(18)))
			stop()
			cfg.Positions = e.State().Positions
			cfg.QuietTime = 200 * telem.Millisecond
			e, _ = start(ctx)
			arrive(ctx, point{10, 11}, point{14, 15}, point{18, 18})
			Eventually(position).Should(Equal(at(18) + 1))
		})

		It("Should go on inside a slot after a stop", func(ctx SpecContext) {
			reduceTo(telem.AggregationAverage)
			cfg.QuietTime = telem.Hour
			e, stop := start(ctx)
			w := open(ctx, svcframer.WriterModePersistStream)
			write(w, ticks(10, 16)...)
			arrive(ctx, point{10, 11})
			stop()
			cfg.Positions = e.State().Positions
			write(w, 16)
			start(ctx)
			write(w, ticks(17, 23)...)
			arrive(ctx, point{10, 11}, point{14, 15}, point{18, 19})
		})

		It("Should send each slot once when a cut loses the answers", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			line.loseCommits = 3
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 18)...)
			start(ctx)
			w := open(ctx, svcframer.WriterModePersistStream)
			write(w, ticks(20, 25)...)
			arrive(ctx, point{10, 11}, point{14, 15}, point{20, 20}, point{22, 23})
			Expect(attempts.Load()).To(BeNumerically(">", 1))
		})

		DescribeTable(
			"Should make the slots again that a delete cuts",
			func(ctx SpecContext, a telem.Aggregation, begin, end int64, points []point) {
				reduceTo(a)
				store(ctx, svcframer.WriterModePersistStream, ticks(10, 30)...)
				start(ctx)
				before := []point{{10, 11}, {14, 15}, {18, 19}, {22, 23}, {26, 27}}
				if a == telem.AggregationMinMax {
					before = lo.Map(
						[]int64{10, 13, 14, 17, 18, 21, 22, 25, 26, 29},
						func(s int64, _ int) point { return point{s, s} },
					)
				}
				arrive(ctx, before...)
				remove(ctx, keys, begin, end)
				arrive(ctx, points...)
			},
			Entry(
				"averages at both ends",
				telem.AggregationAverage,
				int64(12),
				int64(20),
				[]point{{10, 10}, {20, 20}, {22, 23}, {26, 27}},
			),
			Entry(
				"extremes at both ends",
				telem.AggregationMinMax,
				int64(12),
				int64(20),
				[]point{
					{10, 10},
					{11, 11},
					{20, 20},
					{21, 21},
					{22, 22},
					{25, 25},
					{26, 26},
					{29, 29},
				},
			),
			Entry("one average inside", telem.AggregationAverage, int64(24), int64(26),
				[]point{{10, 11}, {14, 15}, {18, 19}, {22, 22}, {26, 27}}),
			Entry("the last average", telem.AggregationAverage, int64(28), int64(40),
				[]point{{10, 11}, {14, 15}, {18, 19}, {22, 23}, {26, 26}}),
			Entry("the first average", telem.AggregationAverage, int64(0), int64(13),
				[]point{{13, 13}, {14, 15}, {18, 19}, {22, 23}, {26, 27}}),
			Entry("all of them", telem.AggregationAverage, int64(0), int64(40), nil),
		)

		It("Should go on after a delete of the newest samples", func(ctx SpecContext) {
			reduceTo(telem.AggregationAverage)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 20)...)
			start(ctx)
			arrive(ctx, point{10, 11}, point{14, 15}, point{18, 18})
			remove(ctx, keys, 15, 40)
			arrive(ctx, point{10, 11}, point{14, 14})
			// The new samples are older than some that the copies had.
			store(ctx, svcframer.WriterModePersistStream, ticks(16, 21)...)
			arrive(ctx, point{10, 11}, point{14, 15}, point{18, 19})
		})

		It("Should make a delete from before the start", func(ctx SpecContext) {
			reduceTo(telem.AggregationAverage)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 20)...)
			e, stop := start(ctx)
			arrive(ctx, point{10, 11}, point{14, 15}, point{18, 18})
			stop()
			cfg.Positions = e.State().Positions
			remove(ctx, keys, 12, 15)
			store(ctx, svcframer.WriterModePersistStream, 14)
			start(ctx)
			arrive(ctx, point{10, 10}, point{14, 15}, point{18, 18})
		})

		It("Should make the last slot again when more of it comes late", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 14)...)
			store(ctx, svcframer.WriterModePersistStream, ticks(30, 34)...)
			start(ctx)
			arrive(ctx, point{10, 11}, point{30, 31})
			w := open(ctx, svcframer.WriterModePersistOnly)
			write(w, 20, 21)
			arrive(ctx, point{10, 11}, point{20, 20}, point{30, 31})
			write(w, 22, 23)
			arrive(ctx,
				point{10, 11}, point{20, 20}, point{22, 22}, point{30, 31})
			write(w, 25)
			arrive(ctx,
				point{10, 11}, point{20, 20}, point{22, 23}, point{30, 31})
		})

		DescribeTable("Should make a slot again for a late sample in a hole of it",
			func(ctx SpecContext, after bool, begin, came int64, cut ...point) {
				reduceTo(telem.AggregationAverage)
				store(ctx, svcframer.WriterModePersistStream, ticks(10, 20)...)
				whole := []point{{10, 11}, {14, 15}, {18, 18}}
				if after {
					start(ctx)
					arrive(ctx, whole...)
				}
				remove(ctx, keys, begin, begin+2)
				if !after {
					start(ctx)
				}
				arrive(ctx, cut...)
				store(ctx, svcframer.WriterModePersistOnly, came)
				arrive(ctx, whole...)
				Expect(attempts.Load()).To(BeEquivalentTo(1))
			},
			Entry("from before the start", false, int64(12), int64(12),
				point{10, 10}, point{14, 15}, point{18, 18}),
			Entry("that a delete made", true, int64(16), int64(16),
				point{10, 11}, point{14, 14}, point{18, 18}),
		)

		DescribeTable("Should make a slot again that two writers divided late",
			func(ctx SpecContext, running bool) {
				reduceTo(telem.AggregationAverage)
				// The late spans of the two writers must go out in two parts.
				tick = telem.Second
				store(ctx, svcframer.WriterModePersistStream, ticks(10, 26)...)
				before := []point{{10, 11}, {14, 15}, {18, 19}, {22, 23}}
				if !running {
					remove(ctx, keys, 14, 16)
				}
				e, stop := start(ctx)
				if running {
					arrive(ctx, before...)
					remove(ctx, keys, 14, 16)
				}
				arrive(ctx, point{10, 11}, point{16, 16}, point{18, 19}, point{22, 23})
				stop()
				cfg.Positions = e.State().Positions
				store(ctx, svcframer.WriterModePersistOnly, 14)
				store(ctx, svcframer.WriterModePersistOnly, 15)
				start(ctx)
				arrive(ctx, before...)
			},
			Entry("in a hole from before the start", false),
			Entry("in a hole that a delete made", true),
		)

		DescribeTable(
			"Should send a late sample of another clock into a hole of a slot",
			func(
				ctx SpecContext,
				a telem.Aggregation,
				hole int64,
				holed int,
				copied bool,
				points ...point,
			) {
				reduceTo(a)
				store(ctx, svcframer.WriterModePersistStream, ticks(10, 22)...)
				whole := pointsOf(a, ticks(10, 22)...)
				if copied {
					start(ctx)
					arrive(ctx, whole...)
				}
				remove(ctx, keys[:holed], hole, hole+1)
				if !copied {
					start(ctx)
				}
				for i := range copies {
					if i >= holed {
						arriveOn(ctx, i, whole...)
					} else {
						arriveOn(ctx, i, points...)
					}
				}
				storeLate(ctx, keys[:holed], hole)
				// The late sample has a clock of its own, and so a value of its own.
				at := slices.IndexFunc(
					points,
					func(p point) bool { return p.At > hole },
				)
				arriveOn(ctx, 0, slices.Insert(points, at, point{hole, hole})...)
				Expect(attempts.Load()).To(BeEquivalentTo(1))
			},
			Entry(
				"of all channels of a clock",
				telem.AggregationAverage,
				int64(14),
				2,
				false,
				point{10, 11},
				point{15, 16},
				point{18, 19},
			),
			Entry("of all channels of a clock, whose copies lost it",
				telem.AggregationAverage, int64(14), 2, true,
				point{10, 11}, point{15, 16}, point{18, 19}),
			Entry("of one channel", telem.AggregationAverage, int64(14), 1, false,
				point{10, 11}, point{15, 16}, point{18, 19}),
			Entry(
				"of one channel, whose copy lost it",
				telem.AggregationAverage,
				int64(14),
				1,
				true,
				point{10, 11},
				point{15, 16},
				point{18, 19},
			),
			Entry("of the first tick of the last slot", telem.AggregationAverage,
				int64(18), 2, true, point{10, 11}, point{14, 15}, point{19, 20}),
			Entry("with extremes", telem.AggregationMinMax, int64(14), 2, false,
				point{10, 10}, point{13, 13}, point{15, 15}, point{17, 17},
				point{18, 18}, point{21, 21}),
		)

		DescribeTable("Should keep a value in a hole where the copy keeps deleted ones",
			func(ctx SpecContext, hole int64, late bool, values ...point) {
				reduceTo(telem.AggregationAverage)
				deletes.Track(nil)
				storeThere(ctx, hole)
				if late {
					store(ctx, svcframer.WriterModePersistStream, ticks(10, 22)...)
					remove(ctx, keys, hole, hole+1)
					start(ctx)
				} else {
					cfg.QuietTime = telem.Hour
					start(ctx)
					// No value goes out before the delete.
					there := openOn(ctx, to, copies, svcframer.WriterModePersistOnly)
					MustSucceed(there.Write(frameFor(there, copies, 11)))
					w := open(ctx, svcframer.WriterModePersistStream)
					write(w, ticks(10, 16)...)
					// Storage keeps what is not durable yet, so one try can be too
					// early.
					Eventually(func(g Gomega) {
						remove(ctx, keys, hole, hole+1)
						left := HaveExactElements(lo.Without(ticks(10, 16), hole))
						for _, key := range keys {
							g.Expect(from.Stored(ctx, key)).To(left)
						}
					}).WithTimeout(10 * time.Second).Should(Succeed())
					// A try that found the samples before the delete takes the value in
					// the hole as one that it makes again.
					Eventually(func() telem.TimeRange {
						var last telem.TimeRange
						line.set(func() { last = line.lastDelete })
						return last
					}).WithTimeout(10 * time.Second).Should(SatisfyAll(
						Not(BeZero()),
						Not(Satisfy(func(tr telem.TimeRange) bool {
							return tr.ContainsStamp(at(hole))
						})),
					))
					Expect(there.Close()).To(Succeed())
					write(w, ticks(16, 23)...)
				}
				arrive(ctx, values...)
				if late {
					Expect(attempts.Load()).To(BeEquivalentTo(1))
				}
			},
			Entry("beside late samples", int64(14), true,
				point{10, 11}, point{14, 14}, point{15, 16}, point{18, 19}),
			Entry("beside new samples", int64(14), false,
				point{10, 11}, point{14, 14}, point{15, 16}, point{18, 19}),
			Entry("after a slot, beside late samples", int64(13), true,
				point{10, 11}, point{13, 13}, point{14, 15}, point{18, 19}),
			Entry("after a slot, beside new samples", int64(13), false,
				point{10, 11}, point{13, 13}, point{14, 15}, point{18, 19}),
		)

		It("Should leave out late samples where the copy keeps deleted ones", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			deletes.Track(nil)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 30)...)
			start(ctx)
			all := []point{{10, 11}, {14, 15}, {18, 19}, {22, 23}, {26, 27}}
			arrive(ctx, all...)
			remove(ctx, keys, 14, 18)
			store(ctx, svcframer.WriterModePersistOnly, 15)
			arrive(ctx, all...)
			store(ctx, svcframer.WriterModePersistOnly, 5)
			arrive(ctx, append([]point{{5, 5}}, all...)...)
			Expect(attempts.Load()).To(BeEquivalentTo(1))
		})

		It("Should leave out samples from before the start of the copy", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 14)...)
			store(ctx, svcframer.WriterModePersistStream, ticks(20, 30)...)
			cfg.Start = at(25)
			fills.Start(cfg.Start)
			cfg.Positions = map[channel.Key]telem.TimeStamp{
				keys[0]: cfg.Start, keys[1]: cfg.Start,
			}
			start(ctx)
			arrive(ctx, point{25, 25}, point{26, 27})
			remove(ctx, keys, 0, 40)
			arrive(ctx)
			store(ctx, svcframer.WriterModePersistOnly, ticks(22, 28)...)
			arrive(ctx, point{25, 25}, point{26, 26})
		})

		DescribeTable(
			"Should send samples that came in place of the newest ones",
			func(ctx SpecContext, cuts, came []int64, points []point) {
				reduceTo(telem.AggregationAverage)
				store(ctx, svcframer.WriterModePersistStream, ticks(10, 20)...)
				store(ctx, svcframer.WriterModePersistStream, ticks(30, 34)...)
				start(ctx)
				before := []point{{10, 11}, {14, 15}, {18, 18}}
				arrive(ctx, append(before, point{30, 31})...)
				for i := range len(cuts) - 1 {
					remove(ctx, keys, cuts[i], cuts[i+1])
					Eventually(deletes.All).Should(BeEmpty())
				}
				arrive(ctx, before...)
				store(ctx, svcframer.WriterModePersistOnly, came...)
				arrive(ctx, append(before, points...)...)
			},
			Entry("older than the deleted ones", []int64{30, 40},
				[]int64{25, 26, 27, 28}, []point{{25, 25}, {26, 27}}),
			Entry("at the times of two deletes", []int64{30, 32, 40},
				[]int64{30, 31, 32, 33}, []point{{30, 31}}),
		)

		It("Should ask right before a delete which copies must lose the samples", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			cfg.Crosses = func(context.Context, channel.Keys) (channel.Keys, error) {
				return keys[:1], nil
			}
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 14)...)
			store(ctx, svcframer.WriterModePersistStream, ticks(30, 34)...)
			start(ctx)
			arrive(ctx, point{10, 11}, point{30, 31})
			remove(ctx, keys, 10, 20)
			arriveOn(ctx, 0, point{30, 31})
			arriveOn(ctx, 1, point{10, 11}, point{30, 31})
		})

		It("Should send samples older than deleted ones that the copy keeps", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			cfg.Crosses = crossesNone
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 14)...)
			store(ctx, svcframer.WriterModePersistStream, ticks(30, 34)...)
			start(ctx)
			arrive(ctx, point{10, 11}, point{30, 31})
			remove(ctx, keys, 30, 40)
			Eventually(deletes.All).Should(BeEmpty())
			store(ctx, svcframer.WriterModePersistOnly, ticks(25, 29)...)
			arrive(ctx, point{10, 11}, point{25, 25}, point{26, 27}, point{30, 31})
			store(ctx, svcframer.WriterModePersistStream, ticks(42, 46)...)
			arrive(ctx, point{10, 11}, point{25, 25}, point{26, 27}, point{30, 31},
				point{42, 43})
		})

		It(
			"Should send the first text of each slot where a channel changes to text and back",
			func(
				ctx SpecContext,
			) {
				reduceTo(telem.AggregationAverage)
				start(ctx)
				store(ctx, svcframer.WriterModePersistStream, 10, 11, 12)
				setDataType(ctx, telem.StringT)
				storeText(ctx, 20, 21)
				setDataType(ctx, telem.Int64T)
				store(ctx, svcframer.WriterModePersistStream, 30, 31)
				arriveOn(ctx, 0, point{10, 11}, point{20, text}, point{30, 30})
				arriveOn(ctx, 1, point{10, 11}, point{30, 30})
				Expect(attempts.Load()).To(BeEquivalentTo(1))
			},
		)

		It("Should send late samples while new ones take longer than a scan", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			line.set(func() { line.delay = 2 * cfg.ScanInterval.Duration() })
			start(ctx)
			w := open(ctx, svcframer.WriterModePersistStream)
			next := int64(20)
			more := func() {
				write(w, ticks(next, next+4)...)
				next += 4
			}
			crossed := func() []point {
				more()
				return stored(ctx, copies[0])
			}
			Eventually(crossed).WithTimeout(10 * time.Second).ShouldNot(BeEmpty())
			store(ctx, svcframer.WriterModePersistOnly, 10)
			Eventually(crossed).WithTimeout(10 * time.Second).
				Should(ContainElement(point{10, 10}))
		})

		It("Should make a slot again that a cut left without its value", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 18)...)
			start(ctx)
			arrive(ctx, point{10, 11}, point{14, 15})
			line.set(func() { line.loseLates = 1 })
			remove(ctx, keys, 10, 11)
			arrive(ctx, point{11, 12}, point{14, 15})
			Expect(attempts.Load()).To(BeEquivalentTo(2))
		})

		DescribeTable("Should keep the value of a slot whose samples leave this Core "+
			"between the delete there and the write",
			func(ctx SpecContext, a telem.Aggregation, before, after []point) {
				reduceTo(a)
				store(
					ctx,
					svcframer.WriterModePersistStream,
					10,
					11,
					13,
					14,
					15,
					16,
					17,
				)
				store(ctx, svcframer.WriterModePersistStream, 18)
				start(ctx)
				arrive(ctx, before...)
				expire := sync.OnceFunc(func() {
					defer GinkgoRecover()
					Expect(from.Framer.ExpireTimeRange(ctx, keys, at(0).Range(at(18)))).
						To(Succeed())
				})
				line.set(func() { line.onLate = func(channel.Keys) { expire() } })
				remove(ctx, keys, 10, 11)
				arrive(ctx, after...)
			},
			Entry("as averages", telem.AggregationAverage,
				[]point{{10, 11}, {14, 15}, {18, 18}},
				[]point{{11, 12}, {14, 15}, {18, 18}}),
			Entry("as extremes", telem.AggregationMinMax,
				[]point{{10, 10}, {13, 13}, {14, 14}, {17, 17}, {18, 18}},
				[]point{{11, 11}, {13, 13}, {14, 14}, {17, 17}, {18, 18}}),
			Entry("as first samples", telem.AggregationDecimate,
				[]point{{10, 10}, {14, 14}, {18, 18}},
				[]point{{11, 11}, {14, 14}, {18, 18}}),
		)

		// A sender of averages also makes the deletes, so none can wait for its parts.
		It("Should write a slot again though a delete waits for the part", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationDecimate)
			store(ctx, svcframer.WriterModePersistStream, 10, 11, 13, 14)
			store(ctx, svcframer.WriterModePersistStream, 18)
			start(ctx)
			arrive(ctx, point{10, 10}, point{14, 14}, point{18, 18})
			leaveLate(ctx, 18, 18)
			remove(ctx, keys, 10, 11)
			arrive(ctx, point{11, 11}, point{14, 14}, point{70, 70})
		})

		DescribeTable("Should send each value once when they do not fit in memory",
			func(ctx SpecContext, late bool) {
				reduceTo(telem.AggregationAverage)
				const count = 1_600_000
				slot, tick, first = 2, telem.Microsecond, 0
				if late {
					oweOld(ctx, ticks(0, count)...)
					cfg.Asked.Add(keys...)
					start(ctx)
				} else {
					store(ctx, svcframer.WriterModePersistStream, 0, 1)
					start(ctx)
					arrive(ctx, point{0, 0})
					store(ctx, svcframer.WriterModePersistStream, ticks(2, count)...)
				}
				expected := lo.RangeWithSteps[int64](0, count, 2)
				Eventually(func(g Gomega) {
					g.Expect(fills.All()).To(BeEmpty())
					for _, key := range copies {
						g.Expect(slices.Equal(to.Stored(ctx, key), expected)).
							To(BeTrue())
					}
				}).WithTimeout(60 * time.Second).WithPolling(time.Second).
					Should(Succeed())
				store(ctx, svcframer.WriterModePersistStream, count, count+1)
				expected = append(expected, count)
				Eventually(func() bool {
					return slices.Equal(to.Stored(ctx, copies[0]), expected)
				}).WithTimeout(20 * time.Second).WithPolling(time.Second).
					Should(BeTrue())
				Expect(attempts.Load()).To(BeEquivalentTo(1))
			},
			Entry("as late values", true),
			Entry("as new values", false),
		)

		DescribeTable("Should fill the time before its start with no delete",
			func(ctx SpecContext, a telem.Aggregation, value point) {
				reduceTo(a)
				since = 22
				storeThere(ctx, 10, 11, 12)
				storeThere(ctx, 30)
				store(ctx, svcframer.WriterModePersistOnly, 30)
				for _, key := range keys {
					cfg.Positions[key] = at(30) + 1
				}
				fills.Start(0)
				start(ctx)
				By(
					"Storing late samples in a slot with samples there, and in an empty one",
				)
				store(ctx, svcframer.WriterModePersistOnly, 13, 15, 17)
				arrive(
					ctx,
					point{10, 10},
					point{11, 11},
					point{12, 12},
					point{13, 13},
					value,
					point{30, 30},
				)
				line.set(func() { Expect(line.lastDelete).To(BeZero()) })
			},
			Entry("as averages", telem.AggregationAverage, point{15, 16}),
			Entry("as first samples", telem.AggregationDecimate, point{15, 15}),
		)

		It("Should make a slot again that a delete cuts while it goes out", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 18)...)
			start(ctx)
			arrive(ctx, point{10, 11}, point{14, 15})
			line.set(func() {
				line.onLate = func(channel.Keys) {
					defer GinkgoRecover()
					line.set(func() { line.onLate = nil })
					remove(ctx, keys, 11, 12)
				}
			})
			remove(ctx, keys, 10, 11)
			arrive(ctx, point{12, 12}, point{14, 15})
			Expect(attempts.Load()).To(BeEquivalentTo(1))
		})

		It("Should send new values while a writer there holds the time of a late one",
			func(ctx SpecContext) {
				reduceTo(telem.AggregationAverage)
				store(ctx, svcframer.WriterModePersistStream, ticks(10, 14)...)
				store(ctx, svcframer.WriterModePersistStream, ticks(30, 34)...)
				e, _ := start(ctx)
				arrive(ctx, point{10, 11}, point{30, 31})
				there := openOn(ctx, to, copies, svcframer.WriterModePersistOnly)
				MustSucceed(there.Write(frameFor(there, copies, 20)))
				store(ctx, svcframer.WriterModePersistOnly, 20, 21)
				Eventually(e.State).WithTimeout(5 * time.Second).
					Should(HaveField("Err", MatchError(control.ErrHeld)))
				store(ctx, svcframer.WriterModePersistStream, ticks(42, 46)...)
				Eventually(func() []point { return stored(ctx, copies[0]) }).
					WithTimeout(10 * time.Second).
					Should(ContainElement(point{42, 43}))
				Expect(fills.All()).ToNot(BeEmpty())
				Expect(there.Close()).To(Succeed())
				arrive(ctx, point{10, 11}, point{20, 20}, point{30, 31}, point{42, 43})
				Expect(attempts.Load()).To(BeEquivalentTo(1))
			},
		)

		// hold makes a writer hold the time of a tick of the first copy.
		hold := func(ctx context.Context, tick int64) *svcframer.Writer {
			GinkgoHelper()
			w := openOn(ctx, to, copies[:1], svcframer.WriterModePersistOnly)
			MustSucceed(w.Write(frameFor(w, copies[:1], tick)))
			return w
		}
		// goesOn waits until the copy that no writer holds is points.
		goesOn := func(ctx context.Context, points ...point) {
			GinkgoHelper()
			Eventually(func() []point { return stored(ctx, copies[1]) }).
				WithTimeout(10 * time.Second).
				Should(Equal(points))
		}

		It("Should send new values of the channels that no writer there holds", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			e, _ := start(ctx)
			there := hold(ctx, 11)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 14)...)
			goesOn(ctx, point{10, 11})
			Eventually(func() error { return e.State().Err }).
				Should(MatchError(control.ErrHeld))
			store(ctx, svcframer.WriterModePersistStream, ticks(22, 26)...)
			goesOn(ctx, point{10, 11}, point{22, 23})
			Expect(there.Close()).To(Succeed())
			arrive(ctx, point{10, 11}, point{22, 23})
			Expect(attempts.Load()).To(BeEquivalentTo(1))
		})

		It("Should send the values that a writer there held up once it ends", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			// Only another look at the same samples can send them.
			cfg.QuietTime = telem.Hour
			start(ctx)
			there := hold(ctx, 11)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 19)...)
			goesOn(ctx, point{10, 11}, point{14, 15})
			Expect(there.Close()).To(Succeed())
			arrive(ctx, point{10, 11}, point{14, 15})
			Expect(attempts.Load()).To(BeEquivalentTo(1))
		})

		It("Should send late values of the channels that no writer there holds", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			store(ctx, svcframer.WriterModePersistStream, ticks(30, 34)...)
			start(ctx)
			arrive(ctx, point{30, 31})
			there := hold(ctx, 20)
			store(ctx, svcframer.WriterModePersistOnly, 20, 21)
			goesOn(ctx, point{20, 20}, point{30, 31})
			store(ctx, svcframer.WriterModePersistOnly, 3, 5)
			goesOn(ctx, point{3, 4}, point{20, 20}, point{30, 31})
			Expect(there.Close()).To(Succeed())
			arrive(ctx, point{3, 4}, point{20, 20}, point{30, 31})
			Expect(attempts.Load()).To(BeEquivalentTo(1))
		})

		It("Should send late first samples of the channels that no writer there holds",
			func(ctx SpecContext) {
				reduceTo(telem.AggregationDecimate)
				store(ctx, svcframer.WriterModePersistStream, 30, 31)
				start(ctx)
				arrive(ctx, point{30, 30})
				there := hold(ctx, 20)
				store(ctx, svcframer.WriterModePersistOnly, 20, 21)
				goesOn(ctx, point{20, 20}, point{30, 30})
				Expect(there.Close()).To(Succeed())
				arrive(ctx, point{20, 20}, point{30, 30})
				Expect(attempts.Load()).To(BeEquivalentTo(1))
			},
		)

		It("Should make the deletes of the channels that no writer there holds", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			for _, first := range []int64{10, 22, 30} {
				store(ctx, svcframer.WriterModePersistStream, ticks(first, first+4)...)
			}
			start(ctx)
			arrive(ctx, point{10, 11}, point{22, 23}, point{30, 31})
			there := hold(ctx, 24)
			remove(ctx, keys, 22, 26)
			goesOn(ctx, point{10, 11}, point{30, 31})
			remove(ctx, keys, 10, 14)
			goesOn(ctx, point{30, 31})
			Expect(there.Close()).To(Succeed())
			arrive(ctx, point{30, 31})
			Expect(attempts.Load()).To(BeEquivalentTo(1))
		})

		DescribeTable(
			"Should keep the value of a quiet slot that lost samples here",
			func(ctx SpecContext, expires bool) {
				reduceTo(telem.AggregationAverage)
				w := open(ctx, svcframer.WriterModePersistStream)
				write(w, ticks(10, 16)...)
				start(ctx)
				arrive(ctx, point{10, 11}, point{14, 14})
				gone := at(14).Range(at(15))
				// Storage keeps what is not durable yet, so one try can be too early.
				Eventually(func(g Gomega) {
					if expires {
						g.Expect(from.Framer.ExpireTimeRange(ctx, keys, gone)).
							To(Succeed())
					} else {
						deletes.Track(nil)
						remove(ctx, keys, 14, 15)
					}
					for _, key := range keys {
						g.Expect(from.Channel.TimesWithData(ctx, key, gone)).
							To(BeEmpty())
					}
				}).WithTimeout(10 * time.Second).Should(Succeed())
				write(w, 16, 17)
				arrive(ctx, point{10, 11}, point{14, 14}, point{15, 16})
			},
			Entry("to cleanup rules", true),
			Entry("to a delete, where the copy keeps deleted samples", false),
		)

		DescribeTable("Should go on inside a slot with another setting",
			func(
				ctx SpecContext, size int64, a telem.Aggregation, points ...point,
			) {
				reduceTo(telem.AggregationAverage)
				w := open(ctx, svcframer.WriterModePersistStream)
				write(w, ticks(10, 16)...)
				e, stop := start(ctx)
				arrive(ctx, point{10, 11}, point{14, 14})
				stop()
				cfg.Positions = e.State().Positions
				slot, aggregation = size, a
				start(ctx)
				write(w, 16, 17)
				arrive(ctx, points...)
			},
			Entry("of smaller slots", int64(2), telem.AggregationAverage,
				point{10, 11}, point{14, 14}, point{16, 16}),
			Entry("of larger slots", int64(8), telem.AggregationAverage,
				point{10, 11}, point{14, 15}),
			Entry("of extremes", int64(4), telem.AggregationMinMax,
				point{10, 11}, point{14, 14}, point{17, 17}),
		)

		DescribeTable("Should keep the samples from before a slot",
			func(ctx SpecContext, stopped, other bool) {
				reduceTo(telem.AggregationAverage)
				slot = 0
				w := open(ctx, svcframer.WriterModePersistStream)
				write(w, ticks(10, 18)...)
				before := lo.Map(ticks(10, 18), func(n int64, _ int) point {
					return point{n, n}
				})
				e, stop := start(ctx)
				arrive(ctx, before...)
				stop()
				cfg.Positions = e.State().Positions
				slot, since = 4, 18
				if other {
					Expect(w.Close()).To(Succeed())
					w = open(ctx, svcframer.WriterModePersistStream)
				}
				if stopped {
					write(w, ticks(18, 23)...)
					start(ctx)
				} else {
					start(ctx)
					write(w, ticks(18, 23)...)
				}
				arrive(ctx, append(before, point{18, 19}, point{22, 22})...)
			},
			Entry("when more come while it is stopped", true, false),
			Entry("when more come after its start", false, false),
			Entry("when another writer stores more while it is stopped", true, true),
			Entry("when another writer stores more after its start", false, true),
		)

		It("Should keep there what cleanup rules delete here", func(ctx SpecContext) {
			reduceTo(telem.AggregationAverage)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 18)...)
			w := open(ctx, svcframer.WriterModePersistStream)
			write(w, ticks(30, 34)...)
			start(ctx)
			arrive(ctx, point{10, 11}, point{14, 15}, point{30, 31})
			Expect(from.Framer.ExpireTimeRange(ctx, keys, at(12).Range(at(25)))).
				To(Succeed())
			// Both late samples change slots, with the emptied time between them.
			store(ctx, svcframer.WriterModePersistOnly, 9)
			store(ctx, svcframer.WriterModePersistOnly, 26)
			remove(ctx, keys, 11, 12)
			arrive(ctx,
				point{9, 9}, point{10, 10}, point{14, 15}, point{26, 26}, point{30, 31},
			)
		})

		It("Should send what an import stores after the newest samples went here", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 18)...)
			store(ctx, svcframer.WriterModePersistStream, ticks(30, 34)...)
			start(ctx)
			arrive(ctx, point{10, 11}, point{14, 15}, point{30, 31})
			Expect(from.Framer.ExpireTimeRange(ctx, keys, at(30).Range(at(40)))).
				To(Succeed())
			store(ctx, svcframer.WriterModePersistOnly, ticks(22, 26)...)
			arrive(ctx,
				point{10, 11}, point{14, 15}, point{22, 23}, point{30, 31},
			)
		})

		DescribeTable(
			"Should keep the value of a slot that lost samples",
			func(ctx SpecContext, more []int64, points ...point) {
				reduceTo(telem.AggregationAverage)
				store(ctx, svcframer.WriterModePersistStream, ticks(10, 18)...)
				start(ctx)
				arrive(ctx, point{10, 11}, point{14, 15})
				Expect(from.Framer.ExpireTimeRange(ctx, keys, at(16).Range(at(18)))).
					To(Succeed())
				Expect(from.Stored(ctx, keys[0])).To(Equal(ticks(10, 16)))
				Consistently(stored).WithArguments(ctx, copies[0]).
					WithTimeout(time.Second).
					Should(Equal([]point{{10, 11}, {14, 15}}))
				// The newest slot arrives after the engine has handled the loss.
				store(ctx, svcframer.WriterModePersistStream, more...)
				// A value is away for a moment while the Engine makes its slot again.
				Eventually(stored).WithArguments(ctx, copies[0]).
					WithTimeout(20 * time.Second).WithPolling(20 * time.Millisecond).
					MustPassRepeatedly(50).
					Should(Equal(points))
			},
			Entry("when more come after the lost ones", ticks(18, 20),
				point{10, 11}, point{14, 15}, point{18, 18}),
			Entry("when more come in the time of the lost ones", ticks(16, 18),
				point{10, 11}, point{14, 15}),
		)

		It("Should give a channel the times of its own samples", func(ctx SpecContext) {
			reduceTo(telem.AggregationAverage)
			w := open(ctx, svcframer.WriterModePersistStream)
			write(w, ticks(10, 20)...)
			// The channels keep one clock, and only the first has all of its samples. A
			// delete leaves what the open writer has not made durable yet.
			Eventually(func(g Gomega) {
				remove(ctx, keys[1:], 12, 13)
				remove(ctx, keys[1:], 14, 15)
				remove(ctx, keys[1:], 18, 19)
				g.Expect(from.Stored(ctx, keys[1])).
					To(Equal([]int64{10, 11, 13, 15, 16, 17, 19}))
			}).WithTimeout(20 * time.Second).Should(Succeed())
			start(ctx)
			arriveOn(ctx, 0, point{10, 11}, point{14, 15}, point{18, 18})
			arriveOn(ctx, 1, point{10, 11}, point{15, 16}, point{19, 19})
			write(w, ticks(20, 27)...)
			arriveOn(ctx, 0, []point{
				{10, 11}, {14, 15}, {18, 19}, {22, 23}, {26, 26},
			}...)
			arriveOn(ctx, 1, []point{
				{10, 11}, {15, 16}, {19, 20}, {22, 23}, {26, 26},
			}...)
		})

		DescribeTable(
			"Should give a channel its own samples in a long read",
			func(ctx SpecContext, a telem.Aggregation, holed int, start0, end0 int64) {
				reduceTo(a)
				all := ticks(10, 2510)
				store(ctx, svcframer.WriterModePersistStream, all...)
				remove(ctx, keys[holed:holed+1], start0, end0)
				start(ctx)
				left := lo.Reject(
					all, func(n int64, _ int) bool { return n >= start0 && n < end0 },
				)
				arriveOn(ctx, holed, pointsOf(a, left...)...)
				arriveOn(ctx, 1-holed, pointsOf(a, all...)...)
			},
			Entry("averages of the first channel",
				telem.AggregationAverage, 0, int64(501), int64(504)),
			Entry("averages of the second channel",
				telem.AggregationAverage, 1, int64(501), int64(504)),
			Entry("extremes of the first channel",
				telem.AggregationMinMax, 0, int64(501), int64(504)),
			Entry("averages of a channel that began in a later slot",
				telem.AggregationAverage, 0, int64(10), int64(23)),
		)

		It("Should end the last slot of a clock that a channel left", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			cfg.QuietTime = telem.Hour
			start(ctx)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 16)...)
			arrive(ctx, point{10, 11})
			// A writer of one of them gives it a clock of its own.
			w := openOn(ctx, from, keys[:1], svcframer.WriterModePersistStream)
			writeTo(w, keys[:1], ticks(20, 25)...)
			arriveOn(ctx, 0, point{10, 11}, point{14, 14}, point{20, 20})
			arriveOn(ctx, 1, point{10, 11})
		})

		It("Should send new channels that came at two rates", func(ctx SpecContext) {
			reduceTo(telem.AggregationAverage)
			start(ctx)
			fast := openOn(ctx, from, keys[:1], svcframer.WriterModePersistStream)
			slow := openOn(ctx, from, keys[1:], svcframer.WriterModePersistStream)
			writeTo(slow, keys[1:], 10)
			writeTo(fast, keys[:1], ticks(10, 15)...)
			arriveOn(ctx, 0, point{10, 11}, point{14, 14})
			writeTo(slow, keys[1:], 20)
			writeTo(fast, keys[:1], ticks(15, 27)...)
			arriveOn(
				ctx,
				0,
				point{
					10,
					11,
				},
				point{14, 15},
				point{18, 19},
				point{22, 23},
				point{26, 26},
			)
			writeTo(slow, keys[1:], 30, 40, 50)
			arriveOn(ctx, 1, point{10, 10}, point{20, 20}, point{30, 30}, point{40, 40},
				point{50, 50})
		})

		It("Should send the first sample of each slot of text", func(ctx SpecContext) {
			reduceTo(telem.AggregationAverage)
			setDataType(ctx, telem.StringT)
			storeText(ctx, 2, 3)
			setDataType(ctx, telem.Int64T)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 15)...)
			start(ctx)
			arriveOn(ctx, 0, point{2, text}, point{10, 11}, point{14, 14})
			arriveOn(ctx, 1, point{10, 11}, point{14, 14})
			Expect(attempts.Load()).To(BeEquivalentTo(1))
		})

		It("Should not wait out a pause before the last slot", func(ctx SpecContext) {
			reduceTo(telem.AggregationAverage)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 15)...)
			store(ctx, svcframer.WriterModePersistStream, 5000, 5001)
			start(ctx)
			arrive(ctx, point{10, 11}, point{14, 14}, point{5000, 5000})
		})

		It("Should wait for the last slot as long as a slot takes", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			tick = telem.Second
			start(ctx)
			w := open(ctx, svcframer.WriterModePersistStream)
			write(w, ticks(10, 19)...)
			ended := []point{{10, 11}, {14, 15}}
			arrive(ctx, ended...)
			Consistently(func() []point { return stored(ctx, copies[0]) }).
				WithTimeout(time.Second).Should(Equal(ended))
		})

		It("Should go on inside a slot with another writer", func(ctx SpecContext) {
			reduceTo(telem.AggregationAverage)
			start(ctx)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 15)...)
			store(ctx, svcframer.WriterModePersistStream, ticks(15, 21)...)
			arrive(ctx, point{10, 11}, point{14, 15}, point{18, 19})
		})

		// keepPlain makes the copy of keys[1] hold each sample.
		keepPlain := func() {
			held := cfg.Copies
			cfg.Copies = func(ctx context.Context) (map[channel.Key]engine.Copy, error) {
				copies, err := held(ctx)
				c := copies[keys[1]]
				c.Slot, c.Aggregation = 0, telem.AggregationDecimate
				copies[keys[1]] = c
				return copies, err
			}
		}

		It("Should keep the positions of averages beside plain samples", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			keepPlain()
			cfg.QuietTime = telem.Hour
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 15)...)
			e, stop := start(ctx)
			sent := map[channel.Key]telem.TimeStamp{
				keys[0]: at(14), keys[1]: at(14) + 1,
			}
			Eventually(e.State).WithTimeout(20 * time.Second).
				Should(HaveField("Positions", sent))
			stop()
			Expect(e.State().Positions).To(Equal(sent))
		})

		It("Should send averages once while plain samples are refused", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			keepPlain()
			cfg.QuietTime = telem.Hour
			backlog := openOn(ctx, from, keys[:1], svcframer.WriterModePersistStream)
			writeTo(backlog, keys[:1], ticks(10, 15)...)
			// The writer there holds the time of the live samples.
			there := openOn(ctx, to, copies[1:], svcframer.WriterModePersistStream)
			writeTo(there, copies[1:], 20)
			live := openOn(ctx, from, keys[1:], svcframer.WriterModePersistStream)
			e := MustSucceed(engine.New(cfg))
			var sends atomic.Int32
			line.onLate = func(of channel.Keys) {
				defer GinkgoRecover()
				if !of.Contains(copies[0]) {
					return
				}
				before := e.State().Refused
				writeTo(live, keys[1:], 30+int64(sends.Add(1)))
				Eventually(func() telem.TimeStamp { return e.State().Refused }).
					WithTimeout(5 * time.Second).Should(BeNumerically(">", before))
			}
			StartRun(e.Run)
			Eventually(func(g Gomega) {
				g.Expect(stored(ctx, copies[0])).To(Equal([]point{{10, 11}}))
				// The refused samples of the other channel stay owed.
				g.Expect(fills.All()).
					ToNot(ContainElement(HaveField("Channel", keys[0])))
			}).WithTimeout(20 * time.Second).Should(Succeed())
			Expect(e.State().Positions).To(HaveKeyWithValue(keys[0], at(14)))
			Expect(sends.Load()).To(BeEquivalentTo(1))
		})

		It("Should clear an error once nothing is left to send", func(ctx SpecContext) {
			reduceTo(telem.AggregationAverage)
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 15)...)
			e, stop := start(ctx)
			arrive(ctx, point{10, 11}, point{14, 14})
			Eventually(e.State).Should(HaveField(
				"Positions", HaveKeyWithValue(keys[0], at(14)+1),
			))
			stop()
			cfg.Positions = e.State().Positions
			held, failed := cfg.Copies, false
			cfg.Copies = func(ctx context.Context) (map[channel.Key]engine.Copy, error) {
				if !failed {
					failed = true
					return nil, errCut
				}
				return held(ctx)
			}
			attempts.Store(0)
			e, _ = start(ctx)
			Eventually(attempts.Load).Should(BeEquivalentTo(1))
			Eventually(e.State).WithTimeout(5 * time.Second).
				Should(HaveField("Err", BeNil()))
		})

		It("Should report the writer that a value waits for while plain samples go on",
			func(ctx SpecContext) {
				reduceTo(telem.AggregationAverage)
				keepPlain()
				e, _ := start(ctx)
				there := hold(ctx, 11)
				store(ctx, svcframer.WriterModePersistStream, ticks(10, 14)...)
				failure := func() error { return e.State().Err }
				Eventually(failure).WithTimeout(10 * time.Second).
					Should(MatchError(control.ErrHeld))
				w, next := open(ctx, svcframer.WriterModePersistStream), int64(20)
				Consistently(func() error {
					write(w, next)
					next++
					return failure()
				}).WithTimeout(time.Second).WithPolling(50 * time.Millisecond).
					Should(MatchError(control.ErrHeld))
				Expect(stored(ctx, copies[1])).To(ContainElement(point{20, 20}))
				Expect(there.Close()).To(Succeed())
				Eventually(failure).WithTimeout(10 * time.Second).Should(Succeed())
			},
		)

		It("Should send both kinds and plain samples side by side", func(
			ctx SpecContext,
		) {
			reduceTo(telem.AggregationAverage)
			keepPlain()
			store(ctx, svcframer.WriterModePersistStream, ticks(10, 14)...)
			start(ctx)
			w := open(ctx, svcframer.WriterModePersistStream)
			write(w, ticks(20, 24)...)
			arriveOn(ctx, 0, point{10, 11}, point{20, 20}, point{22, 22})
			arriveOn(ctx, 1, lo.Map(
				append(ticks(10, 14), ticks(20, 24)...),
				func(s int64, _ int) point { return point{s, s} },
			)...)
			Expect(w.Close()).To(Succeed())
			remove(ctx, keys, 12, 22)
			arriveOn(ctx, 0, point{10, 10}, point{22, 22})
			arriveOn(ctx, 1,
				point{10, 10}, point{11, 11}, point{22, 22}, point{23, 23},
			)
		})
	})
})
