// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package readback_test

import (
	"context"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/readback"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/remote"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// lab is a Core, reached over a link.
type lab struct {
	*remote.Core
	// cutAfter is the bytes after which each download ends, or zero.
	cutAfter int64
	// downloads counts the downloads.
	downloads atomic.Int32
	// onDownload is called before each download, unless it is nil.
	onDownload func(readback.ReadRequest)
	// onEnd is called at the end of each download, unless it is nil.
	onEnd func()
}

// body is the body of a download.
type body struct {
	io.Reader
	io.Closer
	onEnd func()
}

func (b *body) Close() error {
	if b.onEnd != nil {
		b.onEnd()
	}
	return b.Closer.Close()
}

func (l *lab) Download(
	ctx context.Context,
	path, contentType string,
	req readback.ReadRequest,
) (io.ReadCloser, error) {
	l.downloads.Add(1)
	if l.onDownload != nil {
		l.onDownload(req)
	}
	res, err := l.Core.Download(ctx, path, contentType, req)
	if err != nil {
		return nil, err
	}
	b := &body{Reader: res, Closer: res, onEnd: l.onEnd}
	if l.cutAfter > 0 {
		b.Reader = io.LimitReader(res, l.cutAfter)
	}
	return b, nil
}

func (l *lab) TimesWithData(
	ctx context.Context,
	key channel.Key,
	tr telem.TimeRange,
) ([]telem.TimeRange, error) {
	type (
		request struct {
			Key    channel.Key     `json:"key"`
			Bounds telem.TimeRange `json:"bounds"`
		}
		response struct {
			TimeRanges []telem.TimeRange `json:"time_ranges"`
		}
	)
	res, err := l.Send[request, response](
		ctx, "/api/v1/frame/times-with-data", request{Key: key, Bounds: tr},
	)
	return res.TimeRanges, err
}

// open opens a writer of keys on c that share a clock.
func open(
	ctx context.Context,
	c testutil.Core,
	keys channel.Keys,
	mode framer.WriterMode,
) *framer.Writer {
	GinkgoHelper()
	return MustSucceed(c.Framer.OpenWriter(
		context.WithoutCancel(ctx),
		framer.WriterConfig{
			Keys:             keys,
			TimeGroups:       []channel.Keys{keys},
			ControlSubject:   control.Subject{Name: "Recorder"},
			Mode:             mode,
			EnableAutoCommit: new(false),
		},
	))
}

// write writes values as the samples of keys, one a second from start on.
func write(w *framer.Writer, keys channel.Keys, start int64, values ...int64) {
	GinkgoHelper()
	fr := framer.Frame{}.Append(
		w.Clocks()[keys[0]],
		telem.NewSeriesSecondsTSV(lo.Map(
			values,
			func(_ int64, i int) telem.TimeStamp {
				return telem.TimeStamp(start) + telem.TimeStamp(i)
			},
		)...),
	)
	for _, key := range keys {
		fr = fr.Append(key, telem.NewSeries(values))
	}
	MustSucceed(w.Write(fr))
}

// store stores values as the samples of keys on c, one a second from start on, in a
// domain of their own.
func store(
	ctx context.Context,
	c testutil.Core,
	keys channel.Keys,
	start int64,
	values ...int64,
) {
	GinkgoHelper()
	w := open(ctx, c, keys, framer.WriterModePersistOnly)
	write(w, keys, start, values...)
	_, authorized := MustSucceed2(w.Commit())
	Expect(authorized).To(BeTrue())
	Expect(w.Close()).To(Succeed())
}

var _ = Describe("Run", func() {
	var (
		// here is the Core that reads its samples back from other.
		here, other  testutil.Core
		keys, copies channel.Keys
		from         *lab
		deletes      *engine.Deletes
		// taken holds what TakeUnits got.
		taken map[channel.Key][]channel.UnitKey
		cfg   readback.Config
	)
	BeforeEach(func(ctx SpecContext) {
		here, other = testutil.Serve(ctx, "Engine"), testutil.Serve(ctx, "Lab")
		keys, copies = here.CreateChannels(ctx, 2), other.CreateChannels(ctx, 2)
		from = &lab{Core: remote.NewCore(here.Link, here.LinkTo(ctx, other, "Lab"))}
		DeferCleanup(from.Close)
		deletes = engine.NewDeletes()
		deletes.Track(keys)
		taken = make(map[channel.Key][]channel.UnitKey)
		cfg = readback.Config{
			Remote:      from,
			CheckRemote: func(context.Context) error { return nil },
			Framer:      here.Framer,
			Channel:     here.Channel,
			Copies: map[channel.Key]readback.Copy{
				keys[0]: {Key: copies[0], DataType: telem.Int64T},
				keys[1]: {Key: copies[1], DataType: telem.Int64T},
			},
			TakeUnits: func(
				_ context.Context, units map[channel.Key][]channel.UnitKey,
			) error {
				for key, own := range units {
					taken[key] = append(taken[key], own...)
				}
				return nil
			},
			BeforeStore: func(telem.TimeRange, channel.Keys) {},
			Deletes:     []*engine.Deletes{deletes},
			Name:        "Samples from Lab",
			TimeRange:   telem.TimeStamp(0).Range(100 * telem.SecondTS),
			OnState:     func(readback.State) {},
		}
	})

	It("Should bring back the samples that this Core lost", func(ctx SpecContext) {
		store(ctx, other, copies, 1, 1, 2, 3)
		store(ctx, other, copies, 60, 60, 61)
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		for _, key := range keys {
			Expect(here.Stored(ctx, key)).To(HaveExactElements(
				int64(1), int64(2), int64(3), int64(60), int64(61),
			))
		}
	})

	It("Should tell the times of samples before it stores them", func(ctx SpecContext) {
		store(ctx, other, copies, 1, 1, 2)
		store(ctx, other, copies, 60, 60)
		told := make(map[channel.Key][]telem.TimeRange)
		holds := func(key channel.Key, at telem.TimeStamp) bool {
			return slices.ContainsFunc(told[key], func(tr telem.TimeRange) bool {
				return tr.ContainsStamp(at)
			})
		}
		cfg.BeforeStore = func(tr telem.TimeRange, channels channel.Keys) {
			for _, key := range channels {
				for _, second := range here.Stored(ctx, key) {
					at := telem.TimeStamp(second) * telem.SecondTS
					Expect(tr.ContainsStamp(at)).To(BeFalse())
				}
				told[key] = append(told[key], tr)
			}
		}
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		for _, key := range keys {
			seconds := here.Stored(ctx, key)
			Expect(seconds).To(HaveExactElements(int64(1), int64(2), int64(60)))
			for _, second := range seconds {
				at := telem.TimeStamp(second) * telem.SecondTS
				Expect(holds(key, at)).To(BeTrue())
			}
		}
	})

	It("Should bring back each sample in the unit that it had", func(ctx SpecContext) {
		// firstPSI is the key that a channel gives to psi as its first unit.
		const firstPSI channel.UnitKey = 7483
		acts := []channel.Action{
			channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "psi"}),
			channel.NewLabelUnitAction(channel.LabelUnitPayload{
				Key: channel.UnlabeledUnit, Unit: "bar",
			}),
		}
		store(ctx, other, copies, 1, 1, 2)
		other.ApplyTo(ctx, copies[0], acts...)
		here.ApplyTo(ctx, keys[0], acts...)
		store(ctx, other, copies, 5, 5, 6)
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(
			int64(1), int64(2), int64(5), int64(6),
		))
		Expect(here.Channel.StoredUnits(
			ctx, keys[0], telem.TimeStamp(0).Range(4*telem.SecondTS),
		)).To(Equal([]channel.UnitKey{0}))
		Expect(here.Channel.StoredUnits(
			ctx, keys[0], (4 * telem.SecondTS).Range(9*telem.SecondTS),
		)).To(Equal([]channel.UnitKey{firstPSI}))
		By("Asking once for each unit of a channel, before its samples")
		Expect(taken[keys[0]]).To(ConsistOf(channel.UnitKey(0), firstPSI))
		Expect(taken[keys[1]]).To(Equal([]channel.UnitKey{0}))
	})

	It("Should store nothing when the units of the samples cannot come", func(
		ctx SpecContext,
	) {
		store(ctx, other, copies, 1, 1, 2)
		failure := errors.New("no units")
		cfg.TakeUnits = func(
			context.Context, map[channel.Key][]channel.UnitKey,
		) error {
			return failure
		}
		Expect(readback.Run(ctx, cfg)).Error().To(MatchError(failure))
		Expect(here.Stored(ctx, keys[0])).To(BeEmpty())
	})

	// storeInOnePart stores samples from 1 to 3 and from 40 to 42 on other, which one
	// part takes in two downloads: here holds 20. The newer samples make that part
	// long.
	storeInOnePart := func(ctx context.Context) {
		GinkgoHelper()
		store(ctx, other, copies, 1, 1, 2, 3)
		store(ctx, other, copies, 40, 40, 41, 42)
		store(ctx, other, copies, 80, 80)
		store(ctx, other, copies, 90, 90)
		store(ctx, here, keys, 20, 20)
	}
	// onLast calls fn once, before the download of the samples from 40 to 42.
	onLast := func(fn func()) {
		from.onDownload = func(req readback.ReadRequest) {
			tr := req.TimeRanges[0]
			if tr.Start < 40*telem.SecondTS && tr.End > 42*telem.SecondTS {
				from.onDownload = nil
				fn()
			}
		}
	}

	It("Should store what a part read before an error, and read only the rest", func(
		ctx SpecContext,
	) {
		storeInOnePart(ctx)
		cfg.CommitInterval = telem.Nanosecond
		onLast(func() { from.cutAfter = 20 })
		Expect(readback.Run(ctx, cfg)).Error().To(MatchError(io.ErrUnexpectedEOF))
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(
			int64(1), int64(2), int64(3), int64(20), int64(80), int64(90),
		))

		By("Reading the rest")
		from.cutAfter = 0
		var asked []telem.TimeRange
		from.onDownload = func(req readback.ReadRequest) {
			asked = append(asked, req.TimeRanges...)
		}
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		Expect(asked).NotTo(BeEmpty())
		Expect(asked).To(HaveEach(HaveField("Start", BeNumerically(
			">", 20*telem.SecondTS,
		))))
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(
			int64(1), int64(2), int64(3), int64(20),
			int64(40), int64(41), int64(42), int64(80), int64(90),
		))
	})

	It("Should not bring back what a person deletes while a part comes", func(
		ctx SpecContext,
	) {
		storeInOnePart(ctx)
		onLast(func() {
			deletes.Add(
				keys[0],
				telem.TimeStamp(0).Range(41*telem.SecondTS),
				telem.TimeStampMax,
			)
		})
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(
			int64(20), int64(41), int64(42), int64(80), int64(90),
		))
		Expect(here.Stored(ctx, keys[1])).To(HaveExactElements(
			int64(1), int64(2), int64(3), int64(20),
			int64(40), int64(41), int64(42), int64(80), int64(90),
		))
	})

	It("Should not store what a person deletes after the last sample came", func(
		ctx SpecContext,
	) {
		store(ctx, other, copies, 1, 1, 2, 3)
		from.onEnd = sync.OnceFunc(func() {
			deletes.Add(
				keys[0],
				(2 * telem.SecondTS).Range(4*telem.SecondTS),
				telem.TimeStampMax,
			)
		})
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(1)))
		Expect(here.Stored(ctx, keys[1])).To(HaveExactElements(
			int64(1), int64(2), int64(3),
		))
	})

	It("Should not ask for the time between two samples of both Cores", func(
		ctx SpecContext,
	) {
		storeInOnePart(ctx)
		store(ctx, here, keys, 10, 10)
		store(ctx, here, keys, 30, 30)
		var asked []telem.TimeRange
		from.onDownload = func(req readback.ReadRequest) {
			asked = append(asked, req.TimeRanges...)
		}
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		Expect(asked).NotTo(BeEmpty())
		Expect(asked).NotTo(ContainElement(SatisfyAll(
			HaveField("Start", BeNumerically(">=", 10*telem.SecondTS)),
			HaveField("End", BeNumerically("<=", 30*telem.SecondTS)),
		)))
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(
			int64(1), int64(2), int64(3), int64(10), int64(20), int64(30),
			int64(40), int64(41), int64(42), int64(80), int64(90),
		))
	})

	errOther := errors.New("the link leads to another Core")

	It("Should store nothing once the link leads to another Core", func(
		ctx SpecContext,
	) {
		first := true
		cfg.CheckRemote = func(context.Context) error {
			if first {
				first = false
				return nil
			}
			return errOther
		}
		store(ctx, other, copies, 1, 1, 2, 3)
		Expect(readback.Run(ctx, cfg)).Error().To(MatchError(errOther))
		Expect(here.Stored(ctx, keys[0])).To(BeEmpty())
	})

	It("Should fail when the link leads to a Core without the copies", func(
		ctx SpecContext,
	) {
		cfg.CheckRemote = func(context.Context) error { return errOther }
		cfg.Copies = map[channel.Key]readback.Copy{
			keys[0]: {Key: copies[1] + 1000, DataType: telem.Int64T},
		}
		Expect(readback.Run(ctx, cfg)).Error().To(MatchError(errOther))
	})

	It("Should end a part that takes long, and go on with the next", func(
		ctx SpecContext,
	) {
		storeInOnePart(ctx)
		cfg.MaxPart = telem.Nanosecond
		var asked []telem.TimeRange
		from.onDownload = func(req readback.ReadRequest) {
			asked = append(asked, req.TimeRanges...)
		}
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		// A part after one that took long is short again.
		Expect(asked).To(HaveEach(WithTransform(
			telem.TimeRange.Span, BeNumerically("<=", 8*telem.Second),
		)))
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(
			int64(1), int64(2), int64(3), int64(20),
			int64(40), int64(41), int64(42), int64(80), int64(90),
		))
	})

	It("Should read channels of other clocks in one download", func(ctx SpecContext) {
		more, moreCopies := here.CreateChannels(ctx, 2), other.CreateChannels(ctx, 2)
		for i, key := range more {
			cfg.Copies[key] = readback.Copy{Key: moreCopies[i], DataType: telem.Int64T}
		}
		store(ctx, other, copies, 1, 1, 2, 3)
		store(ctx, other, moreCopies, 2, 2, 3)
		store(ctx, other, copies, 80, 80)
		store(ctx, other, copies, 90, 90)
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		// One for each of 90 and 80, and one for the others.
		Expect(from.downloads.Load()).To(Equal(int32(3)))
		Expect(here.Stored(ctx, more[0])).To(HaveExactElements(int64(2), int64(3)))
	})

	It("Should keep the channels that share a clock on one", func(ctx SpecContext) {
		more, moreCopies := here.CreateChannels(ctx, 2), other.CreateChannels(ctx, 2)
		for i, key := range more {
			cfg.Copies[key] = readback.Copy{Key: moreCopies[i], DataType: telem.Int64T}
		}
		store(ctx, other, copies, 1, 1, 2, 3)
		store(ctx, other, moreCopies, 1, 4, 5, 6)
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		groups := MustSucceed(here.Framer.ClockGroups(
			ctx, append(keys, more...), cfg.TimeRange,
		))
		Expect(groups).To(ConsistOf(ConsistOf(keys), ConsistOf(more)))
	})

	It("Should keep the samples that this Core has", func(ctx SpecContext) {
		store(ctx, other, copies, 1, 1, 2, 3, 4, 5)
		store(ctx, here, keys[:1], 2, 20, 30)
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(
			int64(1), int64(20), int64(30), int64(4), int64(5),
		))
		Expect(here.Stored(ctx, keys[1])).To(HaveExactElements(
			int64(1), int64(2), int64(3), int64(4), int64(5),
		))
	})

	It("Should bring back only the time that a person asked for", func(
		ctx SpecContext,
	) {
		store(ctx, other, copies, 1, 1, 2, 3, 4, 5)
		cfg.TimeRange = (2 * telem.SecondTS).Range(4 * telem.SecondTS)
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(2), int64(3)))
	})

	It("Should not bring back what the other Core still has to delete", func(
		ctx SpecContext,
	) {
		store(ctx, other, copies, 1, 1, 2, 3, 4)
		deletes.Add(
			keys[0],
			(2 * telem.SecondTS).Range(4*telem.SecondTS),
			telem.TimeStampMax,
		)
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(int64(1), int64(4)))
		Expect(here.Stored(ctx, keys[1])).To(HaveExactElements(
			int64(1), int64(2), int64(3), int64(4),
		))
	})

	It("Should bring back what the other Core keeps", func(ctx SpecContext) {
		store(ctx, other, copies, 1, 1, 2, 3, 4)
		deletes.AddKept(
			keys[0], (2 * telem.SecondTS).Range(4*telem.SecondTS), 2*telem.SecondTS,
		)
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(
			int64(1), int64(2), int64(3), int64(4),
		))
	})

	It("Should leave out only the channel whose time another writer holds", func(
		ctx SpecContext,
	) {
		third, thirdCopy := here.CreateChannels(ctx, 1), other.CreateChannels(ctx, 1)
		cfg.Copies[third[0]] = readback.Copy{Key: thirdCopy[0], DataType: telem.Int64T}
		store(ctx, other, copies, 1, 1, 2, 3)
		store(ctx, other, thirdCopy, 1, 1, 2, 3)
		w := open(ctx, here, third, framer.WriterModePersistStream)
		write(w, third, 1, 10)
		Expect(readback.Run(ctx, cfg)).To(SatisfyAll(
			HaveField("Channels", HaveExactElements(third[0])),
			HaveField("Err", MatchError(ContainSubstring("because writer [Recorder]"))),
		))
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(
			int64(1), int64(2), int64(3),
		))
		Expect(here.Stored(ctx, third[0])).To(BeEmpty())

		By("Bringing it back once the writer closed")
		Expect(w.Close()).To(Succeed())
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		Expect(here.Stored(ctx, third[0])).To(HaveExactElements(
			int64(1), int64(2), int64(3),
		))
	})

	It("Should not try a refused channel again with the rest of its part", func(
		ctx SpecContext,
	) {
		third, thirdCopy := here.CreateChannels(ctx, 1), other.CreateChannels(ctx, 1)
		cfg.Copies[third[0]] = readback.Copy{Key: thirdCopy[0], DataType: telem.Int64T}
		store(ctx, other, copies, 1, 1, 2, 3)
		store(ctx, other, thirdCopy, 1, 1, 2, 3)
		w := open(ctx, here, keys, framer.WriterModePersistStream)
		write(w, keys, 1, 10)
		// The first download of the third channel alone comes after the refusal.
		end := sync.OnceFunc(func() {
			Expect(w.Close()).To(Succeed())
			deletes.Add(
				keys[0],
				(50 * telem.SecondTS).Range(51*telem.SecondTS),
				telem.TimeStampMax,
			)
		})
		from.onDownload = func(req readback.ReadRequest) {
			if slices.Equal(req.Keys, thirdCopy) {
				end()
			}
		}
		Expect(readback.Run(ctx, cfg)).To(HaveField(
			"Channels", HaveExactElements(keys[0], keys[1]),
		))
		Expect(here.Stored(ctx, keys[0])).NotTo(ContainElement(int64(3)))
		Expect(here.Stored(ctx, third[0])).To(HaveExactElements(
			int64(1), int64(2), int64(3),
		))
	})

	It("Should go on after a cut without reading twice", func(ctx SpecContext) {
		store(ctx, other, copies, 1, 1, 2, 3)
		store(ctx, other, copies, 60, 60, 61)
		cfg.TimeRange.Start = 50 * telem.SecondTS
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		cfg.TimeRange.Start = 0
		from.cutAfter = 20
		Expect(readback.Run(ctx, cfg)).Error().To(MatchError(io.ErrUnexpectedEOF))
		from.cutAfter = 0
		from.downloads.Store(0)
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		Expect(from.downloads.Load()).To(BeNumerically("<=", 3))
		for _, key := range keys {
			Expect(here.Stored(ctx, key)).To(HaveExactElements(
				int64(1), int64(2), int64(3), int64(60), int64(61),
			))
		}
	})

	It("Should bring back the others when someone deletes a copy", func(
		ctx SpecContext,
	) {
		store(ctx, other, copies, 1, 1, 2, 3)
		from.onDownload = func(readback.ReadRequest) {
			from.onDownload = nil
			Expect(other.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return other.Channel.NewWriter(tx).Delete(ctx, copies[1], false)
			})).To(Succeed())
		}
		Expect(readback.Run(ctx, cfg)).Error().To(MatchError(query.ErrNotFound))
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		Expect(here.Stored(ctx, keys[0])).To(HaveExactElements(
			int64(1), int64(2), int64(3),
		))
		Expect(here.Stored(ctx, keys[1])).To(BeEmpty())
	})

	It(
		"Should stop inside a part while the disk has little room",
		func(ctx SpecContext) {
			small, setFree := testutil.OpenOnDisk(ctx)
			low := MustBeOK(small.Framer.DiskSpace()).Reserve * 3 / 2
			keys = small.CreateChannels(ctx, 1)
			here = small
			storeInOnePart(ctx)
			cfg.Framer, cfg.Channel = small.Framer, small.Channel
			cfg.Copies = map[channel.Key]readback.Copy{
				keys[0]: {Key: copies[0], DataType: telem.Int64T},
			}
			states := make(chan readback.State, 100)
			cfg.OnState = func(s readback.State) { states <- s }
			onLast(func() {
				defer GinkgoRecover()
				setFree(low)
			})
			done := make(chan error, 1)
			go func() {
				defer GinkgoRecover()
				_, err := readback.Run(ctx, cfg)
				done <- err
			}()
			Eventually(states).WithTimeout(10 * time.Second).
				Should(Receive(HaveField("NoRoom", BeTrue())))
			downloads := from.downloads.Load()
			Consistently(done).WithTimeout(2 * time.Second).ShouldNot(Receive())
			Expect(from.downloads.Load()).To(Equal(downloads))
			setFree(testutil.DiskSize)
			Eventually(done).WithTimeout(10 * time.Second).Should(Receive(BeNil()))
			Expect(small.Stored(ctx, keys[0])).To(HaveExactElements(
				int64(1), int64(2), int64(3), int64(20),
				int64(40), int64(41), int64(42), int64(80), int64(90),
			))
		},
	)

	It("Should say how far it is", func(ctx SpecContext) {
		store(ctx, other, copies, 1, 1)
		store(ctx, other, copies, 60, 60)
		var states []readback.State
		cfg.OnState = func(s readback.State) { states = append(states, s) }
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		Expect(states).To(HaveExactElements(
			readback.State{},
			readback.State{Done: 0.5},
		))

		By("Counting what this Core holds as done")
		states = nil
		store(ctx, other, copies, 30, 30, 31, 32)
		Expect(readback.Run(ctx, cfg)).To(BeZero())
		Expect(states).NotTo(BeEmpty())
		Expect(states[0].Done).To(BeNumerically(">", 0))
	})

	DescribeTable("Should refuse a config that lacks a field",
		func(ctx SpecContext, change func(*readback.Config), field string) {
			change(&cfg)
			Expect(readback.Run(ctx, cfg)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation), MatchError(ContainSubstring(field)),
			))
		},
		Entry("the remote",
			func(c *readback.Config) { c.Remote = nil }, "remote"),
		Entry("the check of the remote",
			func(c *readback.Config) { c.CheckRemote = nil }, "check_remote"),
		Entry("the framer",
			func(c *readback.Config) { c.Framer = nil }, "framer"),
		Entry("the channels",
			func(c *readback.Config) { c.Channel = nil }, "channel"),
		Entry("the copies",
			func(c *readback.Config) { c.Copies = nil }, "copies"),
		Entry("the function that takes units",
			func(c *readback.Config) { c.TakeUnits = nil }, "take_units"),
		Entry("the function that gets the times to store",
			func(c *readback.Config) { c.BeforeStore = nil }, "before_store"),
		Entry("the deletes",
			func(c *readback.Config) { c.Deletes = nil }, "deletes"),
		Entry("the commit interval",
			func(c *readback.Config) { c.CommitInterval = -1 }, "commit_interval"),
		Entry("the longest part",
			func(c *readback.Config) { c.MaxPart = -1 }, "max_part"),
		Entry("the name",
			func(c *readback.Config) { c.Name = "" }, "name"),
		Entry("the time range",
			func(c *readback.Config) { c.TimeRange = telem.TimeRange{} }, "time_range"),
		Entry("the callback of the state",
			func(c *readback.Config) { c.OnState = nil }, "on_state"),
	)
})
