// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package history_test

import (
	"bytes"
	"context"
	"maps"
	"slices"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	distframer "github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/framer/history"
	svcsignals "github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

// openPublisher opens a Signals provider and a history publisher on it. clock times the
// flush interval. It only advances when a spec flushes, so every change before it
// merges. overrides layer on top of the config of the publisher.
func openPublisher(ctx context.Context, overrides ...history.Config) (
	sigs *svcsignals.Provider,
	pub *history.Publisher,
	clock *timetestutil.Clock,
) {
	GinkgoHelper()
	sigs = MustOpen(svcsignals.New(svcsignals.Config{
		DB:      db,
		Channel: channelSvc,
		Framer:  distFramer,
	}))
	clock = timetestutil.NewClock(time.Now())
	pub = MustOpen(history.NewPublisher(ctx, append([]history.Config{{
		DB:            db,
		Framer:        distFramer,
		Calculation:   calcSvc,
		Channel:       channelSvc,
		Signals:       sigs,
		FlushInterval: flushInterval,
		Clock:         clock,
	}}, overrides...)...))
	return sigs, pub, clock
}

// openListStreamer streams sy_history_change. next flushes the publisher on clock, then
// returns the next published list.
func openListStreamer(ctx context.Context, clock *timetestutil.Clock) (
	next func() []distframer.HistoryChange,
) {
	GinkgoHelper()
	_, next = openListReceiver(ctx, clock)
	return next
}

// openListReceiver does what openListStreamer does, and also returns receive, which
// returns the next published list with no flush.
func openListReceiver(ctx context.Context, clock *timetestutil.Clock) (
	receive, next func() []distframer.HistoryChange,
) {
	GinkgoHelper()
	var sigCh channel.Channel
	Expect(channelSvc.NewRetrieve().
		Where(channel.MatchNames("sy_history_change")).
		Entry(&sigCh).
		Exec(ctx, db),
	).To(Succeed())
	streamer := MustSucceed(framerSvc.NewStreamer(ctx, framer.StreamerConfig{
		Keys:        channel.Keys{sigCh.Key()},
		SendOpenAck: true,
	}))
	requests, responses := confluencetestutil.Attach(streamer, 10)
	sCtx, cancel := signal.WithCancel(GinkgoT().Context())
	streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	DeferCleanup(func() {
		requests.Close()
		Eventually(responses.Outlet()).Should(BeClosed())
		cancel()
	})
	Eventually(responses.Outlet()).Should(Receive())
	receive = func() []distframer.HistoryChange {
		GinkgoHelper()
		var res framer.StreamerResponse
		Eventually(responses.Outlet()).Should(Receive(&res))
		return slices.Concat(MustSucceed(
			SeriesAt(res.Frame, 0).DecodeJSON[[]distframer.HistoryChange](),
		)...)
	}
	next = func() []distframer.HistoryChange {
		GinkgoHelper()
		// The one other timer is that of the dependents.
		Eventually(clock.Deadlines).
			Should(ConsistOf(clock.Now().Add(flushInterval.Duration())))
		clock.Advance(flushInterval.Duration())
		return receive()
	}
	return receive, next
}

// openStreamer streams sy_history_change. next flushes the publisher on clock, and
// returns the change to key in the next published list.
func openStreamer(
	ctx context.Context,
	key channel.Key,
	clock *timetestutil.Clock,
) (
	next func() distframer.HistoryChange,
) {
	GinkgoHelper()
	nextList := openListStreamer(ctx, clock)
	return func() distframer.HistoryChange {
		GinkgoHelper()
		changes := nextList()
		i := slices.IndexFunc(changes, func(c distframer.HistoryChange) bool {
			return c.Key == key
		})
		Expect(i).To(BeNumerically(">=", 0))
		return changes[i]
	}
}

// storedCalculation returns the key and the bytes of the stored record of the
// calculation with key k.
func storedCalculation(k calculation.Key) (key, value []byte) {
	GinkgoHelper()
	// Gorp ends the key of a record with the bytes of its entry key, reversed.
	suffix := bytes.Clone(k[:])
	slices.Reverse(suffix)
	iter := MustSucceed(db.OpenIterator(kv.IterPrefix([]byte("gorp."))))
	defer func() { Expect(iter.Close()).To(Succeed()) }()
	for iter.First(); iter.Valid(); iter.Next() {
		if bytes.HasSuffix(iter.Key(), suffix) {
			key, value = bytes.Clone(iter.Key()), bytes.Clone(iter.Value())
		}
	}
	Expect(bytes.ToLower(key)).To(ContainSubstring("calculation"))
	return key, value
}

func createChannel(ctx context.Context) channel.Key {
	GinkgoHelper()
	ch := channel.Channel{
		Name:     UniqueChannelName(),
		DataType: telem.Float32T,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch.Key()
}

func nameOf(ctx context.Context, key channel.Key) string {
	GinkgoHelper()
	var ch channel.Channel
	Expect(channelSvc.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, db),
	).To(Succeed())
	return ch.Name
}

func openWriter(
	ctx context.Context,
	key channel.Key,
	start telem.TimeStamp,
) *framer.Writer {
	GinkgoHelper()
	w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
		Keys:             channel.Keys{key},
		Start:            start,
		EnableAutoCommit: new(false),
		ControlSubject:   testSubject,
	}))
	DeferCleanup(func() { Expect(w.Close()).To(Succeed()) })
	return w
}

// writeAndCommit writes a sample to key at each of stamps, in seconds, and commits
// them.
func writeAndCommit(w *framer.Writer, key channel.Key, stamps ...telem.TimeStamp) {
	GinkgoHelper()
	Expect(w.Write(frame.NewMulti(
		channel.Keys{w.Clocks()[key], key},
		[]telem.Series{
			telem.NewSeriesSecondsTSV(stamps...),
			telem.NewSeriesV(make([]float32, len(stamps))...),
		},
	))).To(BeTrue())
	MustCommit(w)
}

// write writes a sample to key at each of stamps, in seconds, in one writer, and closes
// it, so that a later write or delete can take control of the region.
func write(ctx context.Context, key channel.Key, stamps ...telem.TimeStamp) {
	GinkgoHelper()
	w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
		Keys:           channel.Keys{key},
		Start:          stamps[0] * telem.SecondTS,
		ControlSubject: testSubject,
	}))
	writeAndCommit(w, key, stamps...)
	Expect(w.Close()).To(Succeed())
}

func historyChange(
	key channel.Key,
	start, end telem.TimeStamp,
) distframer.HistoryChange {
	return distframer.HistoryChange{Key: key, TimeRange: start.Range(end)}
}

// changeHistory writes to key into the past of its data, and returns the change.
func changeHistory(ctx context.Context, key channel.Key) distframer.HistoryChange {
	GinkgoHelper()
	write(ctx, key, 20, 21)
	write(ctx, key, 10, 11)
	return historyChange(key, 10*telem.SecondTS, 11*telem.SecondTS+1)
}

var _ = Describe("History", func() {
	var clock *timetestutil.Clock
	BeforeEach(func(ctx SpecContext) {
		var (
			sigs *svcsignals.Provider
			pub  *history.Publisher
		)
		sigs, pub, clock = openPublisher(ctx)
		StartRun(sigs.Run)
		StartRun(pub.Run)
	})

	It("Should publish a write into the past", func(ctx SpecContext) {
		key := createChannel(ctx)
		next := openStreamer(ctx, key, clock)
		write(ctx, key, 20, 21)
		write(ctx, key, 10, 11)
		Expect(next()).To(Equal(
			historyChange(key, 10*telem.SecondTS, 11*telem.SecondTS+1),
		))
	})

	It(
		"Should merge changes to one channel within a flush into one change",
		func(ctx SpecContext) {
			key := createChannel(ctx)
			next := openStreamer(ctx, key, clock)
			write(ctx, key, 20, 21)
			write(ctx, key, 10, 11)
			write(ctx, key, 5, 6)
			Expect(next()).To(Equal(
				historyChange(key, 5*telem.SecondTS, 11*telem.SecondTS+1),
			))
		},
	)

	It(
		"Should not publish writes at the end of the channel",
		func(ctx SpecContext) {
			key := createChannel(ctx)
			w := openWriter(ctx, key, 10*telem.SecondTS)
			writeAndCommit(w, key, 10, 11)
			writeAndCommit(w, key, 12, 13)
			Consistently(clock.Pending).Should(BeZero())
		},
	)

	type deleteFunc = func(
		svc *framer.Service,
		ctx context.Context,
		keys channel.Keys,
		tr telem.TimeRange,
		keep ...telem.TimeRange,
	) error
	DescribeTable("Should publish a delete", func(ctx SpecContext, del deleteFunc) {
		key := createChannel(ctx)
		next := openStreamer(ctx, key, clock)
		write(ctx, key, 10, 11, 12, 13)
		tr := (11 * telem.SecondTS).Range(13 * telem.SecondTS)
		Expect(del(framerSvc, ctx, channel.Keys{key}, tr)).To(Succeed())
		Expect(next()).To(Equal(distframer.HistoryChange{Key: key, TimeRange: tr}))
	},
		Entry("that a client asked for", (*framer.Service).DeleteTimeRange),
		Entry("of expired samples", (*framer.Service).ExpireTimeRange),
	)

	Describe("Calculations", func() {
		var (
			creator calctestutil.Creator
			input   channel.Key
			name    string
		)
		calculate := func(ctx SpecContext, expression string) channel.Channel {
			GinkgoHelper()
			return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				Expression: "return " + expression,
			}))
		}
		whole := func(key channel.Key) distframer.HistoryChange {
			return distframer.HistoryChange{Key: key, TimeRange: telem.TimeRangeMax}
		}
		BeforeEach(func(ctx SpecContext) {
			creator = calctestutil.Creator{
				DB: db, Channel: channelSvc, Calculation: calcSvc,
			}
			input = createChannel(ctx)
			name = nameOf(ctx, input)
		})

		It("Should publish the whole history of a calculation that changes", func(
			ctx SpecContext,
		) {
			calc := calculate(ctx, name+" / 2")
			next := openStreamer(ctx, calc.Key(), clock)
			Expect(next()).To(Equal(whole(calc.Key())))
			Expect(creator.Apply(ctx, calc.Key(), calculation.NewSetExpressionAction(
				calculation.SetExpressionPayload{
					Expression: "return " + name + " + 1000",
				},
			))).To(Succeed())
			Expect(next()).To(Equal(whole(calc.Key())))
		})

		It(
			"Should publish the calculations that read a changed one, and no others",
			func(
				ctx SpecContext,
			) {
				calc := calculate(ctx, name+" * 2")
				direct := calculate(ctx, calc.Name+" + 1")
				indirect := calculate(ctx, direct.Name+" + 1")
				other := calculate(ctx, name+" * 5")
				next := openListStreamer(ctx, clock)
				Expect(next()).To(ContainElement(whole(other.Key())))
				Expect(
					creator.Apply(ctx, calc.Key(), calculation.NewSetExpressionAction(
						calculation.SetExpressionPayload{
							Expression: "return " + name + " * 3",
						},
					),
					),
				).To(Succeed())
				Expect(next()).To(ConsistOf(
					whole(calc.Key()), whole(direct.Key()), whole(indirect.Key()),
				))
			},
		)

		It("Should publish a deleted calculation and those that read it", func(
			ctx SpecContext,
		) {
			calc := calculate(ctx, name+" * 2")
			reader := calculate(ctx, calc.Name+" + 1")
			next := openListStreamer(ctx, clock)
			next()
			record := MustSucceed(creator.CalculationOf(ctx, calc.Key()))
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return calcSvc.NewWriter(tx).Delete(ctx, record.Key)
			})).To(Succeed())
			Expect(next()).To(ConsistOf(whole(calc.Key()), whole(reader.Key())))
		})

		Describe("Stored inputs", func() {
			var (
				direct, indirect channel.Channel
				next             func() []distframer.HistoryChange
			)
			// changes returns one change over tr to the input and each dependent.
			changes := func(tr telem.TimeRange) []distframer.HistoryChange {
				return []distframer.HistoryChange{
					{Key: input, TimeRange: tr},
					{Key: direct.Key(), TimeRange: tr},
					{Key: indirect.Key(), TimeRange: tr},
				}
			}
			// past returns the range of a write of a sample at each of stamps.
			past := func(first, last telem.TimeStamp) telem.TimeRange {
				return (first * telem.SecondTS).Range(last*telem.SecondTS + 1)
			}
			BeforeEach(func(ctx SpecContext) {
				direct = calculate(ctx, name+" * 2")
				indirect = calculate(ctx, direct.Name+" + 1")
				calculate(ctx, "1")
				write(ctx, input, 50, 51, 52)
				next = openListStreamer(ctx, clock)
				next()
			})

			It("Should publish the dependents of a write into the past", func(
				ctx SpecContext,
			) {
				write(ctx, input, 10, 11)
				Expect(next()).To(ConsistOf(changes(past(10, 11))))
			})

			It("Should publish the dependents of a delete", func(ctx SpecContext) {
				tr := (51 * telem.SecondTS).Range(52 * telem.SecondTS)
				Expect(framerSvc.DeleteTimeRange(ctx, channel.Keys{input}, tr)).
					To(Succeed())
				Expect(next()).To(ConsistOf(changes(tr)))
			})

			It(
				"Should collect the changes of dependents for the interval",
				func(ctx SpecContext) {
					write(ctx, input, 40, 41)
					Expect(next()).To(ConsistOf(changes(past(40, 41))))
					write(ctx, input, 30, 31)
					Expect(next()).To(ConsistOf(changes(past(30, 31))[0]))
					write(ctx, input, 20, 21)
					Expect(next()).To(ConsistOf(changes(past(20, 21))[0]))
					// The one timer left is that of the dependents.
					Eventually(clock.Pending).Should(Equal(1))
					clock.Advance(clock.Deadlines()[0].Sub(clock.Now()))
					// No later write wakes the publisher.
					Expect(next()).To(ConsistOf(changes(past(20, 31))[1:]))
					Consistently(clock.Pending).Should(BeZero())
				},
			)

			It("Should not delay the dependents of another input", func(
				ctx SpecContext,
			) {
				other := createChannel(ctx)
				reader := calculate(ctx, nameOf(ctx, other)+" * 2")
				write(ctx, other, 50, 51)
				Expect(next()).To(ConsistOf(whole(reader.Key())))
				write(ctx, input, 40, 41)
				Expect(next()).To(ConsistOf(changes(past(40, 41))))
				write(ctx, input, 30, 31)
				write(ctx, other, 10, 11)
				Expect(next()).To(ConsistOf(
					changes(past(30, 31))[0],
					distframer.HistoryChange{Key: other, TimeRange: past(10, 11)},
					distframer.HistoryChange{
						Key: reader.Key(), TimeRange: past(10, 11),
					},
				))
			})

			It("Should look for the dependents again after a failure", func(
				ctx SpecContext,
			) {
				key, stored := storedCalculation(
					MustSucceed(creator.CalculationOf(ctx, indirect.Key())).Key,
				)
				// The read of the calculation fails while its record does not decode.
				Expect(db.Set(ctx, key, []byte{0xc1})).To(Succeed())
				write(ctx, input, 40, 41)
				Expect(next()).To(ConsistOf(changes(past(40, 41))[0]))
				Expect(db.Set(ctx, key, stored)).To(Succeed())
				Expect(next()).To(ConsistOf(changes(past(40, 41))[1:]))
			})

			It("Should publish an edit of a calculation before the interval", func(
				ctx SpecContext,
			) {
				write(ctx, input, 40, 41)
				next()
				write(ctx, input, 30, 31)
				Expect(next()).To(HaveLen(1))
				Expect(
					creator.Apply(
						ctx, indirect.Key(), calculation.NewSetExpressionAction(
							calculation.SetExpressionPayload{Expression: "return 2"},
						),
					),
				).To(Succeed())
				Expect(next()).To(ConsistOf(whole(indirect.Key())))
			})
		})

		Describe("Refreshed values", func() {
			var a, b, slow channel.Key
			// at returns the stamp ms milliseconds after the start of the data.
			at := func(ms int) telem.TimeStamp {
				return telem.HourTS.Add(telem.TimeSpan(ms) * telem.Millisecond)
			}
			// store writes a sample to key each step milliseconds from start to end.
			store := func(ctx SpecContext, key channel.Key, start, end, step int) {
				GinkgoHelper()
				var (
					stamps []telem.TimeStamp
					values []float32
				)
				for ms := start; ms < end; ms += step {
					stamps = append(stamps, at(ms))
					values = append(values, float32(step+ms%977))
				}
				w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
					Keys:           channel.Keys{key},
					Start:          stamps[0],
					ControlSubject: testSubject,
				}))
				Expect(w.Write(frame.NewMulti(
					channel.Keys{w.Clocks()[key], key},
					[]telem.Series{
						telem.NewSeriesV(stamps...), telem.NewSeriesV(values...),
					},
				))).To(BeTrue())
				MustCommit(w)
				Expect(w.Close()).To(Succeed())
			}
			// read returns the values of ch at each stamp, from a new read of its whole
			// history.
			read := func(
				ctx SpecContext, ch channel.Channel,
			) map[telem.TimeStamp][]float64 {
				GinkgoHelper()
				var (
					found = make(map[telem.TimeStamp][]float64)
					it    = MustSucceed(framerSvc.OpenIterator(
						ctx,
						framer.IteratorConfig{
							Keys: channel.Keys{ch.Key()}, Bounds: telem.TimeRangeMax,
						},
					))
				)
				for ok := it.SeekFirst(); ok; {
					if ok = it.Next(framer.IteratorAutoSpan); !ok {
						break
					}
					fr := it.Value()
					times := fr.Times()
					for i, series := range fr.RawSeries() {
						if fr.RawKeyAt(i) != ch.Key() {
							continue
						}
						values := MustSucceed(telem.Convert(series, telem.Float64T))
						for j, v := range values.Unmarshal[float64]() {
							stamp := times[i].ValueAt[telem.TimeStamp](j)
							found[stamp] = append(found[stamp], v)
						}
					}
				}
				Expect(it.Error()).To(Succeed())
				Expect(it.Close()).To(Succeed())
				return found
			}
			BeforeEach(func(ctx SpecContext) {
				a, b, slow = input, createChannel(ctx), createChannel(ctx)
				store(ctx, a, 2000, 8000, 100)
				store(ctx, a, 12000, 30000, 100)
				store(ctx, b, 2050, 8000, 130)
				store(ctx, b, 12050, 30000, 130)
				store(ctx, slow, 1000, 8000, 2300)
				store(ctx, slow, 12000, 30000, 2300)
			})
			remove := func(ctx SpecContext, key channel.Key, start, end int) {
				GinkgoHelper()
				Expect(framerSvc.DeleteTimeRange(
					ctx, channel.Keys{key}, at(start).Range(at(end)),
				)).To(Succeed())
			}

			// A plot reads the named range again and keeps its other values. Together
			// they must be what a new read of the whole history gives.
			DescribeTable("Should be those of a new read after",
				func(ctx SpecContext, change func(SpecContext)) {
					var (
						bName, slowName = nameOf(ctx, b), nameOf(ctx, slow)
						window          = calculation.MaxOperation{
							Duration: new(3 * telem.Second),
						}
						calcs []channel.Channel
						add   = func(
							primary *channel.Key,
							expression string,
							ops ...calculation.OperationVariant,
						) channel.Channel {
							GinkgoHelper()
							c := calctestutil.Calculation{
								Name:       UniqueChannelName(),
								Expression: "return " + expression,
								Primary:    primary,
							}
							for _, op := range ops {
								c.Operations = append(
									c.Operations, calculation.Operation{Variant: op},
								)
							}
							ch := MustSucceed(creator.Create(ctx, c))
							calcs = append(calcs, ch)
							return ch
						}
					)
					sum := add(nil, name+" + "+bName)
					double := add(nil, name+" * 2")
					add(nil, name+" + "+bName+" + "+slowName)
					add(&slow, name+" + "+slowName)
					add(&a, name+" + "+slowName)
					add(nil, sum.Name+" * 2")
					add(nil, sum.Name+" + "+slowName)
					add(&slow, sum.Name+" + "+slowName)
					add(nil, double.Name+" + "+bName)
					add(&b, double.Name+" + "+bName)
					add(nil, name, calculation.DerivativeOperation{})
					add(nil, double.Name, calculation.DerivativeOperation{})
					add(&b, name+" + "+bName, calculation.DerivativeOperation{})
					add(&b, name+" + "+bName, window)
					next := openListStreamer(ctx, clock)
					next()
					before := make([]map[telem.TimeStamp][]float64, len(calcs))
					for i, ch := range calcs {
						before[i] = read(ctx, ch)
						Expect(before[i]).ToNot(BeEmpty())
					}
					change(ctx)
					ranges := make(map[channel.Key]telem.TimeRange)
					for _, c := range next() {
						ranges[c.Key] = c.TimeRange
					}
					for i, ch := range calcs {
						var (
							tr        = ranges[ch.Key()]
							fresh     = read(ctx, ch)
							refreshed = before[i]
						)
						maps.DeleteFunc(refreshed, func(
							stamp telem.TimeStamp, _ []float64,
						) bool {
							return tr.ContainsStamp(stamp)
						})
						for stamp, values := range fresh {
							if tr.ContainsStamp(stamp) {
								refreshed[stamp] = values
							}
						}
						Expect(refreshed).To(Equal(fresh), "calculation %d", i)
					}
				},
				Entry("a write between samples", func(ctx SpecContext) {
					store(ctx, a, 9000, 10000, 40)
				}),
				Entry("a write that makes a slow input fast", func(ctx SpecContext) {
					store(ctx, slow, 9000, 11000, 20)
				}),
				Entry("a write before the first sample", func(ctx SpecContext) {
					store(ctx, a, 0, 1500, 50)
				}),
				Entry("a delete between samples", func(ctx SpecContext) {
					remove(ctx, a, 14000, 16500)
				}),
				Entry("a delete of the first samples", func(ctx SpecContext) {
					remove(ctx, a, 0, 5000)
				}),
				Entry("a delete of the last samples", func(ctx SpecContext) {
					remove(ctx, a, 28000, 31000)
				}),
				Entry("a delete with few samples after it", func(ctx SpecContext) {
					remove(ctx, a, 27000, 29500)
				}),
				Entry("a change to two inputs", func(ctx SpecContext) {
					store(ctx, a, 9000, 10000, 40)
					remove(ctx, slow, 14000, 20000)
				}),
			)
		})

		DescribeTable(
			"Should publish the whole history of a channel that gets",
			func(
				ctx SpecContext,
				origin *channel.Origin,
				act channel.Action,
			) {
				ch := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Origin:   origin,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &ch)
				})).To(Succeed())
				key := ch.Key()
				next := openStreamer(ctx, key, clock)
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := channelSvc.NewWriter(tx).Apply(ctx, key, act)
					return err
				})).To(Succeed())
				Expect(next()).To(Equal(distframer.HistoryChange{
					Key: key, TimeRange: telem.TimeRangeMax, UnitChanged: true,
				}))
			},
			Entry(
				"a unit",
				nil,
				channel.NewSetUnitAction(channel.SetUnitPayload{Unit: "psi"}),
			),
			Entry("a label of its samples", nil, channel.NewLabelUnitAction(
				channel.LabelUnitPayload{Key: channel.UnlabeledUnit, Unit: "psi"},
			)),
			Entry(
				"the units of its origin",
				&channel.Origin{Core: uuid.New(), Channel: 7},
				channel.NewMirrorUnitsAction(channel.MirrorUnitsPayload{
					Unit: 1, Units: map[channel.UnitKey]string{1: "psi"},
				}),
			),
		)

		It("Should not publish a rename of a calculation", func(ctx SpecContext) {
			calc := calculate(ctx, name+" * 2")
			next := openStreamer(ctx, calc.Key(), clock)
			next()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).
					Rename(ctx, calc.Key(), UniqueChannelName(), false)
			})).To(Succeed())
			Consistently(clock.Pending).Should(BeZero())
		})
	})

	DescribeTable(
		"Should reject an invalid config",
		func(ctx SpecContext, cfg history.Config, msg string) {
			Expect(history.NewPublisher(ctx, cfg)).Error().To(MatchError(msg))
		},
		Entry(
			"without a framer or signals",
			history.Config{},
			"framer: must be non-nil\ndb: must be non-nil\n"+
				"calculation: must be non-nil\nchannel: must be non-nil\n"+
				"signals: must be non-nil",
		),
		Entry(
			"with a negative flush interval",
			history.Config{FlushInterval: -telem.Millisecond},
			"framer: must be non-nil\ndb: must be non-nil\n"+
				"calculation: must be non-nil\nchannel: must be non-nil\n"+
				"signals: must be non-nil\n"+
				"flush_interval: must be positive",
		),
	)
})

var _ = Describe("Publisher", func() {
	It("Should publish a change made before Run", func(ctx SpecContext) {
		sigs, pub, clock := openPublisher(ctx)
		StartRun(sigs.Run)
		key := createChannel(ctx)
		next := openStreamer(ctx, key, clock)
		change := changeHistory(ctx, key)
		Consistently(clock.Pending).Should(BeZero())
		StartRun(pub.Run)
		Expect(next()).To(Equal(change))
	})

	It("Should look for the readers of a calculation again after a failure", func(
		ctx SpecContext,
	) {
		creator := calctestutil.Creator{
			DB: db, Channel: channelSvc, Calculation: calcSvc,
		}
		calculate := func(expression string) channel.Channel {
			GinkgoHelper()
			return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name: UniqueChannelName(), Expression: "return " + expression,
			}))
		}
		calc := calculate("1")
		reader := calculate(calc.Name + " + 1")
		sigs, pub, clock := openPublisher(ctx)
		StartRun(sigs.Run)
		StartRun(pub.Run)
		next := openListStreamer(ctx, clock)
		Expect(creator.Apply(ctx, calc.Key(), calculation.NewSetExpressionAction(
			calculation.SetExpressionPayload{Expression: "return 2"},
		))).To(Succeed())
		key, stored := storedCalculation(
			MustSucceed(creator.CalculationOf(ctx, reader.Key())).Key,
		)
		// The read of the reader fails while its record does not decode.
		Expect(db.Set(ctx, key, []byte{0xc1})).To(Succeed())
		Eventually(clock.Pending).Should(Equal(1))
		clock.Advance(flushInterval.Duration())
		Eventually(clock.Pending).Should(Equal(1))
		Expect(db.Set(ctx, key, stored)).To(Succeed())
		whole := func(ch channel.Channel) distframer.HistoryChange {
			return distframer.HistoryChange{
				Key: ch.Key(), TimeRange: telem.TimeRangeMax,
			}
		}
		Expect(next()).To(ConsistOf(whole(calc), whole(reader)))
	})

	It("Should publish the changes that wait when it stops", func(ctx SpecContext) {
		creator := calctestutil.Creator{
			DB: db, Channel: channelSvc, Calculation: calcSvc,
		}
		input := createChannel(ctx)
		calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			Expression: "return " + nameOf(ctx, input) + " * 2",
		}))
		sigs, pub, clock := openPublisher(ctx)
		StartRun(sigs.Run)
		stop := StartRun(pub.Run)
		receive, next := openListReceiver(ctx, clock)
		change := changeHistory(ctx, input)
		of := func(tr telem.TimeRange) distframer.HistoryChange {
			return distframer.HistoryChange{Key: calc.Key(), TimeRange: tr}
		}
		Expect(next()).To(ConsistOf(change, of(change.TimeRange)))
		write(ctx, input, 5, 6)
		first := historyChange(input, 5*telem.SecondTS, 6*telem.SecondTS+1)
		Expect(next()).To(ConsistOf(first))
		write(ctx, input, 3, 4)
		second := historyChange(input, 3*telem.SecondTS, 4*telem.SecondTS+1)
		stop()
		Expect(receive()).To(ConsistOf(
			second, of(first.TimeRange.Union(second.TimeRange)),
		))
	})

	It("Should return an error from a Run after Close", func(ctx SpecContext) {
		_, pub, _ := openPublisher(ctx)
		Expect(pub.Close()).To(Succeed())
		Expect(pub.Run(ctx)).To(MatchError(ContainSubstring("run called after close")))
	})

	It("Should stop Run on Close", func(ctx SpecContext) {
		_, pub, clock := openPublisher(ctx)
		StartRun(pub.Run)
		changeHistory(ctx, createChannel(ctx))
		Eventually(clock.Pending).Should(Equal(1))
		Expect(pub.Close()).To(Succeed())
		Expect(pub.Run(ctx)).To(MatchError(ContainSubstring("run called after close")))
	})

	It("Should close after Run returns", func(ctx SpecContext) {
		_, pub, _ := openPublisher(ctx)
		stop := StartRun(pub.Run)
		stop()
		Expect(pub.Close()).To(Succeed())
		Expect(pub.Close()).To(Succeed())
	})

	It("Should return an error from a second Run", func(ctx SpecContext) {
		_, pub, _ := openPublisher(ctx)
		StartRun(pub.Run)
		Expect(pub.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
	})

	It("Should return when the ctx of Run ends", func(ctx SpecContext) {
		_, pub, clock := openPublisher(ctx)
		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		errs := make(chan error, 1)
		go func() { errs <- pub.Run(runCtx) }()
		changeHistory(ctx, createChannel(ctx))
		Eventually(clock.Pending).Should(Equal(1))
		cancel()
		Eventually(errs).Should(Receive(BeNil()))
	})

	DescribeTable(
		"Should stop beside the Signals provider in any order",
		func(ctx SpecContext, signalsFirst bool) {
			sigs, pub, clock := openPublisher(ctx)
			stopSigs := StartRun(sigs.Run)
			stopPub := StartRun(pub.Run)
			key := createChannel(ctx)
			next := openStreamer(ctx, key, clock)
			change := changeHistory(ctx, key)
			Expect(next()).To(Equal(change))
			write(ctx, key, 5, 6)
			Eventually(clock.Pending).Should(Equal(1))
			clock.Advance(flushInterval.Duration())
			if signalsFirst {
				stopSigs()
				stopPub()
			} else {
				stopPub()
				stopSigs()
			}
		},
		Entry("with the Signals provider first", true),
		Entry("with the publisher first", false),
	)

	DescribeTable(
		"Should close beside the Signals provider in any order",
		func(ctx SpecContext, signalsFirst bool) {
			sigs, pub, clock := openPublisher(ctx)
			StartRun(sigs.Run)
			StartRun(pub.Run)
			changeHistory(ctx, createChannel(ctx))
			Eventually(clock.Pending).Should(Equal(1))
			clock.Advance(flushInterval.Duration())
			if signalsFirst {
				Expect(sigs.Close()).To(Succeed())
				Expect(pub.Close()).To(Succeed())
			} else {
				Expect(pub.Close()).To(Succeed())
				Expect(sigs.Close()).To(Succeed())
			}
		},
		Entry("with the Signals provider first", true),
		Entry("with the publisher first", false),
	)
})
