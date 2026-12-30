// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/writer"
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
	// lives counts the live writers that opened.
	lives int
	// onLate is called before each writer of late spans opens.
	onLate func()
	// onLiveClose is called after each live writer ended.
	onLiveClose func()
	// asked counts the questions for the times that to holds.
	asked int
	// askedBefore holds what asked was at each delete.
	askedBefore []int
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
	r.set(func() { r.askedBefore = append(r.askedBefore, r.asked) })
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
	s.remote.mu.Unlock()
	if opens && !live && onLate != nil {
		onLate()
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
	)
	// connect sets up the copy of two new channels of source to target.
	connect := func(ctx context.Context, source, target testutil.Core) {
		GinkgoHelper()
		from, to = source, target
		keys, copies = from.CreateChannels(ctx, 2), to.CreateChannels(ctx, 2)
		line = &remote{to: to}
		fills, deletes = late.NewFills(0), engine.NewDeletes()
		fills.Track(keys)
		deletes.Track(keys)
		fills.Start(0)
		attempts.Store(0)
		cfg = engine.Config{
			Remote:  line,
			Framer:  from.Framer,
			Channel: from.Channel,
			Fills:   fills,
			Deletes: deletes,
			Copies: func(ctx context.Context) (map[channel.Key]writer.Copy, error) {
				attempts.Add(1)
				held := make(map[channel.Key]writer.Copy, len(keys))
				for i, key := range keys {
					ok, err := to.Channel.NewRetrieve().
						Where(channel.MatchKeys(copies[i])).
						Exists(ctx, to.DB)
					if err != nil {
						return nil, err
					}
					if ok {
						held[key] = writer.Copy{
							Key: copies[i], DataType: telem.Int64T, Every: 1,
						}
					}
				}
				return held, nil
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
					deletes.Add(c.Key, c.TimeRange)
				case svcframer.HistoryLost, svcframer.HistoryExpired:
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
	// writeTo writes the number of each second as the value of keys, and stores it.
	writeTo := func(w *svcframer.Writer, keys channel.Keys, seconds ...int64) {
		GinkgoHelper()
		values := telem.NewSeries(seconds)
		fr := svcframer.Frame{}.Append(
			w.Clocks()[keys[0]],
			telem.NewSeriesSecondsTSV(lo.Map(
				seconds,
				func(s int64, _ int) telem.TimeStamp { return telem.TimeStamp(s) },
			)...),
		)
		for _, key := range keys {
			fr = fr.Append(key, values)
		}
		MustSucceed(w.Write(fr))
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
	}
	write := func(w *svcframer.Writer, seconds ...int64) {
		GinkgoHelper()
		writeTo(w, keys, seconds...)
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
		cfg.Copies = func(ctx context.Context) (map[channel.Key]writer.Copy, error) {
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
		cfg.Copies = func(context.Context) (map[channel.Key]writer.Copy, error) {
			return map[channel.Key]writer.Copy{}, nil
		}
		e, _ := start(ctx)
		Eventually(e.State).Should(HaveField("Counted", BeTrue()))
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
		line.set(func() { line.onLate = sync.OnceFunc(func() { owe(30, 60) }) })
		start(ctx)
		arrive(ctx, values...)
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
		line.onLate = sync.OnceFunc(func() {
			defer GinkgoRecover()
			close(inPart)
			Eventually(goOn).WithTimeout(time.Minute).Should(BeClosed())
		})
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
})
