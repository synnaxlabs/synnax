// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculator_test

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"maps"
	"math"
	"os"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	arcjoin "github.com/synnaxlabs/arc/join"
	stljoin "github.com/synnaxlabs/arc/stl/join"
	stlstrings "github.com/synnaxlabs/arc/stl/strings"
	arctypes "github.com/synnaxlabs/arc/types"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/units"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/calculation/compiler"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/resolver"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/calculation/calculator"
	"github.com/synnaxlabs/synnax/pkg/service/framer/internal/split"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"github.com/tetratelabs/wazero/experimental"
)

// loadedStampsPath holds the cases of a stored load of stamps that the Core and the
// Driver share.
const loadedStampsPath = "../../../../../../x/testdata/hold/loaded_stamps.json"

// saveReport saves every status a Group reports.
func saveReport(context.Context, channel.Key, string, calculator.Status) bool {
	return true
}

var _ = Describe("Calculator", Ordered, func() {
	var (
		db         *gorp.DB
		framerSvc  *framer.Service
		channelSvc *channel.Service
		creator    calctestutil.Creator
	)
	// inputClocks holds the clock of each stored input that createInputs created.
	inputClocks := make(map[channel.Key]channel.Key)
	// clocked returns fr with the clocks that storage sets: that of its samples for a
	// stored input, and itself for a clock.
	clocked := func(fr frame.Frame) frame.Frame {
		clocks := set.New(slices.Collect(maps.Values(inputClocks))...)
		var out frame.Frame
		for key, s := range fr.Entries() {
			if clocks.Contains(key) {
				s.Clock = uint32(key)
			} else {
				s.Clock = uint32(inputClocks[key])
			}
			out = out.Append(key, s)
		}
		return out
	}
	// clockOf returns the clock that the calculation service has for calc.
	clockOf := func(calc channel.Channel) channel.Key {
		GinkgoHelper()
		return MustSucceed(creator.Calculation.Clocks(
			GinkgoT().Context(),
			db,
			channel.Keys{calc.Key()},
		))[calc.Key()]
	}
	// newClocks returns count clocks that no input has.
	var lastClock distchannel.LocalKey
	newClocks := func(count int) channel.Keys {
		clocks := make(channel.Keys, count)
		for i := range clocks {
			lastClock++
			clocks[i] = distchannel.NewKey(7, lastClock)
		}
		return clocks
	}

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		node := testutil.NewNode(ctx)
		db, framerSvc = node.DB, node.Framer
		MustOpen(label.OpenService(ctx, label.ServiceConfig{
			DB: node.DB,
		}))
		statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
			DB: node.DB,
		}))
		groupSvc := OpenGroups(ctx, node.DB)
		channelSvc = OpenService(ctx, node, statusSvc, groupSvc)
		creator = calctestutil.Creator{
			DB:      db,
			Channel: channelSvc,
			Calculation: MustOpen(calculation.OpenService(
				ctx,
				calculation.ServiceConfig{
					DB:      db,
					Channel: channelSvc,
				},
			)),
		}
	})

	// createInputs creates bases, and puts the samples of each stored one on the clock
	// at its position, or on the only one.
	createInputs := func(
		ctx context.Context,
		clocks channel.Keys,
		bases *[]channel.Channel,
	) {
		GinkgoHelper()
		if bases == nil {
			return
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).CreateMany(ctx, bases)
		})).To(Succeed())
		for i, ch := range *bases {
			if !ch.Virtual {
				inputClocks[ch.Key()] = clocks[min(i, len(clocks)-1)]
			}
		}
	}

	open := func(
		ctx context.Context,
		clocks channel.Keys,
		bases *[]channel.Channel,
		calc calctestutil.Calculation,
		cfgs ...calculator.Config,
	) (*calculator.Calculator, channel.Channel) {
		GinkgoHelper()
		createInputs(ctx, clocks, bases)
		out := MustSucceed(creator.Create(ctx, calc))
		record := MustSucceed(creator.CalculationOf(ctx, out.Key()))
		mod := MustSucceed(compiler.Compile(ctx, db, compiler.Config{
			ChannelService: channelSvc,
			Channel:        out,
			Calculation:    record,
			Clocks: MustSucceed(
				creator.Calculation.Clocks(ctx, db, record.Reads),
			),
		}))
		return MustOpenContext(calculator.Open(
			ctx,
			append([]calculator.Config{{Module: mod}}, cfgs...)...,
		)), out
	}

	It("Should convert a number with a unit to the unit of its channel", func(
		ctx SpecContext,
	) {
		bases := []channel.Channel{{
			Name:     UniqueChannelName(),
			DataType: telem.Float64T,
			Virtual:  true,
			Units:    map[channel.UnitKey]string{0: "bar"},
		}}
		c, out := open(ctx, nil, &bases, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			Expression: "if " + bases[0].Name + " > 150kPa { return 1.0 } return 0.0",
		})
		fr := frame.NewUnary(bases[0].Key(), telem.NewSeriesV[float64](1, 2))
		of, _ := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
		Expect(of.Get(out.Key()).Series).
			To(ConsistOf(MatchSeriesDataV[float64](0, 1)))
	})

	Describe("Module", func() {
		It("Should return the compiled calculation that the calculator runs", func(
			ctx SpecContext,
		) {
			bases := []channel.Channel{
				{Name: UniqueChannelName(), DataType: telem.Int64T, Virtual: true},
			}
			c, out := open(ctx, nil, &bases, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: "return " + bases[0].Name + " * 2",
			})
			Expect(c.Module().Channel).To(Equal(out))
			Expect(c.Module().Calculation).
				To(Equal(MustSucceed(creator.CalculationOf(ctx, out.Key()))))
		})
	})

	Describe("Close", func() {
		It("Should release the guest on the ctx of the close after the ctx of the "+
			"open ends", func(ctx SpecContext) {
			base := []channel.Channel{
				{Name: UniqueChannelName(), DataType: telem.Int64T, Virtual: true},
			}
			openCtx, cancel := context.WithCancel(ctx)
			c, _ := open(openCtx, nil, &base, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: "return " + base[0].Name + " * 2",
			})
			cancel()
			Expect(c.Close(ctx)).To(Succeed())
			fr := frame.NewUnary(base[0].Key(), telem.NewSeriesV[int64](1, 2))
			Expect(c.Next(ctx, clocked(fr), frame.Frame{})).Error().
				To(MatchError(ContainSubstring("module closed with exit_code(0)")))
		})

		It("Should close the guest when an open panics", func(ctx SpecContext) {
			base := []channel.Channel{
				{Name: UniqueChannelName(), DataType: telem.Int64T, Virtual: true},
			}
			c, _ := open(ctx, nil, &base, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: "return " + base[0].Name + " * 2",
			})
			mod := c.Module()
			// A channel type has no density, so the creation of the node panics.
			mod.Functions = slices.Clone(mod.Functions)
			for i, f := range mod.Functions {
				f.Outputs = slices.Clone(f.Outputs)
				for j := range f.Outputs {
					f.Outputs[j].Type = arctypes.Chan(arctypes.I64())
				}
				mod.Functions[i] = f
			}
			closed := 0
			openCtx := experimental.WithCloseNotifier(
				ctx,
				experimental.CloseNotifyFunc(
					func(context.Context, uint32) { closed++ },
				),
			)
			Expect(func() {
				MustSucceed(calculator.Open(openCtx, calculator.Config{
					Module:   mod,
					TimeKeys: new(calculator.TimeKeys),
				}))
			}).To(Panic())
			Expect(closed).To(BeNumerically(">", 0))
		})
	})

	Describe("History", func() {
		It(
			"Should refuse a history read with no numbering, no end, or other time keys",
			func(ctx SpecContext) {
				base := []channel.Channel{
					{Name: UniqueChannelName(), DataType: telem.Int64T, Virtual: true},
				}
				c, _ := open(ctx, nil, &base, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: "return " + base[0].Name,
				})
				Expect(calculator.Open(ctx, calculator.Config{
					Module:   c.Module(),
					TimeKeys: new(calculator.TimeKeys),
					History:  &calculator.History{},
				})).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("time_keys")),
					MatchError(ContainSubstring("history.numbering")),
					MatchError(ContainSubstring("history.until")),
				))
			},
		)

		It(
			"Should give each calculator of a chain one series of the outputs of the one "+
				"before it, whatever their alignments step by",
			func(ctx SpecContext) {
				clocks := newClocks(2)
				bases := []channel.Channel{
					{Name: UniqueChannelName(), DataType: telem.Int64T},
					{Name: UniqueChannelName(), DataType: telem.Int64T},
				}
				createInputs(ctx, clocks, &bases)
				var (
					numbering = new(calculator.Numbering)
					cfg       = calculator.Config{
						History: &calculator.History{
							Numbering: numbering,
							Until: func() telem.TimeStamp {
								return telem.TimeStampMax
							},
						},
					}
					openChain = func(expression string) (*calculator.Calculator, channel.Channel) {
						return open(ctx, nil, nil, calctestutil.Calculation{
							Name:       UniqueChannelName(),
							DataType:   telem.Int64T,
							Expression: "return " + expression,
						}, cfg)
					}
				)
				first, sum := openChain(bases[0].Name + " + " + bases[1].Name)
				second, less := openChain(sum.Name + " - " + bases[0].Name)
				third, more := openChain(less.Name + " + " + sum.Name)

				// chunk is a chunk of both inputs, whose stamps are equal.
				const n, begin = 50, 10
				chunk := func(from int) frame.Frame {
					stamps, data := make([]telem.TimeStamp, n), make([]int64, n)
					for i := range stamps {
						stamps[i] = telem.TimeStamp(from+i+1) * telem.SecondTS
						data[i] = int64(from + i)
					}
					fr := frame.Frame{}
					for i := range bases {
						time, values := telem.NewSeries(stamps), telem.NewSeries(data)
						time.Alignment = telem.NewAlignment(1, uint32(from))
						values.Alignment = time.Alignment
						fr = fr.Append(clocks[i], time).
							Append(bases[i].Key(), values)
					}
					return clocked(fr)
				}

				outputs := []struct {
					c      *calculator.Calculator
					ch     channel.Channel
					scale  int64
					number uint64
					// weight counts a sample of the first input as 1 and of the second
					// as 10.
					weight uint64
				}{{first, sum, 2, 2, 11}, {second, less, 1, 3, 12}, {third, more, 3, 5, 23}}
				weigh := func(clock uint32) uint64 {
					if channel.Key(clock) == clocks[0] {
						return 1
					}
					return 10
				}
				var (
					seen telem.Alignment
					// starts holds the alignment of the sample at begin of each output.
					starts = make([]telem.Alignment, len(outputs))
				)
				for from := 0; from < 2*n; from += n {
					var (
						fr  = chunk(from)
						out calculator.Output
					)
					for _, o := range outputs {
						start := len(fr.RawKeys())
						fr, _ = MustSucceed2(o.c.Next(ctx, fr, fr))
						out.Append(o.c, fr, start)
						Expect(fr.Get(o.ch.Key()).Series).To(HaveLen(1))
					}
					at := fr.Get(sum.Key()).Series[0].Alignment
					Expect(at).To(BeNumerically(">", seen))
					seen = at
					if from == 0 {
						for _, o := range outputs {
							own := uint32(compiler.OwnClock(o.ch.Key()))
							Expect(numbering.Start(own, fr, 0, (n+1)*telem.SecondTS)).
								To(BeFalse())
							Expect(numbering.Start(own, fr, 0, begin*telem.SecondTS)).
								To(BeTrue())
						}
					}
					alignments, visits := numbering.Alignments(out.Frame())
					restored := split.Apart(out.Frame(), alignments)
					for k, o := range outputs {
						var (
							values = restored.Get(o.ch.Key()).Series
							times  = restored.Get(compiler.OwnClock(o.ch.Key())).Series
						)
						Expect(values).To(HaveLen(n))
						Expect(times).To(HaveLen(n))
						for i, s := range values {
							Expect(s.Unmarshal[int64]()).
								To(Equal([]int64{o.scale * int64(from+i)}))
							stamp := telem.TimeStamp(from+i+1) * telem.SecondTS
							Expect(times[i].Unmarshal[telem.TimeStamp]()).
								To(Equal([]telem.TimeStamp{stamp}))
							Expect(s.TimeRange).To(Equal(stamp.SpanRange(1)))
							Expect(times[i].Alignment).To(Equal(s.Alignment))
							if i > 0 {
								Expect(uint64(s.Alignment - values[i-1].Alignment)).
									To(Equal(o.number))
							}
						}
						own := uint32(compiler.OwnClock(o.ch.Key()))
						if from == 0 {
							starts[k] = values[begin-1].Alignment
						}
						for i, key := range out.Frame().RawKeys() {
							if key == o.ch.Key() || uint32(key) == own {
								Expect(visits[i]).To(HaveExactElements(
									calculator.Visit{First: starts[k], Count: n},
								))
							}
						}
						domain := values[0].Alignment.DomainIndex()
						Expect(numbering.Sum(own, domain, weigh)).To(Equal(o.weight))
						if from > 0 {
							numbering.Forget()
							Expect(
								numbering.Sum(own, domain, weigh),
							).To(Equal(o.weight))
						}
					}
				}
				Expect(
					numbering.Sum(uint32(clocks[1]), 1, weigh),
				).To(Equal(uint64(10)))
			},
		)
	})

	Describe("Live", func() {
		var (
			now    telem.TimeStamp
			clocks channel.Keys
			bases  []channel.Channel
			next   [2]uint32
		)
		// openLiveOf opens a live calculator of expression, a format in which %[1]s is
		// fast, its primary, and %[2]s is slow.
		openLiveOf := func(
			ctx context.Context,
			expression string,
			cfgs ...calculator.Config,
		) (*calculator.Calculator, channel.Channel) {
			GinkgoHelper()
			clocks = newClocks(2)
			bases = []channel.Channel{
				{Name: UniqueChannelName(), DataType: telem.Float32T},
				{Name: UniqueChannelName(), DataType: telem.Float32T},
			}
			next = [2]uint32{}
			createInputs(ctx, clocks, &bases)
			return open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				Expression: fmt.Sprintf(expression, bases[0].Name, bases[1].Name),
				Primary:    new(bases[0].Key()),
			}, append([]calculator.Config{{
				Now:     func() telem.TimeStamp { return now },
				Elapsed: func() telem.TimeSpan { return telem.TimeSpan(now) },
			}}, cfgs...)...)
		}
		// openLive opens a live calculator of fast + slow.
		openLive := func(
			ctx context.Context,
			cfgs ...calculator.Config,
		) (*calculator.Calculator, channel.Channel) {
			GinkgoHelper()
			return openLiveOf(ctx, "return %[1]s + %[2]s", cfgs...)
		}
		// frameAt returns a frame that arrives at the second at, with the samples of
		// fast and slow at the given seconds. A fast sample is its second, and a slow
		// sample is 10 times its second.
		frameAt := func(at telem.TimeStamp, fast, slow []telem.TimeStamp) frame.Frame {
			now = at * telem.SecondTS
			var (
				keys   []channel.Key
				series []telem.Series
			)
			for i, seconds := range [][]telem.TimeStamp{fast, slow} {
				if len(seconds) == 0 {
					continue
				}
				values := make([]float32, len(seconds))
				for k, sec := range seconds {
					values[k] = float32(sec) * float32(1+9*i)
				}
				time := telem.NewSeriesSecondsTSV(slices.Clone(seconds)...)
				time.Alignment = telem.NewAlignment(uint32(i+1), next[i])
				next[i] += uint32(len(seconds))
				data := telem.NewSeries(values)
				data.Alignment = time.Alignment
				keys = append(keys, clocks[i], bases[i].Key())
				series = append(series, time, data)
			}
			return frame.NewMulti(keys, series)
		}
		seconds := func(first, last telem.TimeStamp) []telem.TimeStamp {
			var out []telem.TimeStamp
			for sec := first; sec <= last; sec++ {
				out = append(out, sec)
			}
			return out
		}
		stamps := func(fr frame.Frame, calc channel.Channel) []telem.TimeStamp {
			var out []telem.TimeStamp
			for _, s := range fr.TimeOf(calc.Key()).Series {
				for _, st := range s.Unmarshal[telem.TimeStamp]() {
					out = append(out, st/telem.SecondTS)
				}
			}
			return out
		}

		It("Should give one value per primary stamp with the held sample of the "+
			"other input", func(ctx SpecContext) {
			c, calc := openLive(ctx)
			of, changed := MustSucceed2(c.Next(
				ctx,
				clocked(frameAt(5, seconds(1, 5), []telem.TimeStamp{1, 3, 5})),
				frame.Frame{},
			))
			Expect(changed).To(BeTrue())
			out := of.Get(calc.Key()).Series
			Expect(out).To(HaveLen(1))
			Expect(out[0]).To(MatchSeriesDataV[float32](11, 12, 33, 34, 55))
			Expect(out[0].Alignment).To(Equal(telem.NewAlignment(1, 0)))
			Expect(stamps(of, calc)).To(Equal(seconds(1, 5)))
		})

		It("Should give no value before the first sample of the other input", func(
			ctx SpecContext,
		) {
			c, calc := openLive(ctx)
			of, _ := MustSucceed2(c.Next(
				ctx,
				clocked(frameAt(5, seconds(1, 5), []telem.TimeStamp{3, 5})),
				frame.Frame{},
			))
			Expect(of.Get(calc.Key()).Series).To(ConsistOf(
				MatchSeriesDataV[float32](33, 34, 55),
			))
			Expect(stamps(of, calc)).To(Equal(seconds(3, 5)))
		})

		It("Should hold the last sample of the other input over a gap", func(
			ctx SpecContext,
		) {
			c, calc := openLive(ctx)
			of, _ := MustSucceed2(c.Next(
				ctx,
				clocked(
					frameAt(10, seconds(1, 10), []telem.TimeStamp{1, 2, 3, 8, 9, 10}),
				),
				frame.Frame{},
			))
			Expect(of.Get(calc.Key()).Series).To(ConsistOf(
				MatchSeriesDataV[float32](11, 22, 33, 34, 35, 36, 37, 88, 99, 110),
			))
			Expect(stamps(of, calc)).To(Equal(seconds(1, 10)))
		})

		Describe("time.of", func() {
			// openStamps opens a live calculator of expression, as openLiveOf does,
			// whose output takes stamps.
			openStamps := func(
				ctx context.Context,
				expression string,
				cfgs ...calculator.Config,
			) (*calculator.Calculator, channel.Channel) {
				GinkgoHelper()
				clocks = newClocks(2)
				bases = []channel.Channel{
					{Name: UniqueChannelName(), DataType: telem.Float32T},
					{Name: UniqueChannelName(), DataType: telem.Float32T},
				}
				next = [2]uint32{}
				return open(ctx, clocks, &bases, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.TimestampT,
					Expression: fmt.Sprintf(expression, bases[0].Name, bases[1].Name),
				}, append([]calculator.Config{
					{Now: func() telem.TimeStamp { return now }},
				}, cfgs...)...)
			}
			values := func(fr frame.Frame, calc channel.Channel) []telem.TimeStamp {
				var out []telem.TimeStamp
				for _, s := range fr.Get(calc.Key()).Series {
					for _, st := range s.Unmarshal[telem.TimeStamp]() {
						out = append(out, st/telem.SecondTS)
					}
				}
				return out
			}

			It("Should give each sample the stamp of its input", func(ctx SpecContext) {
				c, calc := openStamps(ctx, "return time.of(%[1]s)")
				of, changed := MustSucceed2(c.Next(
					ctx,
					clocked(frameAt(3, seconds(1, 3), nil)),
					frame.Frame{},
				))
				Expect(changed).To(BeTrue())
				Expect(values(of, calc)).To(Equal(seconds(1, 3)))
				Expect(stamps(of, calc)).To(Equal(seconds(1, 3)))
			})

			// The Driver reads the same cases, in driver/arc/calculator_test.cpp.
			var doc struct {
				Cases []struct {
					Name   string `json:"name"`
					Stored struct {
						Values []float32       `json:"values"`
						Start  telem.TimeStamp `json:"start"`
					} `json:"stored"`
					Out telem.TimeStamp `json:"out"`
				} `json:"cases"`
				// OneRead holds what each read of the store gives, the first one first.
				OneRead struct {
					Reads []struct {
						Values []float32         `json:"values"`
						Stamps []telem.TimeStamp `json:"stamps"`
					} `json:"reads"`
					Out telem.TimeStamp `json:"out"`
				} `json:"one_read"`
			}
			Expect(json.Unmarshal(
				MustSucceed(os.ReadFile(loadedStampsPath)),
				&doc,
			)).To(Succeed())
			Expect(doc.Cases).ToNot(BeEmpty())
			for _, shared := range doc.Cases {
				It("Should "+shared.Name, func(ctx SpecContext) {
					stored := make([]telem.TimeStamp, len(shared.Stored.Values))
					for i := range stored {
						stored[i] = (shared.Stored.Start + telem.TimeStamp(i)) *
							telem.SecondTS
					}
					c, calc := openStamps(
						ctx,
						"if %[1]s < 0.0 {\n\treturn time.of(%[1]s)\n}\n"+
							"return time.of(%[2]s)",
						calculator.Config{Load: func(
							context.Context,
							channel.Channel,
							telem.TimeStamp,
							telem.TimeStamp,
							int64,
						) ([]stljoin.Part, error) {
							return []stljoin.Part{{
								Data: telem.NewSeries(shared.Stored.Values),
								Time: telem.NewSeries(stored),
							}}, nil
						}},
					)
					of, _ := MustSucceed2(c.Next(
						ctx,
						clocked(frameAt(18, []telem.TimeStamp{18}, nil)),
						frame.Frame{},
					))
					Expect(values(of, calc)).To(Equal([]telem.TimeStamp{shared.Out}))
					Expect(stamps(of, calc)).To(Equal([]telem.TimeStamp{18}))
				})
			}

			It("Should read a channel once for its values and its stamps", func(
				ctx SpecContext,
			) {
				var (
					shared = doc.OneRead
					reads  int
				)
				c, calc := openStamps(
					ctx,
					"if %[2]s < 7.5 {\n\treturn time.of(%[2]s)\n}\n"+
						"return time.of(%[1]s)",
					calculator.Config{Load: func(
						_ context.Context,
						ch channel.Channel,
						_, _ telem.TimeStamp,
						_ int64,
					) ([]stljoin.Part, error) {
						if ch.Name != bases[1].Name {
							return nil, nil
						}
						stored := shared.Reads[min(reads, len(shared.Reads)-1)]
						reads++
						return []stljoin.Part{{
							Data: telem.NewSeries(stored.Values),
							Time: telem.NewSeriesSecondsTSV(
								slices.Clone(stored.Stamps)...,
							),
						}}, nil
					}},
				)
				of, _ := MustSucceed2(c.Next(
					ctx,
					clocked(frameAt(30, []telem.TimeStamp{30}, nil)),
					frame.Frame{},
				))
				Expect(values(of, calc)).To(Equal([]telem.TimeStamp{shared.Out}))
				Expect(stamps(of, calc)).To(Equal([]telem.TimeStamp{30}))
				Expect(reads).To(Equal(1))
			})

			It(
				"Should not read a channel again for its stamps when its read fails",
				func(
					ctx SpecContext,
				) {
					var (
						failure = errors.New("the store is away")
						reads   int
					)
					c, _ := openStamps(
						ctx,
						"if %[2]s < 7.5 {\n\treturn time.of(%[2]s)\n}\n"+
							"return time.of(%[1]s)",
						calculator.Config{Load: func(
							_ context.Context,
							ch channel.Channel,
							_, _ telem.TimeStamp,
							_ int64,
						) ([]stljoin.Part, error) {
							if ch.Name != bases[1].Name {
								return nil, nil
							}
							if reads++; reads == 1 {
								return nil, failure
							}
							return []stljoin.Part{{
								Data: telem.NewSeriesV[float32](1),
								Time: telem.NewSeriesSecondsTSV(2),
							}}, nil
						}},
					)
					Expect(c.Next(
						ctx,
						clocked(frameAt(30, []telem.TimeStamp{30}, nil)),
						frame.Frame{},
					)).Error().To(MatchError(failure))
					_, changed := MustSucceed2(c.Next(
						ctx,
						clocked(frameAt(31, []telem.TimeStamp{31}, nil)),
						frame.Frame{},
					))
					Expect(changed).To(BeFalse())
					Expect(reads).To(Equal(1))
				},
			)

			It("Should load the stored stamps up to the first streamed one", func(
				ctx SpecContext,
			) {
				var from, end telem.TimeStamp
				c, _ := openStamps(
					ctx,
					"if %[1]s < 0.0 {\n\treturn time.of(%[1]s)\n}\n"+
						"return time.of(%[2]s)",
					calculator.Config{Load: func(
						_ context.Context,
						ch channel.Channel,
						at, before telem.TimeStamp,
						_ int64,
					) ([]stljoin.Part, error) {
						if ch.Name == bases[1].Name {
							from, end = at, before
						}
						return []stljoin.Part{{
							Data: telem.NewSeriesV[float32](200),
							Time: telem.NewSeriesSecondsTSV(2),
						}}, nil
					}},
				)
				MustSucceed2(c.Next(
					ctx,
					clocked(frameAt(20, []telem.TimeStamp{18}, seconds(19, 20))),
					frame.Frame{},
				))
				Expect(from).To(Equal(18 * telem.SecondTS))
				Expect(end).To(Equal(19 * telem.SecondTS))
			})

			It(
				"Should keep each stamp with its sample in a join",
				func(ctx SpecContext) {
					c, calc := openStamps(
						ctx,
						"if %[1]s > 0.0 and %[2]s > 20.0 {\n"+
							"\treturn time.of(%[2]s)\n"+
							"}\n"+
							"return time.of(%[1]s)",
					)
					of, _ := MustSucceed2(c.Next(
						ctx,
						clocked(frameAt(5, seconds(1, 5), []telem.TimeStamp{1, 3, 5})),
						frame.Frame{},
					))
					Expect(values(of, calc)).To(Equal([]telem.TimeStamp{1, 2, 3, 3, 5}))
					Expect(stamps(of, calc)).To(Equal(seconds(1, 5)))
				},
			)
		})

		// stepGroup runs g on a frame that arrives at the second at, with a fast sample
		// at that second and slow samples at the seconds of slow. It returns the
		// statuses that g reports for calc.
		stepGroup := func(
			ctx context.Context,
			g calculator.Group,
			calc channel.Channel,
			at telem.TimeStamp,
			slow ...telem.TimeStamp,
		) []calculator.Status {
			GinkgoHelper()
			var reported []calculator.Status
			g.Next(ctx, clocked(frameAt(at, []telem.TimeStamp{at}, slow)), func(
				_ context.Context,
				key channel.Key,
				_ string,
				st calculator.Status,
			) bool {
				Expect(key).To(Equal(calc.Key()))
				reported = append(reported, st)
				return true
			})
			return reported
		}
		// missingStatus is the status of calc while slow has no sample.
		missingStatus := func(calc channel.Channel) calculator.Status {
			return calculator.Status{
				Name:    calc.Name,
				Variant: status.VariantWarning,
				Message: "Input has no value",
				Description: fmt.Sprintf(
					"%s has no value yet, so %s has no output.",
					bases[1].Name,
					calc.Name,
				),
			}
		}
		runningStatus := func(calc channel.Channel) calculator.Status {
			return calculator.Status{
				Name:    calc.Name,
				Variant: status.VariantSuccess,
				Message: "Calculation running",
			}
		}

		It("Should report an input with no value once, after 4 steps with no output, "+
			"then a success at the first output", func(ctx SpecContext) {
			c, calc := openLive(ctx)
			g := groupOf(c)
			step := func(at telem.TimeStamp, slow ...telem.TimeStamp) []calculator.Status {
				GinkgoHelper()
				return stepGroup(ctx, g, calc, at, slow...)
			}
			for at := telem.TimeStamp(1); at <= 3; at++ {
				Expect(step(at)).To(BeEmpty())
			}
			Expect(step(4)).To(ConsistOf(missingStatus(calc)))
			for at := telem.TimeStamp(5); at <= 20; at++ {
				Expect(step(at)).To(BeEmpty())
			}
			Expect(step(21, 21)).To(ConsistOf(runningStatus(calc)))
			Expect(step(22)).To(BeEmpty())
		})

		It("Should name once an input read for its samples and stamps", func(
			ctx SpecContext,
		) {
			c, calc := openLiveOf(
				ctx,
				"if time.of(%[1]s) < time.of(%[2]s) {\n\treturn %[2]s\n}\nreturn %[1]s",
			)
			g := groupOf(c)
			for at := telem.TimeStamp(1); at <= 3; at++ {
				Expect(stepGroup(ctx, g, calc, at)).To(BeEmpty())
			}
			Expect(stepGroup(ctx, g, calc, 4)).To(ConsistOf(missingStatus(calc)))
		})

		It("Should report an input whose samples are all later than the primary's, "+
			"until the primary reaches them", func(ctx SpecContext) {
			c, calc := openLive(ctx)
			g := groupOf(c)
			Expect(stepGroup(ctx, g, calc, 1, 10)).To(BeEmpty())
			Expect(stepGroup(ctx, g, calc, 2)).To(BeEmpty())
			Expect(stepGroup(ctx, g, calc, 3)).To(BeEmpty())
			Expect(stepGroup(ctx, g, calc, 4)).To(ConsistOf(missingStatus(calc)))
			Expect(stepGroup(ctx, g, calc, 10)).To(ConsistOf(runningStatus(calc)))
		})

		It("Should name in each status an input whose samples it skipped", func(
			ctx SpecContext,
		) {
			c, calc := openLive(ctx)
			g := groupOf(c)
			sentence := fmt.Sprintf(
				"%[1]s may have left out some samples of %[2]s (%[3]d), because their "+
					"times did not arrive. The stored data is complete. Check the "+
					"writer that gives the times of %[2]s.",
				calc.Name, bases[0].Name, bases[0].Key(),
			)
			skipped := calculator.Status{
				Name:        calc.Name,
				Variant:     status.VariantWarning,
				Message:     "Skipped samples of a channel",
				Description: sentence,
			}
			missing := missingStatus(calc)
			missing.Description += " " + sentence
			// A sample of fast with no time, before one that has its time.
			early := telem.NewSeriesV[float32](1)
			early.Alignment = telem.NewAlignment(1, 0)
			next[0] = 1
			g.Next(ctx, clocked(frame.NewUnary(bases[0].Key(), early)), func(
				context.Context, channel.Key, string, calculator.Status,
			) bool {
				defer GinkgoRecover()
				Fail("reported a status while the sample can still get its time")
				return false
			})
			Expect(stepGroup(ctx, g, calc, 2)).To(ConsistOf(skipped))
			var reported []calculator.Status
			for at := telem.TimeStamp(3); at <= 7; at++ {
				reported = append(reported, stepGroup(ctx, g, calc, at)...)
			}
			Expect(reported).To(ConsistOf(missing))
			Expect(stepGroup(ctx, g, calc, 8, 8)).To(ConsistOf(skipped))
			Expect(stepGroup(ctx, g, calc, 9)).To(BeEmpty())
		})

		Context("A newest sample that gave up", func() {
			// data returns samples of base i from alignment at, with no time. Each
			// value is its stamp in seconds.
			data := func(i int, at uint32, values ...float32) frame.Frame {
				ser := telem.NewSeries(values)
				ser.Alignment = telem.NewAlignment(1, at)
				return frame.NewUnary(bases[i].Key(), ser)
			}
			// times returns the times of the samples of base i from alignment at.
			times := func(i int, at uint32, stamps ...telem.TimeStamp) frame.Frame {
				ser := telem.NewSeriesSecondsTSV(stamps...)
				ser.Alignment = telem.NewAlignment(1, at)
				return frame.NewUnary(clocks[i], ser)
			}
			DescribeTable("Should use it once its time comes", func(
				ctx SpecContext,
				expected []float32,
				steps func() []frame.Frame,
			) {
				c, calc := openLive(ctx)
				var got []float32
				for _, in := range steps() {
					of, _ := MustSucceed2(c.Next(ctx, clocked(in), frame.Frame{}))
					got = nil
					for _, ser := range of.Get(calc.Key()).Series {
						got = append(got, ser.Unmarshal[float32]()...)
					}
				}
				Expect(got).To(Equal(expected))
			},
				Entry("and then the newer one", []float32{7}, func() []frame.Frame {
					return []frame.Frame{
						data(1, 0, 1).Extend(times(1, 0, 1)),
						data(1, 1, 2),
						times(1, 2, 3),
						data(0, 0, 4).Extend(times(0, 0, 4)).
							Extend(data(1, 2, 3)).Extend(times(1, 1, 2)),
					}
				}),
				Entry("as the primary, and the newer one in the same step",
					[]float32{7},
					func() []frame.Frame {
						return []frame.Frame{
							data(1, 0, 3).Extend(times(1, 0, 3)),
							data(0, 0, 1),
							times(0, 1, 4),
							data(0, 1, 4).Extend(times(0, 0, 1)),
						}
					},
				),
				Entry("with no newer one", []float32{6}, func() []frame.Frame {
					return []frame.Frame{
						data(1, 0, 1).Extend(times(1, 0, 1)),
						data(1, 1, 2),
						times(1, 2, 3),
						data(0, 0, 4).Extend(times(0, 0, 4)).Extend(times(1, 1, 2)),
					}
				}),
				Entry("or the newer one when its time never comes", []float32{7},
					func() []frame.Frame {
						return []frame.Frame{
							data(1, 0, 1).Extend(times(1, 0, 1)),
							data(1, 1, 2),
							times(1, 2, 3),
							data(0, 0, 4).Extend(times(0, 0, 4)).Extend(data(1, 2, 3)),
						}
					},
				),
			)
		})

		It("Should report nothing when an input gets its first value within 4 steps",
			func(ctx SpecContext) {
				c, calc := openLive(ctx)
				g := groupOf(c)
				for at := telem.TimeStamp(1); at <= 3; at++ {
					Expect(stepGroup(ctx, g, calc, at)).To(BeEmpty())
				}
				Expect(stepGroup(ctx, g, calc, 4, 4)).To(BeEmpty())
				for at := telem.TimeStamp(5); at <= 10; at++ {
					Expect(stepGroup(ctx, g, calc, at)).To(BeEmpty())
				}
			},
		)

		It("Should give an output for each primary frame long after an input was set "+
			"twice, with no status", func(ctx SpecContext) {
			c, calc := openLive(ctx)
			g := groupOf(c)
			for at := telem.TimeStamp(1); at <= 1000; at++ {
				var (
					slow []telem.TimeStamp
					held = float32(10)
				)
				if at == 1 || at == 11 {
					slow = []telem.TimeStamp{at}
				}
				if at >= 11 {
					held = 110
				}
				of, changed := g.Next(
					ctx,
					clocked(frameAt(at, []telem.TimeStamp{at}, slow)),
					func(
						context.Context,
						channel.Key,
						string,
						calculator.Status,
					) bool {
						Fail("reported a status")
						return true
					},
				)
				Expect(changed).To(BeTrue())
				Expect(of.Get(calc.Key()).Series).To(ConsistOf(
					MatchSeriesDataV(float32(at) + held),
				))
			}
		})

		DescribeTable("Should hold a loaded sample of any age before the first "+
			"frame of its input", func(
			ctx SpecContext,
			at telem.TimeStamp,
			expected float32,
		) {
			var loaded []channel.Key
			c, calc := openLive(ctx, calculator.Config{
				Load: func(
					_ context.Context,
					ch channel.Channel,
					first, before telem.TimeStamp,
					count int64,
				) ([]stljoin.Part, error) {
					Expect(first).To(Equal(at * telem.SecondTS))
					Expect(before).To(Equal(telem.TimeStampMax))
					Expect(count).To(BeEquivalentTo(1))
					loaded = append(loaded, ch.Key())
					return []stljoin.Part{{
						Data: telem.NewSeriesV[float32](200),
						Time: telem.NewSeriesSecondsTSV(2),
					}}, nil
				},
			})
			of, _ := MustSucceed2(c.Next(
				ctx,
				clocked(frameAt(at, []telem.TimeStamp{at}, nil)),
				frame.Frame{},
			))
			Expect(loaded).To(Equal([]channel.Key{bases[1].Key()}))
			Expect(of.Get(calc.Key()).Series).To(ConsistOf(
				MatchSeriesDataV(expected),
			))
		},
			Entry("3 s after it", telem.TimeStamp(5), float32(205)),
			Entry("1 day after it", telem.TimeStamp(86_402), float32(86_602)),
		)

		It(
			"Should give a loaded sample in the unit of its input",
			func(ctx SpecContext) {
				clocks, next = newClocks(2), [2]uint32{}
				bases = []channel.Channel{
					{Name: UniqueChannelName(), DataType: telem.Float32T},
					{
						Name:     UniqueChannelName(),
						DataType: telem.Int16T,
						Units:    map[channel.UnitKey]string{0: "bar", 1: "kPa"},
						Unit:     1,
					},
				}
				createInputs(ctx, clocks, &bases)
				c, calc := open(ctx, nil, nil, calctestutil.Calculation{
					Name: UniqueChannelName(),
					Expression: fmt.Sprintf(
						"return %s + f32(%s)", bases[0].Name, bases[1].Name,
					),
					Primary: new(bases[0].Key()),
				}, calculator.Config{
					Units: MustSucceed(framerSvc.NewUnitReader(
						ctx, framer.UnitSelection{}, channel.Keys{bases[1].Key()},
					)),
					Load: func(
						context.Context,
						channel.Channel,
						telem.TimeStamp,
						telem.TimeStamp,
						int64,
					) ([]stljoin.Part, error) {
						return []stljoin.Part{{
							Data: telem.NewSeriesV(4.1),
							Time: telem.NewSeriesSecondsTSV(2),
						}}, nil
					},
				})
				of, _ := MustSucceed2(c.Next(
					ctx, clocked(frameAt(5, seconds(5, 5), nil)), frame.Frame{},
				))
				Expect(of.Get(calc.Key()).Series).To(ConsistOf(
					MatchSeriesDataV[float32](415),
				))
			},
		)
	})

	inUnit := func(key uint16, s telem.Series) telem.Series {
		s.Unit = key
		return s
	}

	// Each case gives the series of a channel of dt that was in bar, then in V, and is
	// in kPa now. want holds the samples that a calculation in the unit with key takes.
	DescribeTable("ConvertParts",
		func(
			ctx SpecContext,
			dt telem.DataType,
			key uint16,
			want telem.Series,
			series ...telem.Series,
		) {
			ch := channel.Channel{
				RawKey:   1,
				DataType: dt,
				Units:    map[channel.UnitKey]string{0: "bar", 1: "V", 2: "kPa"},
				Unit:     2,
			}
			mod := compiler.Module{Calculation: calculation.Calculation{
				Units: []channel.UnitUse{
					{Channel: ch.Key(), Unit: channel.UnitKey(key)},
				},
			}}
			r := units.NewReader(nil)
			Expect(r.Set(
				framer.UnitSelection{Keys: map[channel.Key]uint16{ch.Key(): key}},
				map[channel.Key]distchannel.Channel{ch.Key(): ch.Distribution()},
			)).To(Succeed())
			var stamps []telem.TimeStamp
			parts := make([]stljoin.Part, 0, len(series))
			for _, data := range series {
				first := len(stamps)
				for range data.Len() {
					stamps = append(stamps, telem.TimeStamp(len(stamps)))
				}
				parts = append(parts, stljoin.Part{
					Data: data, Time: telem.NewSeries(stamps[first:]),
				})
			}
			data, time := []byte{}, []byte{}
			for _, p := range MustSucceed(
				calculator.ConvertParts(ctx, mod, r, ch, parts),
			) {
				Expect(p.Data.DataType).To(Equal(want.DataType))
				data, time = append(data, p.Data.Data...), append(time, p.Time.Data...)
			}
			Expect(data).To(Equal(want.Data))
			last := stamps[len(stamps)-int(want.Len()):]
			Expect(time).To(Equal(telem.NewSeries(last).Data))
		},
		Entry("in the unit, then the data type",
			telem.Int16T, uint16(2), telem.NewSeriesV[int16](410, 420),
			telem.NewSeriesV(4.1, 4.2),
		),
		Entry("with the fractions of a unit that the channel had",
			telem.Int16T, uint16(0), telem.NewSeriesV(4.15, 4.2),
			telem.NewSeriesV(4.15), inUnit(2, telem.NewSeriesV[int16](420)),
		),
		Entry("of several data types",
			telem.Float64T, uint16(2), telem.NewSeriesV(1.0, 2, 4.5),
			inUnit(2, telem.NewSeriesV[float32](1, 2)),
			inUnit(2, telem.NewSeriesV(4.5)),
		),
		Entry("but none from before text that no number holds",
			telem.Int64T, uint16(2), telem.NewSeriesV[int64](4),
			inUnit(2, telem.NewSeriesV[int64](3)), telem.NewSeriesV("a", "b"),
			inUnit(2, telem.NewSeriesV[int64](4)),
		),
		Entry("but none from before a unit that does not convert",
			telem.Float64T, uint16(2), telem.NewSeriesV(420.0),
			telem.NewSeriesV(4.1), inUnit(1, telem.NewSeriesV(1.5)),
			telem.NewSeriesV(4.2),
		),
		Entry("but only the last one of a series with one out of range",
			telem.Uint8T, uint16(2), telem.NewSeriesV[uint8](5),
			inUnit(2, telem.NewSeriesV[int64](1, 300, 5)),
		),
		Entry("but none when the last one is out of range",
			telem.Uint8T, uint16(2), telem.NewSeries([]uint8{}),
			inUnit(2, telem.NewSeriesV[int64](1, 300)),
		),
	)

	Describe("No primary", func() {
		var (
			now telem.TimeStamp
			// unit is the time between the samples of an input.
			unit   telem.TimeSpan
			clocks channel.Keys
			bases  []channel.Channel
			graph  calculator.Config
		)
		BeforeEach(func() {
			now, unit = 0, telem.Second
			graph = calculator.Config{
				TimeKeys: new(calculator.TimeKeys),
				Now:      func() telem.TimeStamp { return now },
				Elapsed:  func() telem.TimeSpan { return telem.TimeSpan(now) },
			}
		})
		// openSum opens a live calculator of the sum of two channels, on one clock or
		// on a clock each.
		openSum := func(ctx context.Context, count int) (
			*calculator.Calculator,
			channel.Channel,
		) {
			GinkgoHelper()
			clocks = newClocks(count)
			bases = []channel.Channel{
				{Name: UniqueChannelName(), DataType: telem.Int64T},
				{Name: UniqueChannelName(), DataType: telem.Int64T},
			}
			return open(ctx, clocks, &bases, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s + %s", bases[0].Name, bases[1].Name),
			}, graph)
		}
		// samples returns the series of base i with a sample at each of units, which is
		// scale times its unit, and its time.
		samples := func(i int, scale int64, units ...int64) frame.Frame {
			values := make([]int64, len(units))
			stamps := make([]telem.TimeStamp, len(units))
			for k, at := range units {
				values[k] = at * scale
				stamps[k] = telem.TimeStamp(at) * telem.TimeStamp(unit)
			}
			time, data := telem.NewSeries(stamps), telem.NewSeries(values)
			time.Alignment = telem.NewAlignment(1, uint32(units[0]))
			data.Alignment = time.Alignment
			return frame.NewMulti(
				[]channel.Key{clocks[min(i, len(clocks)-1)], bases[i].Key()},
				[]telem.Series{time, data},
			)
		}
		// expectOutput asserts that fr holds only values of calc at units, on the clock
		// of the calculation of clock.
		expectOutput := func(
			fr frame.Frame,
			calc, clock channel.Channel,
			units []telem.TimeStamp,
			values []int64,
		) {
			GinkgoHelper()
			own := compiler.OwnClock(clock.Key())
			// Without a leading input, each output has a series of its own.
			var (
				gotValues = make([]int64, 0, len(values))
				gotStamps = make([]telem.TimeStamp, 0, len(units))
			)
			for _, s := range fr.Get(calc.Key()).Series {
				gotValues = append(gotValues, s.Unmarshal[int64]()...)
			}
			for _, s := range fr.Get(own).Series {
				for _, stamp := range s.Unmarshal[telem.TimeStamp]() {
					gotStamps = append(gotStamps, stamp/telem.TimeStamp(unit))
				}
			}
			Expect(gotValues).To(Equal(values))
			Expect(gotStamps).To(Equal(units))
			Expect(fr.Count()).To(Equal(
				len(fr.Get(calc.Key()).Series) + len(fr.Get(own).Series),
			))
			for _, s := range fr.Entries() {
				Expect(s.Clock).To(Equal(uint32(own)))
			}
		}

		It("Should give an output at each stamp of inputs on one clock, on a clock of "+
			"its own", func(ctx SpecContext) {
			c, calc := openSum(ctx, 1)
			now = 3 * telem.SecondTS
			fr := samples(0, 1, 1, 2, 3).
				Append(bases[1].Key(), samples(1, 10, 1, 2, 3).Get(bases[1].Key()).Series[0])
			of, changed := groupOf(c).Next(ctx, clocked(fr), saveReport)
			Expect(changed).To(BeTrue())
			expectOutput(
				of,
				calc,
				calc,
				[]telem.TimeStamp{1, 2, 3},
				[]int64{11, 22, 33},
			)
			_, waits := groupOf(c).Wait()
			Expect(waits).To(BeFalse())
		})

		It("Should report the text of a join error with no validation suffix", func(
			ctx SpecContext,
		) {
			c, _ := openSum(ctx, 1)
			var fr frame.Frame
			for key, s := range samples(0, 1, 1, 2, 3).Entries() {
				s.AlignmentMultiple = 2
				fr = fr.Append(key, s)
			}
			var reported []calculator.Status
			_, changed := groupOf(c).Next(ctx, clocked(fr), func(
				_ context.Context,
				_ channel.Key,
				_ string,
				st calculator.Status,
			) bool {
				reported = append(reported, st)
				return true
			})
			Expect(changed).To(BeFalse())
			Expect(reported).To(ConsistOf(And(
				HaveField("Message", "Failed to run calculation"),
				HaveField(
					"Description", "input 0 steps its alignment by 2, not 1",
				),
			)))
		})

		It("Should give the samples that wait for an input once Wait passes with no "+
			"sample of it", func(ctx SpecContext) {
			// Only an input that can lead makes the join wait, so both are fast.
			unit = 500 * telem.Millisecond
			c, calc := openSum(ctx, 2)
			g := groupOf(c)
			now = 5 * telem.SecondTS
			fr := samples(0, 1, 1, 2, 3).Extend(samples(1, 10, 1, 2, 3, 4, 5))
			of, _ := g.Next(ctx, clocked(fr), saveReport)
			expectOutput(
				of,
				calc,
				calc,
				[]telem.TimeStamp{1, 2, 3},
				[]int64{11, 22, 33},
			)
			wait := MustBeOK(g.Wait())
			// An input has stopped once more than Stop passed.
			Expect(wait).To(Equal(arcjoin.Stop + 1))
			now = now.Add(wait)
			of, changed := g.Next(ctx, frame.Frame{}, saveReport)
			Expect(changed).To(BeTrue())
			expectOutput(of, calc, calc, []telem.TimeStamp{4, 5}, []int64{43, 53})
			_, waits := g.Wait()
			Expect(waits).To(BeFalse())
		})

		// split returns the samples of base i at units, in series that end at each
		// position of cuts.
		split := func(i int, scale int64, units []int64, cuts ...int) frame.Frame {
			var (
				fr   frame.Frame
				from int
			)
			for _, to := range append(cuts, len(units)) {
				fr = fr.Extend(samples(i, scale, units[from:to]...))
				from = to
			}
			return fr
		}

		DescribeTable("Should keep each series of an input that waits for another one",
			func(ctx SpecContext, bCuts, aCuts []int) {
				unit = 500 * telem.Millisecond
				c, calc := openSum(ctx, 2)
				g := groupOf(c)
				now = 5 * telem.SecondTS
				fr := samples(0, 1, 1, 2, 3).Extend(samples(1, 10, 1, 2, 3))
				of, _ := g.Next(ctx, clocked(fr), saveReport)
				expectOutput(
					of,
					calc,
					calc,
					[]telem.TimeStamp{1, 2, 3},
					[]int64{11, 22, 33},
				)
				units := []int64{4, 5, 6, 7, 8}
				_, changed := g.Next(
					ctx,
					clocked(split(1, 10, units, bCuts...)),
					saveReport,
				)
				Expect(changed).To(BeFalse())
				of, _ = g.Next(ctx, clocked(split(0, 1, units, aCuts...)), saveReport)
				expectOutput(
					of,
					calc,
					calc,
					[]telem.TimeStamp{4, 5, 6, 7, 8},
					[]int64{44, 55, 66, 77, 88},
				)
			},
			Entry("one series", nil, nil),
			Entry("two series", []int{2}, nil),
			Entry("a series for each sample", []int{1, 2, 3, 4}, nil),
			Entry("several series of both inputs", []int{1, 2, 3, 4}, []int{1, 3}),
		)

		DescribeTable("Should join each series of one frame",
			func(ctx SpecContext, primary int, aCuts, bCuts []int) {
				unit = 500 * telem.Millisecond
				clocks = newClocks(2)
				bases = []channel.Channel{
					{Name: UniqueChannelName(), DataType: telem.Int64T},
					{Name: UniqueChannelName(), DataType: telem.Int64T},
				}
				createInputs(ctx, clocks, &bases)
				calculation := calctestutil.Calculation{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Expression: fmt.Sprintf(
						"return %s + %s",
						bases[0].Name,
						bases[1].Name,
					),
				}
				if primary >= 0 {
					calculation.Primary = new(bases[primary].Key())
				}
				c, calc := open(ctx, nil, nil, calculation, graph)
				g := groupOf(c)
				var values []int64
				for _, units := range [][]int64{{1, 2, 3}, {4, 5, 6, 7, 8}} {
					now = telem.TimeStamp(units[len(units)-1]) * telem.TimeStamp(unit)
					var a, b []int
					if len(units) == 5 {
						a, b = aCuts, bCuts
					}
					fr := split(0, 1, units, a...).Extend(split(1, 10, units, b...))
					of, _ := g.Next(ctx, clocked(fr), saveReport)
					for _, s := range of.Get(calc.Key()).Series {
						values = append(values, s.Unmarshal[int64]()...)
					}
				}
				Expect(values).To(Equal([]int64{11, 22, 33, 44, 55, 66, 77, 88}))
			},
			Entry("no primary, more of b", -1, nil, []int{1, 2, 3, 4}),
			Entry("no primary, more of a", -1, []int{1, 2, 3, 4}, nil),
			Entry("no primary, some of each", -1, []int{2}, []int{1, 3, 4}),
			Entry("a named primary, more of the other", 0, nil, []int{1, 2, 3, 4}),
			Entry("a named primary, more of it", 0, []int{1, 2, 3, 4}, nil),
		)

		It("Should take the series of one frame as one arrival", func(ctx SpecContext) {
			unit = 500 * telem.Millisecond
			graph.Elapsed = func() telem.TimeSpan {
				now++
				return telem.TimeSpan(now)
			}
			c, _ := openSum(ctx, 2)
			g := groupOf(c)
			for i := range int64(4) {
				now = telem.TimeStamp(i+1) * telem.SecondTS
				a := []int64{2*i + 1, 2*i + 2}
				if i == 3 {
					a = append(a, 2*i+3)
				}
				fr := split(0, 1, a[:2], 1).Extend(samples(1, 10, a...))
				_, changed := g.Next(ctx, clocked(fr), saveReport)
				Expect(changed).To(BeTrue())
			}
			// The last sample of the second input waits for the first one, which sends
			// each second, so it stops after three of them.
			Expect(MustBeOK(g.Wait())).To(
				BeNumerically("~", 3*telem.Second, telem.Millisecond),
			)
		})

		It("Should keep each series of an input that waits for a named primary", func(
			ctx SpecContext,
		) {
			clocks = newClocks(2)
			bases = []channel.Channel{
				{Name: UniqueChannelName(), DataType: telem.Int64T},
				{Name: UniqueChannelName(), DataType: telem.Int64T},
			}
			createInputs(ctx, clocks, &bases)
			c, calc := open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s + %s", bases[0].Name, bases[1].Name),
				Primary:    new(bases[0].Key()),
			}, graph)
			g := groupOf(c)
			units := []int64{1, 2, 3, 4}
			_, changed := g.Next(ctx, clocked(split(1, 10, units, 1, 2, 3)), saveReport)
			Expect(changed).To(BeFalse())
			of, _ := g.Next(ctx, clocked(samples(0, 1, units...)), saveReport)
			values := make([]int64, 0, 4)
			for _, s := range of.Get(calc.Key()).Series {
				values = append(values, s.Unmarshal[int64]()...)
			}
			Expect(values).To(Equal([]int64{11, 22, 33, 44}))
		})

		DescribeTable(
			"Should join the newest sample after one frame that brings the late "+
				"stamps of an input and its next series",
			func(
				ctx SpecContext,
				dataFirst bool,
				stamps ...[]int64,
			) {
				unit = 10 * telem.Millisecond
				clocks = newClocks(2)
				bases = []channel.Channel{
					{Name: UniqueChannelName(), DataType: telem.Int64T},
					{Name: UniqueChannelName(), DataType: telem.Int64T},
				}
				createInputs(ctx, clocks, &bases)
				c, calc := open(ctx, nil, nil, calctestutil.Calculation{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Expression: fmt.Sprintf(
						"return %s + %s",
						bases[0].Name,
						bases[1].Name,
					),
					Primary: new(bases[0].Key()),
				}, graph)
				g := groupOf(c)
				step := func(at int64, fr frame.Frame) []int64 {
					now = telem.TimeStamp(at) * telem.TimeStamp(unit)
					of, _ := g.Next(ctx, clocked(fr), saveReport)
					values := make([]int64, 0, 1)
					for _, s := range of.Get(calc.Key()).Series {
						values = append(values, s.Unmarshal[int64]()...)
					}
					return values
				}
				Expect(step(110, samples(0, 1, 110).Extend(samples(1, 1000, 110)))).
					To(Equal([]int64{110_110}))
				late := samples(1, 1000, 111, 112)
				Expect(step(112, late.KeepKeys(set.New(bases[1].Key())))).To(BeEmpty())
				var times frame.Frame
				for _, units := range stamps {
					times = times.Extend(
						samples(1, 1000, units...).KeepKeys(set.New(clocks[1])),
					)
				}
				fr := samples(1, 1000, 113).KeepKeys(set.New(bases[1].Key()))
				if dataFirst {
					fr = fr.Extend(times)
				} else {
					fr = times.Extend(fr)
				}
				Expect(step(113, fr)).To(BeEmpty())
				Expect(step(118, samples(0, 1, 118).Extend(samples(1, 1000, 117)))).
					To(Equal([]int64{117_118}))
			},
			Entry(
				"a time series for each, first",
				false,
				[]int64{111, 112},
				[]int64{113},
			),
			Entry(
				"a time series for each, last",
				true,
				[]int64{111, 112},
				[]int64{113},
			),
			Entry("one time series over both, first", false, []int64{111, 112, 113}),
			Entry("one time series over both, last", true, []int64{111, 112, 113}),
		)

		DescribeTable(
			"Should join each sample of two inputs whose late stamps come beside "+
				"their next series",
			func(ctx SpecContext, stamps ...[]int64) {
				unit = 10 * telem.Millisecond
				clocks = newClocks(2)
				bases = []channel.Channel{
					{Name: UniqueChannelName(), DataType: telem.Int64T},
					{Name: UniqueChannelName(), DataType: telem.Int64T},
				}
				createInputs(ctx, clocks, &bases)
				c, calc := open(ctx, nil, nil, calctestutil.Calculation{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Expression: fmt.Sprintf(
						"return %s + %s",
						bases[0].Name,
						bases[1].Name,
					),
					Primary: new(bases[0].Key()),
				}, graph)
				g := groupOf(c)
				step := func(at int64, fr frame.Frame) []int64 {
					now = telem.TimeStamp(at) * telem.TimeStamp(unit)
					of, _ := g.Next(ctx, clocked(fr), saveReport)
					values := make([]int64, 0, 1)
					for _, s := range of.Get(calc.Key()).Series {
						values = append(values, s.Unmarshal[int64]()...)
					}
					return values
				}
				both := func(units ...int64) frame.Frame {
					return samples(0, 1, units...).Extend(samples(1, 1000, units...))
				}
				Expect(step(110, both(110))).To(Equal([]int64{110_110}))
				late, data := both(111, 112), set.New(bases[0].Key(), bases[1].Key())
				Expect(step(112, late.KeepKeys(data))).To(BeEmpty())
				fr := both(113).KeepKeys(data)
				for _, units := range stamps {
					fr = fr.Extend(both(units...).KeepKeys(set.New(clocks...)))
				}
				Expect(step(113, fr)).To(Equal([]int64{111_111, 112_112, 113_113}))
				Expect(step(118, samples(0, 1, 118).Extend(samples(1, 1000, 117)))).
					To(Equal([]int64{117_118}))
			},
			Entry("in a time series for each", []int64{111, 112}, []int64{113}),
			Entry("in one time series over both", []int64{111, 112, 113}),
		)

		It("Should keep each series that a calculation gives to the next one", func(
			ctx SpecContext,
		) {
			// Two slow inputs have no lead, so each output has a series of its own.
			unit = 2 * telem.Second
			c, calc := openSum(ctx, 2)
			next, chained := open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s * 2 + %s", calc.Name, bases[0].Name),
			}, graph)
			now = 20 * telem.SecondTS
			fr := samples(0, 1, 1, 2, 3, 4).Extend(samples(1, 10, 1, 2, 3, 4))
			of, _ := groupOf(c, next).Next(ctx, clocked(fr), saveReport)
			Expect(of.Get(calc.Key()).Series).To(HaveLen(4))
			values := make([]int64, 0, 4)
			for _, s := range of.Get(chained.Key()).Series {
				values = append(values, s.Unmarshal[int64]()...)
			}
			Expect(values).To(Equal([]int64{23, 46, 69, 92}))
		})

		It("Should time a calculation of its output with the same clock", func(
			ctx SpecContext,
		) {
			c, calc := openSum(ctx, 1)
			reader, read := open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s * 2", calc.Name),
			}, graph)
			now = telem.SecondTS
			fr := samples(0, 1, 1).
				Append(bases[1].Key(), samples(1, 10, 1).Get(bases[1].Key()).Series[0])
			of, _ := groupOf(c, reader).Next(ctx, clocked(fr), saveReport)
			expectOutput(
				of.KeepKeys(set.New(read.Key(), compiler.OwnClock(calc.Key()))),
				read,
				calc,
				[]telem.TimeStamp{1},
				[]int64{22},
			)
		})

		It(
			"Should keep its clock while another calculator of it opens and closes",
			func(
				ctx SpecContext,
			) {
				c, calc := openSum(ctx, 1)
				next := MustOpenContext(
					calculator.Open(ctx, calculator.Config{Module: c.Module()}, graph),
				)
				Expect(c.Close(ctx)).To(Succeed())
				now = telem.SecondTS
				fr := samples(0, 1, 1).
					Append(bases[1].Key(), samples(1, 10, 1).Get(bases[1].Key()).Series[0])
				of, _ := groupOf(next).Next(ctx, clocked(fr), saveReport)
				expectOutput(of, calc, calc, []telem.TimeStamp{1}, []int64{11})
			},
		)
	})

	Describe("Strings", func() {
		var (
			clocks channel.Keys
			bases  []channel.Channel
		)
		// openStrings opens a calculator of expr over a number channel and a string
		// channel on two clocks. expr names the number with %[1]s and the string with
		// %[2]s, and primary is the position of the primary, 0 or 1.
		openStrings := func(
			ctx context.Context,
			dataType telem.DataType,
			expr string,
			primary int,
			history bool,
		) (*calculator.Calculator, channel.Channel) {
			GinkgoHelper()
			clocks = newClocks(2)
			bases = []channel.Channel{
				{Name: UniqueChannelName(), DataType: telem.Float32T},
				{Name: UniqueChannelName(), DataType: telem.StringT},
			}
			cfg := calculator.Config{
				Now:     func() telem.TimeStamp { return 5 * telem.SecondTS },
				Elapsed: func() telem.TimeSpan { return 5 * telem.Second },
			}
			if history {
				cfg = calculator.Config{
					History: &calculator.History{
						Numbering: new(calculator.Numbering),
						Until:     func() telem.TimeStamp { return telem.TimeStampMax },
					},
				}
			}
			createInputs(ctx, clocks, &bases)
			return open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   dataType,
				Expression: fmt.Sprintf(expr, bases[0].Name, bases[1].Name),
				Primary:    new(bases[primary].Key()),
			}, cfg)
		}
		// frameOf returns a frame of the number channel at numberTime, holding 1, 2, 3,
		// and so on, and of the string channel at stringTime, holding values.
		frameOf := func(numberTime, stringTime telem.Series, values []string) frame.Frame {
			numberTime.Alignment = telem.NewAlignment(1, 0)
			numbers := make([]float32, numberTime.Len())
			for i := range numbers {
				numbers[i] = float32(i + 1)
			}
			numberData := telem.NewSeries(numbers)
			numberData.Alignment = numberTime.Alignment
			stringTime.Alignment = telem.NewAlignment(2, 0)
			stringData := telem.NewSeriesV(values...)
			stringData.Alignment = stringTime.Alignment
			return frame.NewMulti(
				[]channel.Key{
					clocks[0], bases[0].Key(), clocks[1], bases[1].Key(),
				},
				[]telem.Series{numberTime, numberData, stringTime, stringData},
			)
		}

		DescribeTable("Should join a string input at the stamps of the primary", func(
			ctx SpecContext,
			history bool,
			dataType telem.DataType,
			expr string,
			primary int,
			alignment telem.Alignment,
			stamps telem.Series,
			expected telem.Series,
		) {
			c, calc := openStrings(ctx, dataType, expr, primary, history)
			of, changed := MustSucceed2(c.Next(ctx, clocked(frameOf(
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
				telem.NewSeriesSecondsTSV(1, 3, 5),
				[]string{"a", "bbb", "ccccc"},
			)), frame.Frame{}))
			Expect(changed).To(BeTrue())
			out := of.Get(calc.Key()).Series
			Expect(out).To(HaveLen(1))
			Expect(out[0]).To(MatchSeriesData(expected))
			Expect(out[0].Alignment).To(Equal(alignment))
			Expect(of.TimeOf(calc.Key()).Series).To(HaveExactElements(
				MatchSeriesData(stamps),
			))
		},
			Entry("live, with a number output",
				false, telem.Float32T, "return %[1]s + f32(len(%[2]s))",
				0,
				telem.NewAlignment(1, 0),
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
				telem.NewSeriesV[float32](2, 3, 6, 7, 10),
			),
			Entry("history, with a number output",
				true, telem.Float32T, "return %[1]s + f32(len(%[2]s))",
				0,
				telem.NewAlignment(1, 0),
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
				telem.NewSeriesV[float32](2, 3, 6, 7, 10),
			),
			Entry("live, with a string output",
				false, telem.StringT, "return str(%[1]s) + %[2]s",
				0,
				telem.NewAlignment(1, 0),
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
				telem.NewSeriesV("1a", "2a", "3bbb", "4bbb", "5ccccc"),
			),
			Entry("history, with a string output",
				true, telem.StringT, "return str(%[1]s) + %[2]s",
				0,
				telem.NewAlignment(1, 0),
				telem.NewSeriesSecondsTSV(1, 2, 3, 4, 5),
				telem.NewSeriesV("1a", "2a", "3bbb", "4bbb", "5ccccc"),
			),
			Entry("live, with the string input as the primary",
				false, telem.StringT, "return %[2]s + str(%[1]s)",
				1,
				telem.NewAlignment(2, 0),
				telem.NewSeriesSecondsTSV(1, 3, 5),
				telem.NewSeriesV("a1", "bbb3", "ccccc5"),
			),
			Entry("history, with the string input as the primary",
				true, telem.StringT, "return %[2]s + str(%[1]s)",
				1,
				telem.NewAlignment(2, 0),
				telem.NewSeriesSecondsTSV(1, 3, 5),
				telem.NewSeriesV("a1", "bbb3", "ccccc5"),
			),
		)

		It("Should calculate a history step of long strings past the strings limit "+
			"of one sample", func(ctx SpecContext) {
			c, calc := openStrings(
				ctx,
				telem.Float32T,
				"return %[1]s + f32(len(%[2]s))",
				0,
				true,
			)
			const n = 32768
			stamps := make([]telem.TimeStamp, n)
			values := make([]string, n)
			expected := make([]float32, n)
			for i := range n {
				stamps[i] = telem.TimeStamp(i+1) * telem.MillisecondTS
				values[i] = strings.Repeat("a", 512)
				expected[i] = float32(i + 1 + 512)
			}
			of, _ := MustSucceed2(c.Next(ctx, clocked(frameOf(
				telem.NewSeries(stamps),
				telem.NewSeries(slices.Clone(stamps)),
				values,
			)), frame.Frame{}))
			Expect(of.Get(calc.Key()).Series).To(HaveExactElements(
				MatchSeriesDataV(expected...),
			))
		})

		// literalStep opens a calculator that returns a literal of size bytes on each
		// sample, which earns no credit from a string input. It returns the frame of a
		// history step of 32,768 samples.
		literalStep := func(
			ctx SpecContext,
			literal string,
		) (*calculator.Calculator, channel.Channel, frame.Frame) {
			GinkgoHelper()
			c, calc := openStrings(ctx, telem.StringT, "if %[1]s >= 0.0 {\n"+
				"return \""+literal+"\"\n}\nreturn \"\"", 0, true)
			stamps := make([]telem.TimeStamp, 32768)
			for i := range stamps {
				stamps[i] = telem.TimeStamp(i+1) * telem.MillisecondTS
			}
			return c, calc, frameOf(
				telem.NewSeries(stamps),
				telem.NewSeries(slices.Clone(stamps)),
				make([]string, len(stamps)),
			)
		}

		It("Should calculate a history step whose literal outputs stay within the "+
			"strings limit", func(ctx SpecContext) {
			literal := strings.Repeat("a", 400)
			c, calc, fr := literalStep(ctx, literal)
			of, _ := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			expected := make([]string, 32768)
			for i := range expected {
				expected[i] = literal
			}
			Expect(of.Get(calc.Key()).Series).To(HaveExactElements(
				MatchSeriesDataV(expected...),
			))
		})

		It("Should fail a history step whose literal outputs pass the strings limit",
			func(ctx SpecContext) {
				c, _, fr := literalStep(ctx, strings.Repeat("a", 600))
				Expect(c.Next(ctx, clocked(fr), frame.Frame{})).Error().
					To(MatchError(stlstrings.ErrLimit))
			})
	})

	Describe("Loop budget", func() {
		It("Should fail a step whose expression never stops", func(ctx SpecContext) {
			base := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			c, _ := open(ctx, nil, &base, calctestutil.Calculation{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Expression: fmt.Sprintf(
					"for {}\nreturn %s * 2",
					base[0].Name,
				),
			})
			fr := frame.NewUnary(base[0].Key(), telem.NewSeriesV[int64](1))
			Expect(c.Next(ctx, clocked(fr), frame.Frame{})).Error().
				To(MatchError(fmt.Sprintf(
					"The program ran more than %d loop iterations and function calls "+
						"in one cycle.",
					runtime.DefaultLoopBudget,
				)))
		})

		It("Should run a loop that stays under the budget", func(ctx SpecContext) {
			base := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			c, calc := open(ctx, nil, &base, calctestutil.Calculation{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Expression: fmt.Sprintf(
					"n := 0\nfor n < 1000 {\nn = n + 1\n}\nreturn %s + n",
					base[0].Name,
				),
			})
			fr := frame.NewUnary(base[0].Key(), telem.NewSeriesV[int64](1))
			of, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			Expect(changed).To(BeTrue())
			Expect(of.Get(calc.Key()).Series[0]).To(MatchSeriesDataV[int64](1001))
		})
	})

	Describe("Alignment", func() {
		Specify("Single alignment propagation", func(ctx SpecContext) {
			base := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			c, calc := open(ctx, nil, &base, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s * 2", base[0].Name),
			})
			d := telem.NewSeriesV[int64](10, 20, 30)
			d.Alignment = telem.NewAlignment(100, 50)
			fr := frame.NewUnary(base[0].Key(), d)
			of, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			Expect(changed).To(BeTrue())
			od := of.Get(calc.Key()).Series[0]
			Expect(od).To(MatchSeriesDataV[int64](20, 40, 60))
			Expect(od.Alignment).To(Equal(telem.NewAlignment(100, 50)))
		})

		Specify("Multiple alignments accumulation", func(ctx SpecContext) {
			bases := []channel.Channel{
				{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				},
				{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				},
			}
			c, calc := open(ctx, nil, &bases, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s + %s", bases[0].Name, bases[1].Name),
			})
			d1 := telem.NewSeriesV[int64](1, 2)
			d1.Alignment = telem.NewAlignment(10, 5)
			d2 := telem.NewSeriesV[int64](3, 4)
			d2.Alignment = telem.NewAlignment(20, 3)
			fr := frame.NewMulti(
				[]channel.Key{bases[0].Key(), bases[1].Key()},
				[]telem.Series{d1, d2},
			)
			of, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			Expect(changed).To(BeTrue())
			od := of.Get(calc.Key()).Series[0]
			Expect(od).To(MatchSeriesDataV[int64](4, 6))
			Expect(od.Alignment).To(Equal(telem.NewAlignment(30, 8)))
		})

		Specify("Alignment persistence across calls", func(ctx SpecContext) {
			base := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			c, calc := open(ctx, nil, &base, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s + 5", base[0].Name),
			})
			d1 := telem.NewSeriesV[int64](1)
			d1.Alignment = telem.NewAlignment(15, 2)
			fr1 := frame.NewUnary(base[0].Key(), d1)
			of, changed := MustSucceed2(c.Next(ctx, clocked(fr1), frame.Frame{}))
			Expect(changed).To(BeTrue())
			od := of.Get(calc.Key()).Series[0]
			Expect(od).To(MatchSeriesDataV[int64](6))
			Expect(od.Alignment).To(Equal(telem.NewAlignment(15, 2)))
			d2 := telem.NewSeriesV[int64](2)
			d2.Alignment = telem.NewAlignment(25, 7)
			fr2 := frame.NewUnary(base[0].Key(), d2)
			of, changed = MustSucceed2(c.Next(ctx, clocked(fr2), frame.Frame{}))
			Expect(changed).To(BeTrue())
			od = of.Get(calc.Key()).Series[0]
			Expect(od).To(MatchSeriesDataV[int64](7))
			Expect(od.Alignment).To(Equal(telem.NewAlignment(25, 7)))
		})

		Specify("Mixed alignment sources", func(ctx SpecContext) {
			bases := []channel.Channel{
				{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				},
				{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				},
				{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				},
			}
			c, calc := open(ctx, nil, &bases, calctestutil.Calculation{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Expression: fmt.Sprintf(
					"return %s + %s + %s",
					bases[0].Name,
					bases[1].Name,
					bases[2].Name,
				),
			})
			d1 := telem.NewSeriesV[int64](1)
			d1.Alignment = telem.NewAlignment(10, 3)
			d2 := telem.NewSeriesV[int64](2)
			d3 := telem.NewSeriesV[int64](3)
			d3.Alignment = telem.NewAlignment(5, 1)
			fr := frame.NewMulti(
				[]channel.Key{bases[0].Key(), bases[1].Key(), bases[2].Key()},
				[]telem.Series{d1, d2, d3},
			)
			of, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			Expect(changed).To(BeTrue())
			od := of.Get(calc.Key()).Series[0]
			Expect(od).To(MatchSeriesDataV[int64](6))
			Expect(od.Alignment).To(Equal(telem.NewAlignment(15, 4)))
		})
	})

	Describe("Channel Configurations", func() {
		Specify("Two virtual channels", func(ctx SpecContext) {
			bases := []channel.Channel{
				{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				},
				{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				},
			}
			c, calc := open(ctx, nil, &bases, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				Expression: fmt.Sprintf("return %s - %s", bases[0].Name, bases[1].Name),
			})
			fr := frame.NewMulti(
				[]channel.Key{bases[0].Key(), bases[1].Key()},
				[]telem.Series{
					telem.NewSeriesV[float32](10.5, 20.5, 30.5),
					telem.NewSeriesV[float32](0.5, 1.5, 2.5),
				},
			)
			of, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			Expect(changed).To(BeTrue())
			Expect(
				of.Get(calc.Key()).Series[0],
			).To(MatchSeriesDataV[float32](10.0, 19.0, 28.0))
		})

		Specify("Three virtual channels", func(ctx SpecContext) {
			bases := []channel.Channel{
				{
					Name:     UniqueChannelName(),
					DataType: telem.Int32T,
					Virtual:  true,
				},
				{
					Name:     UniqueChannelName(),
					DataType: telem.Int32T,
					Virtual:  true,
				},
				{
					Name:     UniqueChannelName(),
					DataType: telem.Int32T,
					Virtual:  true,
				},
			}
			c, calc := open(ctx, nil, &bases, calctestutil.Calculation{
				Name:     UniqueChannelName(),
				DataType: telem.Int32T,
				Expression: fmt.Sprintf(
					"return %s * %s + %s",
					bases[0].Name,
					bases[1].Name,
					bases[2].Name,
				),
			})
			fr := frame.NewMulti(
				[]channel.Key{bases[0].Key(), bases[1].Key(), bases[2].Key()},
				[]telem.Series{
					telem.NewSeriesV[int32](2, 3),
					telem.NewSeriesV[int32](4, 5),
					telem.NewSeriesV[int32](1, 2),
				},
			)
			of, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			Expect(changed).To(BeTrue())
			Expect(
				of.Get(calc.Key()).Series[0],
			).To(MatchSeriesDataV[int32](9, 17))
		})

		Specify("Single persisted channel", func(ctx SpecContext) {
			clocks := newClocks(1)
			bases := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Float64T,
			}}
			c, calc := open(ctx, clocks, &bases, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float64T,
				Expression: fmt.Sprintf("return %s / 2", bases[0].Name),
			})
			stamps := telem.NewSeriesSecondsTSV(1, 2, 3)
			stamps.Alignment = telem.NewAlignment(10, 5)
			valData := telem.NewSeriesV(100.0, 200.0, 300.0)
			valData.Alignment = telem.NewAlignment(10, 5)
			fr := frame.NewMulti(
				[]channel.Key{clocks[0], bases[0].Key()},
				[]telem.Series{stamps, valData},
			)
			of, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			Expect(changed).To(BeTrue())
			Expect(
				of.Get(calc.Key()).Series[0],
			).To(MatchSeriesDataV(50.0, 100.0, 150.0))
			Expect(of.TimeOf(calc.Key()).Series[0]).To(MatchSeriesDataV(
				1*telem.SecondTS, 2*telem.SecondTS, 3*telem.SecondTS,
			))
			Expect(
				of.TimeOf(calc.Key()).Series[0].Alignment,
			).To(Equal(telem.NewAlignment(10, 5)))
			for _, k := range []channel.Key{calc.Key(), clocks[0]} {
				Expect(of.Get(k).Series[0].Clock).To(Equal(uint32(clocks[0])))
			}
		})

		Specify("Should send no stamps for a calculation whose inputs pair by arrival",
			func(ctx SpecContext) {
				bases := []channel.Channel{
					{Name: UniqueChannelName(), DataType: telem.Int64T, Virtual: true},
				}
				c, calc := open(ctx, nil, &bases, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", bases[0].Name),
				})
				Expect(clockOf(calc)).To(BeZero())
				virtData := telem.NewSeriesV[int64](1, 2, 3)
				virtData.Alignment = telem.NewAlignment(20, 0)
				of, changed := MustSucceed2(c.Next(
					ctx,
					clocked(frame.NewUnary(bases[0].Key(), virtData)),
					frame.Frame{},
				))
				Expect(changed).To(BeTrue())
				Expect(of.KeysSlice()).To(ConsistOf(calc.Key()))
				Expect(of.Get(calc.Key()).Series[0].Clock).To(BeZero())
			},
		)

		Specify(
			"Should time the output of a stored channel by the clock "+
				"of each series it came from",
			func(ctx SpecContext) {
				base := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Float64T,
				}
				Create(ctx, db, channelSvc, &base)
				c, calc := open(ctx, nil, nil, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float64T,
					Expression: fmt.Sprintf("return %s * 2", base.Name),
				})
				Expect(clockOf(calc)).To(Equal(compiler.PickedClock))
				// next sends the samples of base at seconds on clock, as a writer that
				// storage gave clock sends them, and returns the output.
				next := func(
					clock channel.Key,
					alignment telem.Alignment,
					seconds ...telem.TimeStamp,
				) frame.Frame {
					GinkgoHelper()
					stamps := telem.NewSeriesSecondsTSV(slices.Clone(seconds)...)
					values := make([]float64, len(seconds))
					for i, sec := range seconds {
						values[i] = float64(sec)
					}
					data := telem.NewSeries(values)
					stamps.Alignment, data.Alignment = alignment, alignment
					stamps.Clock, data.Clock = uint32(clock), uint32(clock)
					of, changed := MustSucceed2(c.Next(
						ctx,
						frame.NewMulti(
							[]channel.Key{clock, base.Key()},
							[]telem.Series{stamps, data},
						),
						frame.Frame{},
					))
					Expect(changed).To(BeTrue())
					Expect(of.Get(calc.Key()).Series).To(HaveLen(1))
					out := of.Get(calc.Key()).Series[0]
					Expect(out.Clock).To(Equal(uint32(clock)))
					Expect(out.Alignment).To(Equal(alignment))
					times := of.TimeOf(calc.Key()).Series
					Expect(times).To(HaveLen(1))
					Expect(times[0].Clock).To(Equal(uint32(clock)))
					Expect(
						times[0],
					).To(MatchSeriesData(telem.NewSeriesSecondsTSV(slices.Clone(seconds)...)))
					return of
				}
				first, second := channel.Key(9001), channel.Key(9002)
				of := next(first, telem.NewAlignment(1, 0), 1, 2, 3)
				Expect(of.Get(calc.Key()).Series[0]).To(MatchSeriesDataV(2.0, 4.0, 6.0))
				of = next(second, telem.NewAlignment(4, 0), 4, 5)
				Expect(of.Get(calc.Key()).Series[0]).To(MatchSeriesDataV(8.0, 10.0))
				Expect(of.Get(first).Series).To(BeEmpty())
			},
		)

		Specify("Two persisted channels on one clock", func(ctx SpecContext) {
			clocks := newClocks(1)
			bases := []channel.Channel{
				{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
				},
				{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
				},
			}
			createInputs(ctx, clocks, &bases)
			c, calc := open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s + %s", bases[0].Name, bases[1].Name),
				Primary:    new(bases[0].Key()),
			})
			stamps := telem.NewSeriesSecondsTSV(10, 20, 30)
			stamps.Alignment = telem.NewAlignment(5, 2)
			tempData := telem.NewSeriesV[int64](15, 25, 35)
			tempData.Alignment = telem.NewAlignment(5, 2)
			pressureData := telem.NewSeriesV[int64](5, 10, 15)
			pressureData.Alignment = telem.NewAlignment(5, 2)
			fr := frame.NewMulti(
				[]channel.Key{clocks[0], bases[0].Key(), bases[1].Key()},
				[]telem.Series{stamps, tempData, pressureData},
			)
			of, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			Expect(changed).To(BeTrue())
			Expect(
				of.Get(calc.Key()).Series[0],
			).To(MatchSeriesDataV[int64](20, 35, 50))
			Expect(of.TimeOf(calc.Key()).Series[0]).To(MatchSeriesDataV(
				10*telem.SecondTS, 20*telem.SecondTS, 30*telem.SecondTS,
			))
			Expect(
				of.TimeOf(calc.Key()).Series[0].Alignment,
			).To(Equal(stamps.Alignment))
		})

		Specify("Omitted channel holds its last sample", func(ctx SpecContext) {
			clocks := newClocks(1)
			bases := []channel.Channel{
				{Name: UniqueChannelName(), DataType: telem.Int64T},
				{Name: UniqueChannelName(), DataType: telem.Int64T},
			}
			createInputs(ctx, clocks, &bases)
			c, calc := open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s + %s", bases[0].Name, bases[1].Name),
				Primary:    new(bases[0].Key()),
			})
			stamps := telem.NewSeriesSecondsTSV(10, 20, 30)
			stamps.Alignment = telem.NewAlignment(5, 0)
			aData := telem.NewSeriesV[int64](15, 25, 35)
			aData.Alignment = telem.NewAlignment(5, 0)
			bData := telem.NewSeriesV[int64](5, 10, 15)
			bData.Alignment = telem.NewAlignment(5, 0)
			MustSucceed2(c.Next(ctx, clocked(frame.NewMulti(
				[]channel.Key{clocks[0], bases[0].Key(), bases[1].Key()},
				[]telem.Series{stamps, aData, bData},
			)), frame.Frame{}))
			stamps = telem.NewSeriesSecondsTSV(40)
			stamps.Alignment = telem.NewAlignment(6, 0)
			aData = telem.NewSeriesV[int64](45)
			aData.Alignment = telem.NewAlignment(6, 0)
			of, changed := MustSucceed2(c.Next(ctx, clocked(frame.NewMulti(
				[]channel.Key{clocks[0], bases[0].Key()},
				[]telem.Series{stamps, aData},
			)), frame.Frame{}))
			Expect(changed).To(BeTrue())
			Expect(of.Get(calc.Key()).Series[0]).To(MatchSeriesDataV[int64](60))
			Expect(of.TimeOf(calc.Key()).Series[0]).To(MatchSeriesDataV(
				40 * telem.SecondTS,
			))
		})

		Specify("Omitted channel with no prior sample yields nothing", func(
			ctx SpecContext,
		) {
			clocks := newClocks(1)
			bases := []channel.Channel{
				{Name: UniqueChannelName(), DataType: telem.Int64T},
				{Name: UniqueChannelName(), DataType: telem.Int64T},
			}
			createInputs(ctx, clocks, &bases)
			c, calc := open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s + %s", bases[0].Name, bases[1].Name),
				Primary:    new(bases[0].Key()),
			})
			stamps := telem.NewSeriesSecondsTSV(10)
			stamps.Alignment = telem.NewAlignment(5, 0)
			aData := telem.NewSeriesV[int64](15)
			aData.Alignment = telem.NewAlignment(5, 0)
			of, changed := MustSucceed2(c.Next(ctx, clocked(frame.NewMulti(
				[]channel.Key{clocks[0], bases[0].Key()},
				[]telem.Series{stamps, aData},
			)), frame.Frame{}))
			Expect(changed).To(BeFalse())
			Expect(of.Get(calc.Key()).Len()).To(BeZero())
		})

		Specify("Omitted channel holds through two omissions", func(ctx SpecContext) {
			clocks := newClocks(1)
			bases := []channel.Channel{
				{Name: UniqueChannelName(), DataType: telem.Int64T},
				{Name: UniqueChannelName(), DataType: telem.Int64T},
			}
			createInputs(ctx, clocks, &bases)
			c, calc := open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s + %s", bases[0].Name, bases[1].Name),
				Primary:    new(bases[0].Key()),
			})
			next := func(
				domain uint32,
				stamp telem.TimeStamp,
				keys []channel.Key,
				values ...int64,
			) {
				GinkgoHelper()
				stamps := telem.NewSeriesSecondsTSV(stamp)
				stamps.Alignment = telem.NewAlignment(domain, 0)
				series := append(make([]telem.Series, 0, 1+len(values)), stamps)
				for _, v := range values {
					d := telem.NewSeriesV[int64](v)
					d.Alignment = telem.NewAlignment(domain, 0)
					series = append(series, d)
				}
				of, changed := MustSucceed2(c.Next(
					ctx,
					clocked(frame.NewMulti(
						append([]channel.Key{clocks[0]}, keys...),
						series,
					)),
					frame.Frame{},
				))
				Expect(changed).To(BeTrue())
				Expect(of.Get(calc.Key()).Series[0]).To(
					MatchSeriesDataV[int64](values[0] + 5),
				)
				Expect(of.TimeOf(calc.Key()).Series[0]).To(MatchSeriesDataV(
					stamp * telem.SecondTS,
				))
			}
			next(5, 10, []channel.Key{bases[0].Key(), bases[1].Key()}, 15, 5)
			next(6, 20, []channel.Key{bases[0].Key()}, 25)
			next(7, 30, []channel.Key{bases[0].Key()}, 35)
		})

		Specify("Two persisted channels on a clock each", func(ctx SpecContext) {
			clocks := newClocks(2)
			bases := []channel.Channel{
				{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
				},
				{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
				},
			}
			createInputs(ctx, clocks, &bases)
			c, calc := open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				Expression: fmt.Sprintf("return %s * %s", bases[0].Name, bases[1].Name),
				Primary:    new(bases[0].Key()),
			})
			stamps1 := telem.NewSeriesSecondsTSV(1, 2)
			stamps1.Alignment = telem.NewAlignment(3, 1)
			voltageData := telem.NewSeriesV[float32](2.0, 4.0)
			voltageData.Alignment = telem.NewAlignment(3, 1)
			stamps2 := telem.NewSeriesV(
				500*telem.MillisecondTS,
				1500*telem.MillisecondTS,
			)
			stamps2.Alignment = telem.NewAlignment(7, 3)
			currentData := telem.NewSeriesV[float32](3.0, 5.0)
			currentData.Alignment = telem.NewAlignment(7, 3)
			fr := frame.NewMulti(
				[]channel.Key{
					clocks[0],
					bases[0].Key(),
					clocks[1],
					bases[1].Key(),
				},
				[]telem.Series{stamps1, voltageData, stamps2, currentData},
			)
			of, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			Expect(changed).To(BeTrue())
			Expect(
				of.Get(calc.Key()).Series[0],
			).To(MatchSeriesDataV[float32](6.0, 20.0))
			Expect(of.TimeOf(calc.Key()).Series[0]).To(MatchSeriesData(stamps1))
			Expect(
				of.TimeOf(calc.Key()).Series[0].Alignment,
			).To(Equal(stamps1.Alignment))
		})

		Specify("Mixed virtual and persisted", func(ctx SpecContext) {
			clocks := newClocks(1)
			bases := []channel.Channel{
				{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
				},
				{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				},
			}
			createInputs(ctx, clocks, &bases)
			c, calc := open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s - %s", bases[0].Name, bases[1].Name),
				Primary:    new(bases[0].Key()),
			})
			stamps := telem.NewSeriesSecondsTSV(5, 10)
			stamps.Alignment = telem.NewAlignment(8, 4)
			persistedData := telem.NewSeriesV[int64](100, 200)
			persistedData.Alignment = telem.NewAlignment(8, 4)
			virtualData := telem.NewSeriesV[int64](30, 50)
			virtualData.Alignment = telem.NewAlignment(12, 2)
			fr := frame.NewMulti(
				[]channel.Key{clocks[0], bases[0].Key(), bases[1].Key()},
				[]telem.Series{stamps, persistedData, virtualData},
			)
			of, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			Expect(changed).To(BeTrue())
			// The input with no clock holds its newest sample.
			Expect(
				of.Get(calc.Key()).Series[0],
			).To(MatchSeriesDataV[int64](50, 150))
			Expect(
				of.TimeOf(calc.Key()).Series[0].Alignment,
			).To(Equal(stamps.Alignment))
		})
	})

	Describe("Data Types", func() {
		Specify("Float32", func(ctx SpecContext) {
			bases := []channel.Channel{
				{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				},
				{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				},
			}
			c, calc := open(ctx, nil, &bases, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				Expression: fmt.Sprintf("return %s / %s", bases[0].Name, bases[1].Name),
			})
			fr := frame.NewMulti(
				[]channel.Key{bases[0].Key(), bases[1].Key()},
				[]telem.Series{
					telem.NewSeriesV[float32](10.0, 20.0, 30.0),
					telem.NewSeriesV[float32](2.0, 4.0, 5.0),
				},
			)
			of, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			Expect(changed).To(BeTrue())
			Expect(
				of.Get(calc.Key()).Series[0],
			).To(MatchSeriesDataV[float32](5.0, 5.0, 6.0))
		})
	})

	Describe("Input data type changes", func() {
		// openDoubled opens a calculation that doubles a float32 virtual input.
		openDoubled := func(
			ctx SpecContext,
		) (*calculator.Calculator, channel.Channel, channel.Key) {
			GinkgoHelper()
			base := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}}
			c, calc := open(ctx, nil, &base, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float32T,
				Expression: "return " + base[0].Name + " * 2",
			})
			return c, base[0], calc.Key()
		}

		// at returns s at sample a of the first domain.
		at := func(s telem.Series, a uint32) telem.Series {
			s.Alignment = telem.NewAlignment(0, a)
			return s
		}

		It("Should keep calculating when an input changes its data type", func(
			ctx SpecContext,
		) {
			c, in, out := openDoubled(ctx)
			of, changed := MustSucceed2(c.Next(
				ctx,
				clocked(frame.NewUnary(in.Key(), telem.NewSeriesV[float32](1.5))),
				frame.Frame{},
			))
			Expect(changed).To(BeTrue())
			Expect(of.Get(out).Series[0]).To(MatchSeriesDataV[float32](3))
			of, changed = MustSucceed2(c.Next(
				ctx,
				clocked(frame.NewUnary(in.Key(), at(telem.NewSeriesV[int16](4), 1))),
				frame.Frame{},
			))
			Expect(changed).To(BeTrue())
			Expect(of.Get(out).Series[0]).To(MatchSeriesDataV[float32](8))
		})

		It("Should fail a step whose number input holds text, then keep calculating",
			func(ctx SpecContext) {
				c, in, out := openDoubled(ctx)
				Expect(c.Next(
					ctx,
					clocked(frame.NewUnary(in.Key(), telem.NewSeriesV("a"))),
					frame.Frame{},
				)).Error().To(MatchError(fmt.Sprintf(
					"channel %s (%d): cannot convert a string series to float32",
					in.Name,
					in.Key(),
				)))
				of, changed := MustSucceed2(c.Next(
					ctx,
					clocked(
						frame.NewUnary(in.Key(), at(telem.NewSeriesV[float32](2), 1)),
					),
					frame.Frame{},
				))
				Expect(changed).To(BeTrue())
				Expect(of.Get(out).Series[0]).To(MatchSeriesDataV[float32](4))
			},
		)
	})

	Describe("Accumulation", func() {
		Specify("Time after data", func(ctx SpecContext) {
			clocks := newClocks(1)
			bases := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
			}}
			c, calc := open(ctx, clocks, &bases, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s * 3", bases[0].Name),
			})
			dataOnly := telem.NewSeriesV[int64](10, 20, 30)
			dataOnly.Alignment = telem.NewAlignment(5, 2)
			fr1 := frame.NewUnary(bases[0].Key(), dataOnly)
			of, changed := MustSucceed2(c.Next(ctx, clocked(fr1), frame.Frame{}))
			Expect(changed).To(BeFalse())
			stamps := telem.NewSeriesSecondsTSV(1, 2, 3)
			stamps.Alignment = telem.NewAlignment(5, 2)
			fr2 := frame.NewUnary(clocks[0], stamps)
			of, changed = MustSucceed2(c.Next(ctx, clocked(fr2), of))
			Expect(changed).To(BeTrue())
			Expect(
				of.Get(calc.Key()).Series[0],
			).To(MatchSeriesDataV[int64](30, 60, 90))
			Expect(of.TimeOf(calc.Key()).Series[0]).To(MatchSeriesDataV(
				1*telem.SecondTS, 2*telem.SecondTS, 3*telem.SecondTS,
			))
			Expect(
				of.TimeOf(calc.Key()).Series[0].Alignment,
			).To(Equal(telem.NewAlignment(5, 2)))
		})

		Specify(
			"Sequential channel arrivals at the same stamps",
			func(ctx SpecContext) {
				clocks := newClocks(1)
				bases := []channel.Channel{
					{
						Name:     UniqueChannelName(),
						DataType: telem.Float64T,
					},
					{
						Name:     UniqueChannelName(),
						DataType: telem.Float64T,
					},
				}
				createInputs(ctx, clocks, &bases)
				c, calc := open(ctx, nil, nil, calctestutil.Calculation{
					Name:     UniqueChannelName(),
					DataType: telem.Float64T,
					Expression: fmt.Sprintf(
						"return %s + %s",
						bases[0].Name,
						bases[1].Name,
					),
					Primary: new(bases[0].Key()),
				})
				stamps := telem.NewSeriesSecondsTSV(1, 2, 3)
				stamps.Alignment = telem.NewAlignment(5, 1)
				ch2Data := telem.NewSeriesV(1.0, 2.0, 3.0)
				ch2Data.Alignment = telem.NewAlignment(5, 1)
				fr1 := frame.NewMulti(
					[]channel.Key{clocks[0], bases[1].Key()},
					[]telem.Series{stamps, ch2Data},
				)
				_, changed := MustSucceed2(c.Next(ctx, clocked(fr1), frame.Frame{}))
				Expect(changed).To(BeFalse())
				ch1Data := telem.NewSeriesV(10.0, 20.0, 30.0)
				ch1Data.Alignment = telem.NewAlignment(5, 1)
				fr2 := frame.NewMulti(
					[]channel.Key{clocks[0], bases[0].Key()},
					[]telem.Series{stamps, ch1Data},
				)
				of, changed := MustSucceed2(c.Next(ctx, clocked(fr2), frame.Frame{}))
				Expect(changed).To(BeTrue())
				Expect(
					of.Get(calc.Key()).Series[0],
				).To(MatchSeriesDataV(11.0, 22.0, 33.0))
				Expect(of.TimeOf(calc.Key()).Series[0]).To(MatchSeriesDataV(
					1*telem.SecondTS, 2*telem.SecondTS, 3*telem.SecondTS,
				))
				Expect(
					of.TimeOf(calc.Key()).Series[0].Alignment,
				).To(Equal(stamps.Alignment))
			},
		)

		Specify("Different clocks from different writers", func(ctx SpecContext) {
			clocks := newClocks(2)
			bases := []channel.Channel{
				{
					Name:     UniqueChannelName(),
					DataType: telem.Float64T,
				},
				{
					Name:     UniqueChannelName(),
					DataType: telem.Float64T,
				},
			}
			createInputs(ctx, clocks, &bases)
			c, calc := open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float64T,
				Expression: fmt.Sprintf("return %s + %s", bases[0].Name, bases[1].Name),
				Primary:    new(bases[0].Key()),
			})
			stamps2 := telem.NewSeriesV(
				500*telem.MillisecondTS,
				1500*telem.MillisecondTS,
				2500*telem.MillisecondTS,
			)
			stamps2.Alignment = telem.NewAlignment(8, 0)
			ch2Data := telem.NewSeriesV(1.0, 2.0, 3.0)
			ch2Data.Alignment = telem.NewAlignment(8, 0)
			fr1 := frame.NewMulti(
				[]channel.Key{clocks[1], bases[1].Key()},
				[]telem.Series{stamps2, ch2Data},
			)
			_, changed := MustSucceed2(c.Next(ctx, clocked(fr1), frame.Frame{}))
			Expect(changed).To(BeFalse())
			stamps1 := telem.NewSeriesSecondsTSV(1, 2, 3)
			stamps1.Alignment = telem.NewAlignment(5, 0)
			ch1Data := telem.NewSeriesV(10.0, 20.0, 30.0)
			ch1Data.Alignment = telem.NewAlignment(5, 0)
			fr2 := frame.NewMulti(
				[]channel.Key{clocks[0], bases[0].Key()},
				[]telem.Series{stamps1, ch1Data},
			)
			of, changed := MustSucceed2(c.Next(ctx, clocked(fr2), frame.Frame{}))
			Expect(changed).To(BeTrue())
			Expect(
				of.Get(calc.Key()).Series[0],
			).To(MatchSeriesDataV(11.0, 22.0, 33.0))
			Expect(of.TimeOf(calc.Key()).Series[0]).To(MatchSeriesData(stamps1))
		})
	})

	It("Operations", func(ctx SpecContext) {
		clocks := newClocks(1)
		base := []channel.Channel{{
			Name:     UniqueChannelName(),
			DataType: telem.Int64T,
		}}
		c, calc := open(ctx, clocks, &base, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Int64T,
			Expression: "return " + base[0].Name,
			Operations: []calculation.Operation{{
				Variant: calculation.AvgOperation{
					Window: calculation.Window{Duration: new(6 * telem.Second)},
				},
			}},
		})
		d := telem.NewSeriesV[int64](10, 20, 30)
		i := telem.NewSeriesSecondsTSV(1, 2, 3)
		d.Alignment = telem.NewAlignment(1, 0)
		i.Alignment = d.Alignment
		fr := frame.NewMulti(
			[]channel.Key{clocks[0], base[0].Key()},
			[]telem.Series{i, d},
		)
		o, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
		Expect(changed).To(BeTrue())
		Expect(o.Len()).To(BeEquivalentTo(1))
		Expect(
			o.TimeOf(calc.Key()).Series[0],
		).To(MatchSeriesData(telem.NewSeriesSecondsTSV(3)))
		Expect(o.Get(calc.Key()).Series[0]).To(MatchSeriesDataV[int64](20))

		d = telem.NewSeriesV[int64](40, 50, 60)
		i = telem.NewSeriesSecondsTSV(4, 5, 6)
		d.Alignment = telem.NewAlignment(1, 3)
		i.Alignment = d.Alignment
		fr = frame.NewMulti(
			[]channel.Key{clocks[0], base[0].Key()},
			[]telem.Series{i, d},
		)
		o, changed = MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
		Expect(changed).To(BeTrue())
		// The window [0s, 6s) ends at 5s, and the window [6s, 12s) starts at 6s.
		stamps := make([]telem.TimeStamp, 0, o.TimeOf(calc.Key()).Len())
		values := make([]int64, 0, o.Get(calc.Key()).Len())
		for _, s := range o.TimeOf(calc.Key()).Series {
			stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
		}
		for _, s := range o.Get(calc.Key()).Series {
			values = append(values, s.Unmarshal[int64]()...)
		}
		Expect(
			stamps,
		).To(Equal([]telem.TimeStamp{5 * telem.SecondTS, 6 * telem.SecondTS}))
		Expect(values).To(Equal([]int64{30, 60}))
	})

	It("Should never reset a window with no duration on time", func(ctx SpecContext) {
		clocks := newClocks(1)
		base := []channel.Channel{{
			Name:     UniqueChannelName(),
			DataType: telem.Int64T,
		}}
		c, calc := open(ctx, clocks, &base, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Int64T,
			Expression: "return " + base[0].Name,
			Operations: []calculation.Operation{{Variant: calculation.AvgOperation{}}},
		})
		next := func(start uint32, stamps, data telem.Series) []int64 {
			GinkgoHelper()
			data.Alignment = telem.NewAlignment(1, start)
			stamps.Alignment = data.Alignment
			fr := frame.NewMulti(
				[]channel.Key{clocks[0], base[0].Key()},
				[]telem.Series{stamps, data},
			)
			o, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			Expect(changed).To(BeTrue())
			values := make([]int64, 0, o.Get(calc.Key()).Len())
			for _, s := range o.Get(calc.Key()).Series {
				values = append(values, s.Unmarshal[int64]()...)
			}
			return values
		}
		Expect(next(
			0,
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV[int64](10, 20, 30),
		)).To(Equal([]int64{20}))
		Expect(next(
			3,
			telem.NewSeriesSecondsTSV(100, 200, 300),
			telem.NewSeriesV[int64](40, 50, 60),
		)).To(Equal([]int64{35}))
	})

	It("Should average the samples of every series that waited for its times", func(
		ctx SpecContext,
	) {
		clocks := newClocks(1)
		base := []channel.Channel{{Name: UniqueChannelName(), DataType: telem.Int64T}}
		c, calc := open(ctx, clocks, &base, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Int64T,
			Expression: "return " + base[0].Name,
			Operations: []calculation.Operation{{Variant: calculation.AvgOperation{}}},
		})
		for i, value := range []int64{10, 20, 60} {
			data := telem.NewSeriesV(value)
			data.Alignment = telem.NewAlignment(1, uint32(i))
			_, changed := MustSucceed2(c.Next(
				ctx, clocked(frame.NewUnary(base[0].Key(), data)), frame.Frame{},
			))
			Expect(changed).To(BeFalse())
		}
		stamps := telem.NewSeriesSecondsTSV(1, 2, 3)
		stamps.Alignment = telem.NewAlignment(1, 0)
		o, changed := MustSucceed2(c.Next(
			ctx, clocked(frame.NewUnary(clocks[0], stamps)), frame.Frame{},
		))
		Expect(changed).To(BeTrue())
		series := o.Get(calc.Key()).Series
		Expect(series).ToNot(BeEmpty())
		Expect(series[len(series)-1].ValueAt[int64](-1)).To(BeEquivalentTo(30))
	})

	It("Should compute samples that come after their stamps once older stamps came "+
		"again", func(ctx SpecContext) {
		clocks := newClocks(1)
		base := []channel.Channel{{Name: UniqueChannelName(), DataType: telem.Int64T}}
		c, calc := open(ctx, clocks, &base, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Int64T,
			Expression: "return " + base[0].Name + " * 2",
		})
		next := func(at uint32, key channel.Key, s telem.Series) framer.Frame {
			GinkgoHelper()
			s.Alignment = telem.NewAlignment(1, at)
			o, _ := MustSucceed2(c.Next(
				ctx, clocked(frame.NewUnary(key, s)), frame.Frame{},
			))
			return o
		}
		first := telem.NewSeriesSecondsTSV(1, 2, 3)
		next(0, base[0].Key(), telem.NewSeriesV[int64](1))
		next(0, clocks[0], first)
		next(3, clocks[0], telem.NewSeriesSecondsTSV(4, 5, 6))
		next(0, clocks[0], first)
		o := next(3, base[0].Key(), telem.NewSeriesV[int64](4, 5, 6))
		Expect(o.Get(calc.Key()).Series).To(HaveExactElements(
			MatchSeriesData(telem.NewSeriesV[int64](8, 10, 12)),
		))
		Expect(o.TimeOf(calc.Key()).Series).To(HaveExactElements(
			MatchSeriesData(telem.NewSeriesSecondsTSV(4, 5, 6)),
		))
	})

	Describe("Reset channel", func() {
		It(
			"Should fail to compile when its reset channel is no longer a boolean",
			func(ctx SpecContext) {
				reset := channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.BooleanT,
					Virtual:  true,
				}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).Create(ctx, &reset)
				})).To(Succeed())
				base := []channel.Channel{{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &base)
				})).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: "return " + base[0].Name,
					Operations: []calculation.Operation{{
						Variant: calculation.MaxOperation{
							Window: calculation.Window{Reset: new(reset.Key())},
						},
					}},
				}))
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).
						ChangeDataType(ctx, reset.Key(), telem.Uint8T)
				})).To(Succeed())
				Expect(compiler.Compile(ctx, db, compiler.Config{
					ChannelService: channelSvc,
					Channel:        calc,
					Calculation:    MustSucceed(creator.CalculationOf(ctx, calc.Key())),
				})).Error().To(MatchError(ContainSubstring("type mismatch")))
			},
		)
	})

	It(
		"Should compute derivative operation with type promotion",
		func(ctx SpecContext) {
			clocks := newClocks(1)
			base := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
			}}
			c, calc := open(ctx, clocks, &base, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float64T,
				Expression: "return " + base[0].Name,
				Operations: []calculation.Operation{
					{Variant: calculation.DerivativeOperation{}},
				},
			})
			d := telem.NewSeriesV[int64](10, 20, 40)
			i := telem.NewSeriesSecondsTSV(1, 2, 4)
			d.Alignment = telem.NewAlignment(1, 0)
			i.Alignment = d.Alignment
			fr := frame.NewMulti(
				[]channel.Key{clocks[0], base[0].Key()},
				[]telem.Series{i, d},
			)
			o, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			Expect(changed).To(BeTrue())
			Expect(o.Len()).To(BeEquivalentTo(3))
			result := o.Get(calc.Key()).Series[0].Unmarshal[float64]()
			Expect(result).To(HaveLen(3))
			Expect(result[0]).To(BeNumerically("~", 0.0, 0.01))
			Expect(result[1]).To(BeNumerically("~", 10.0, 0.01))
			Expect(result[2]).To(BeNumerically("~", 10.0, 0.01))

			d = telem.NewSeriesV[int64](70)
			i = telem.NewSeriesSecondsTSV(7)
			d.Alignment = telem.NewAlignment(1, 3)
			i.Alignment = d.Alignment
			fr = frame.NewMulti(
				[]channel.Key{clocks[0], base[0].Key()},
				[]telem.Series{i, d},
			)
			o, changed = MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			Expect(changed).To(BeTrue())
			result = o.Get(calc.Key()).Series[0].Unmarshal[float64]()
			Expect(result).To(HaveLen(1))
			Expect(result[0]).To(BeNumerically("~", 10.0, 0.01))
		},
	)

	DescribeTable("Should convert a derivative to the unit of its channel",
		func(
			ctx SpecContext,
			unit, rate string,
			data telem.Series,
			expected ...any,
		) {
			clocks := newClocks(1)
			bases := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: data.DataType,
				Units:    map[channel.UnitKey]string{0: unit},
			}}
			createInputs(ctx, clocks, &bases)
			out := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Float64T,
				Expression: "return " + bases[0].Name,
				Operations: []calculation.Operation{
					{Variant: calculation.DerivativeOperation{}},
				},
			}))
			out.Units = map[channel.UnitKey]string{0: rate}
			Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).
				Set(ctx, &out)).To(Succeed())
			record := MustSucceed(creator.CalculationOf(ctx, out.Key()))
			c := MustOpenContext(calculator.Open(ctx, calculator.Config{
				Module: MustSucceed(compiler.Compile(ctx, db, compiler.Config{
					ChannelService: channelSvc,
					Channel:        out,
					Calculation:    record,
					Clocks: MustSucceed(
						creator.Calculation.Clocks(ctx, db, record.Reads),
					),
				})),
			}))
			fr := frame.NewMulti(
				[]channel.Key{clocks[0], bases[0].Key()},
				[]telem.Series{telem.NewSeriesSecondsTSV(1, 2, 4), data},
			)
			of, _ := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
			Expect(of.Get(out.Key()).Series).To(HaveLen(1))
			Expect(of.Get(out.Key()).Series[0].Unmarshal[float64]()).
				To(HaveExactElements(expected...))
		},
		Entry("in another unit of time", "psi", "psi/min",
			telem.NewSeriesV[float64](10, 11, 15), 0.0, 60.0, 120.0),
		Entry("of whole numbers that overflow in the other unit", "psi", "psi/min",
			telem.NewSeriesV[int16](30000, 30001, 30005), 0.0, 60.0, 120.0),
		Entry("of whole numbers that are less than one in the other unit",
			"kPa", "MPa/s", telem.NewSeriesV[int16](100, 200, 600),
			0.0, BeNumerically("~", 0.1, 1e-12), BeNumerically("~", 0.2, 1e-12)),
		Entry("of a temperature", "degC", "degC/min",
			telem.NewSeriesV[float64](10, 11, 15), 0.0, 60.0, 120.0),
		Entry(
			"of a temperature to a unit with another zero",
			"degC",
			"degF/s",
			telem.NewSeriesV[float64](
				10,
				11,
				15,
			),
			0.0,
			BeNumerically("~", 1.8, 1e-12),
			BeNumerically("~", 3.6, 1e-12),
		),
	)

	It("Should correctly chain multiple operations", func(ctx SpecContext) {
		clocks := newClocks(1)
		base := []channel.Channel{{
			Name:     UniqueChannelName(),
			DataType: telem.Int64T,
		}}
		c, calc := open(ctx, clocks, &base, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Int64T,
			Expression: "return " + base[0].Name,
			Operations: []calculation.Operation{
				{Variant: calculation.AvgOperation{
					Window: calculation.Window{Duration: new(3 * telem.Second)},
				}},
				{Variant: calculation.AvgOperation{
					Window: calculation.Window{Duration: new(6 * telem.Second)},
				}},
			},
		})

		d := telem.NewSeriesV[int64](10, 20, 30)
		i := telem.NewSeriesSecondsTSV(1, 2, 3)
		d.Alignment = telem.NewAlignment(1, 0)
		i.Alignment = d.Alignment
		fr := frame.NewMulti(
			[]channel.Key{clocks[0], base[0].Key()},
			[]telem.Series{i, d},
		)
		o, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
		Expect(changed).To(BeTrue())
		// The first avg (3s window) should produce output, and that output
		// should flow into the second avg (6s window). If the operations
		// are not correctly chained, the second avg never receives data
		// and the calculator produces no output.
		Expect(o.Get(calc.Key()).Series).ToNot(BeEmpty())
	})

	Describe("Group", func() {
		// graph is the config that the calculators of one graph share.
		var graph calculator.Config
		BeforeEach(func() {
			graph = calculator.Config{TimeKeys: new(calculator.TimeKeys)}
		})

		It("Should fail to open on a clock whose key is the time key of another", func(
			ctx SpecContext,
		) {
			clocks := newClocks(1)
			base := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
			}}
			calc, _ := open(ctx, clocks, &base, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s + 1", base[0].Name),
			})
			mod := calc.Module()
			mod.Clock = clocks[0]
			MustOpenContext(calculator.Open(ctx, calculator.Config{Module: mod}, graph))
			// The first time key of a graph is the largest key below those of a node.
			mod.Clock, mod.Primary = 1<<20-1, 0
			// The second open fails only if the first did not free the key.
			for range 2 {
				Expect(calculator.Open(ctx, calculator.Config{Module: mod}, graph)).
					Error().
					To(MatchError(ContainSubstring("time key 1048575 is in use")))
			}
		})

		It(
			"Should aggregate ReadFrom keys from all calculators",
			func(ctx SpecContext) {
				clocks := newClocks(1)
				b1 := []channel.Channel{
					{Name: UniqueChannelName(), DataType: telem.Int64T},
				}
				b2 := []channel.Channel{
					{Name: UniqueChannelName(), DataType: telem.Int64T, Virtual: true},
				}
				calc1, _ := open(ctx, clocks, &b1, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s + 1", b1[0].Name),
				}, graph)
				calc2, _ := open(ctx, nil, &b2, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", b2[0].Name),
				}, graph)
				g := groupOf(calc1, calc2)
				keys := g.ReadFrom()
				Expect(keys).To(ConsistOf(b1[0].Key(), b2[0].Key()))
			},
		)

		It("Should return one time series for calculations on one clock", func(
			ctx SpecContext,
		) {
			clocks := newClocks(1)
			base := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
			}}
			calc1, c1 := open(ctx, clocks, &base, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s + 1", base[0].Name),
			}, graph)
			calc2, c2 := open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s * 2", base[0].Name),
			}, graph)
			g := groupOf(calc1, calc2)
			stamps := telem.NewSeriesSecondsTSV(1, 2)
			output, changed := g.Next(ctx, clocked(frame.NewMulti(
				[]channel.Key{clocks[0], base[0].Key()},
				[]telem.Series{stamps, telem.NewSeriesV[int64](10, 20)},
			)), saveReport)
			Expect(changed).To(BeTrue())
			Expect(output.Get(c1.Key()).Series).To(HaveLen(1))
			Expect(output.Get(c2.Key()).Series).To(HaveLen(1))
			Expect(output.Get(clocks[0]).Series).
				To(ConsistOf(MatchSeriesData(stamps)))
		})

		It(
			"Should give each output of a filtered input that grows past its mask its stamps",
			func(ctx SpecContext) {
				clocks := newClocks(1)
				base := []channel.Channel{{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
				}}
				calc, out := open(ctx, clocks, &base, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s + 1", base[0].Name),
				}, graph)
				reader, read := open(ctx, nil, nil, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s + 1", out.Name),
				}, graph)
				stamps := telem.NewSeriesSecondsTSV(1, 2)
				input := clocked(frame.NewMulti(
					[]channel.Key{clocks[0], base[0].Key()},
					[]telem.Series{stamps, telem.NewSeriesV[int64](10, 20)},
				))
				// A mask holds 128 entries: the output fits, and its time does not.
				for i := range uint32(125) {
					input = input.Append(
						channel.Key(math.MaxUint32-i),
						telem.NewSeriesV[int64](0),
					)
				}
				input = input.KeepKeys(set.New(clocks[0], base[0].Key()))
				output, changed := groupOf(calc, reader).
					Next(ctx, input, saveReport)
				Expect(changed).To(BeTrue())
				Expect(output.Count()).To(Equal(3))
				Expect(output.Get(out.Key()).Series).
					To(ConsistOf(MatchSeriesDataV[int64](11, 21)))
				Expect(output.Get(read.Key()).Series).
					To(ConsistOf(MatchSeriesDataV[int64](12, 22)))
				Expect(output.Get(clocks[0]).Series).
					To(ConsistOf(MatchSeriesData(stamps)))
				for _, s := range output.Entries() {
					Expect(s.Clock).To(Equal(uint32(clocks[0])))
				}
			},
		)

		It("Should keep the time of an output off the clock until it leaves the graph",
			func(ctx SpecContext) {
				clocks := newClocks(1)
				base := []channel.Channel{{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
				}}
				calc1, c1 := open(ctx, clocks, &base, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s + 1", base[0].Name),
				}, graph)
				calc2, c2 := open(ctx, nil, nil, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", c1.Name),
				}, graph)
				var (
					clock  = clocks[0]
					stamps = telem.NewSeriesSecondsTSV(1, 2)
					input  = clocked(frame.NewMulti(
						[]channel.Key{clock, base[0].Key()},
						[]telem.Series{stamps, telem.NewSeriesV[int64](10, 20)},
					))
				)
				first, changed := MustSucceed2(calc1.Next(ctx, input, input))
				Expect(changed).To(BeTrue())
				both, changed := MustSucceed2(calc2.Next(ctx, first, first))
				Expect(changed).To(BeTrue())
				Expect(both.Get(clock).Series).To(HaveLen(1))
				own := both.Get(c1.Key()).Series[0].Clock
				Expect(own).ToNot(Equal(uint32(clock)))
				Expect(channel.Key(own).Lease()).To(BeZero())
				Expect(both.Get(c2.Key()).Series[0].Clock).ToNot(Equal(own))

				var output calculator.Output
				output.Append(calc1, first, len(input.RawKeys()))
				output.Append(calc2, both, len(first.RawKeys()))
				out := output.Frame()
				Expect(out.Get(clock).Series).To(ConsistOf(MatchSeriesData(stamps)))
				Expect(out.Get(c1.Key()).Series).
					To(ConsistOf(MatchSeriesDataV[int64](11, 21)))
				Expect(out.Get(c2.Key()).Series).
					To(ConsistOf(MatchSeriesDataV[int64](22, 42)))
				Expect(out.Count()).To(Equal(3))
				for _, s := range out.Entries() {
					Expect(s.Clock).To(Equal(uint32(clock)))
				}

				By("Holding each time once among many series")
				for i := range 40 {
					later := frame.Alloc(first.Count()).Extend(first)
					for j := range later.RawKeys() {
						s := later.RawSeriesAt(j)
						s.Alignment += telem.Alignment(10 * (i + 1))
						later.SetRawSeriesAt(j, s)
					}
					for range 2 {
						output.Append(calc1, later, len(input.RawKeys()))
					}
				}
				out = output.Frame()
				Expect(out.Get(clock).Series).To(HaveLen(41))
				Expect(out.Get(c1.Key()).Series).To(HaveLen(81))
			},
		)

		Describe("A primary that changes clock", func() {
			const first, second = channel.Key(7<<20 | 1), channel.Key(7<<20 | 2)
			var (
				base         channel.Channel
				calc, reader *calculator.Calculator
				out, read    channel.Channel
			)
			BeforeEach(func(ctx SpecContext) {
				base = channel.Channel{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
				}
				Create(ctx, db, channelSvc, &base)
				calc, out = open(ctx, nil, nil, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s + 1", base.Name),
				}, graph)
				reader, read = open(ctx, nil, nil, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", out.Name),
				}, graph)
			})
			// on returns a frame with a sample of base for each of seconds, on clock.
			on := func(clock channel.Key, seconds ...telem.TimeStamp) frame.Frame {
				stamps := telem.NewSeriesSecondsTSV(slices.Clone(seconds)...)
				values := make([]int64, len(seconds))
				for i, sec := range seconds {
					values[i] = int64(sec)
				}
				data := telem.NewSeries(values)
				stamps.Alignment = telem.NewAlignment(uint32(seconds[0]), 0)
				data.Alignment = stamps.Alignment
				stamps.Clock, data.Clock = uint32(clock), uint32(clock)
				return frame.NewMulti(
					[]channel.Key{clock, base.Key()},
					[]telem.Series{stamps, data},
				)
			}
			// expectOn asserts that output holds one series of out and one of read,
			// with values, and one time series, all on clock.
			expectOn := func(
				output frame.Frame,
				clock channel.Key,
				stamps telem.Series,
				outValues, readValues []int64,
			) {
				GinkgoHelper()
				Expect(output.Count()).To(Equal(3))
				Expect(output.Get(clock).Series).
					To(ConsistOf(MatchSeriesData(stamps)))
				Expect(output.Get(out.Key()).Series).
					To(ConsistOf(MatchSeriesDataV(outValues...)))
				Expect(output.Get(read.Key()).Series).
					To(ConsistOf(MatchSeriesDataV(readValues...)))
				for _, s := range output.Entries() {
					Expect(s.Clock).To(Equal(uint32(clock)))
				}
			}

			It("Should follow its clock through a calculation of a calculation", func(
				ctx SpecContext,
			) {
				g := groupOf(calc, reader)
				output, changed := g.Next(ctx, on(first, 1, 2), saveReport)
				Expect(changed).To(BeTrue())
				expectOn(output, first, telem.NewSeriesSecondsTSV(1, 2),
					[]int64{2, 3}, []int64{4, 6})
				output, changed = g.Next(ctx, on(second, 3, 4), saveReport)
				Expect(changed).To(BeTrue())
				expectOn(output, second, telem.NewSeriesSecondsTSV(3, 4),
					[]int64{4, 5}, []int64{8, 10})
				output, changed = g.Next(ctx, on(first, 5), saveReport)
				Expect(changed).To(BeTrue())
				expectOn(output, first, telem.NewSeriesSecondsTSV(5),
					[]int64{6}, []int64{12})
			})

			It("Should resolve the clock of each of two steps that share a frame", func(
				ctx SpecContext,
			) {
				one, two := on(first, 1, 2), on(second, 3, 4)
				shared := frame.Frame{}.Extend(one).Extend(two)
				inputs := len(shared.RawKeys())
				shared, _ = MustSucceed2(calc.Next(ctx, one, shared))
				middle := len(shared.RawKeys())
				shared, _ = MustSucceed2(calc.Next(ctx, two, shared))
				outputs := shared.Get(out.Key()).Series
				Expect(outputs).To(HaveLen(2))
				Expect(outputs[0].Clock).ToNot(Equal(outputs[1].Clock))

				for i, want := range []struct {
					clock  channel.Key
					from   int
					to     int
					stamps telem.Series
					values []int64
				}{
					{first, inputs, middle, telem.NewSeriesSecondsTSV(1, 2), []int64{4, 6}},
					{
						second,
						middle,
						len(shared.RawKeys()),
						telem.NewSeriesSecondsTSV(3, 4),
						[]int64{8, 10},
					},
				} {
					var in frame.Frame
					for j := want.from; j < want.to; j++ {
						in = in.Append(shared.RawKeyAt(j), shared.RawSeriesAt(j))
					}
					Expect(
						in.Get(out.Key()).Series[0].Clock,
					).To(Equal(outputs[i].Clock))
					from := len(shared.RawKeys())
					shared, _ = MustSucceed2(reader.Next(ctx, in, shared))
					var written calculator.Output
					written.Append(reader, shared, from)
					output := written.Frame()
					Expect(output.Count()).To(Equal(2))
					Expect(output.Get(want.clock).Series).
						To(ConsistOf(MatchSeriesData(want.stamps)))
					Expect(output.Get(read.Key()).Series).
						To(ConsistOf(MatchSeriesDataV(want.values...)))
				}
			})
		})

		It(
			"Should execute all calculators and aggregate results",
			func(ctx SpecContext) {
				clocks := newClocks(1)
				b1 := []channel.Channel{
					{Name: UniqueChannelName(), DataType: telem.Int64T},
				}
				b2 := []channel.Channel{
					{Name: UniqueChannelName(), DataType: telem.Int64T, Virtual: true},
				}
				calc1, c1 := open(ctx, clocks, &b1, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s + 1", b1[0].Name),
				}, graph)
				calc2, c2 := open(ctx, nil, &b2, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: fmt.Sprintf("return %s * 2", b2[0].Name),
				}, graph)
				g := groupOf(calc1, calc2)
				d1 := telem.NewSeriesV[int64](10, 20)
				d2 := telem.NewSeriesV[int64](5, 10)
				i := telem.NewSeriesSecondsTSV(1, 2)
				fr := frame.NewMulti(
					[]channel.Key{clocks[0], b1[0].Key(), b2[0].Key()},
					[]telem.Series{i, d1, d2},
				)
				output, changed := g.Next(ctx, clocked(fr), saveReport)
				Expect(changed).To(BeTrue())
				Expect(output.Len()).To(BeNumerically(">", 0))
				Expect(output.Get(c1.Key()).Series).ToNot(BeEmpty())
				Expect(output.Get(c2.Key()).Series).ToNot(BeEmpty())
				Expect(
					output.Get(c1.Key()).Series[0],
				).To(MatchSeriesDataV[int64](11, 21))
				Expect(
					output.Get(c2.Key()).Series[0],
				).To(MatchSeriesDataV[int64](10, 20))
			},
		)

		It("Should name only channels when a calculation in the graph fails", func(
			ctx SpecContext,
		) {
			clocks := newClocks(1)
			base := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
			}}
			first, c1 := open(ctx, clocks, &base, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s - 1", base[0].Name),
			}, graph)
			failing, c2 := open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: "return 100 / " + c1.Name,
			}, graph)
			last, c3 := open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s * 2", c1.Name),
			}, graph)
			g := groupOf(first, failing, last)
			step := func(alignment uint32, values ...int64) framer.Frame {
				GinkgoHelper()
				stamps := telem.NewSeriesSecondsTSV(
					telem.TimeStamp(alignment+1),
					telem.TimeStamp(alignment+2),
				)
				data := telem.NewSeriesV(values...)
				stamps.Alignment = telem.NewAlignment(1, alignment)
				data.Alignment = stamps.Alignment
				output, changed := g.Next(ctx, clocked(frame.NewMulti(
					[]channel.Key{clocks[0], base[0].Key()},
					[]telem.Series{stamps, data},
				)), saveReport)
				Expect(changed).To(BeTrue())
				for _, s := range output.Entries() {
					Expect(s.Clock).To(Equal(uint32(clocks[0])))
				}
				return output
			}
			// The second sample of c1 is zero, so the step of c2 fails after its first.
			Expect(step(0, 11, 1).KeysSlice()).
				To(ConsistOf(clocks[0], c1.Key(), c3.Key()))
			Expect(step(2, 11, 21).KeysSlice()).
				To(ConsistOf(clocks[0], c1.Key(), c2.Key(), c3.Key()))
		})

		Describe("Statuses", func() {
			var (
				base  []channel.Channel
				calc  channel.Channel
				g     calculator.Group
				step  uint32
				saved bool
			)
			BeforeEach(func(ctx SpecContext) {
				base = []channel.Channel{{
					Name:     UniqueChannelName(),
					DataType: telem.Int64T,
					Virtual:  true,
				}}
				var c *calculator.Calculator
				c, calc = open(ctx, nil, &base, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Int64T,
					Expression: "return 100 / " + base[0].Name,
				}, graph)
				g = groupOf(c)
				step = 0
				saved = true
			})
			// next runs a step on v and returns the statuses it reports, which are
			// saved when saved is true.
			next := func(ctx context.Context, v int64) []calculator.Status {
				GinkgoHelper()
				d := telem.NewSeriesV[int64](v)
				d.Alignment = telem.NewAlignment(0, step)
				step++
				var reported []calculator.Status
				g.Next(ctx, clocked(frame.NewUnary(base[0].Key(), d)), func(
					_ context.Context,
					key channel.Key,
					_ string,
					st calculator.Status,
				) bool {
					Expect(key).To(Equal(calc.Key()))
					reported = append(reported, st)
					return saved
				})
				return reported
			}
			errorStatus := func() types.GomegaMatcher {
				return ConsistOf(SatisfyAll(
					HaveField("Name", calc.Name),
					HaveField("Variant", status.VariantError),
					HaveField("Message", "Failed to run calculation"),
					HaveField(
						"Description",
						ContainSubstring("integer divide by zero"),
					),
				))
			}
			successStatus := func() types.GomegaMatcher {
				return ConsistOf(calculator.Status{
					Name:    calc.Name,
					Variant: status.VariantSuccess,
					Message: "Calculation running",
				})
			}

			It(
				"Should report nothing on clean steps after opening",
				func(ctx SpecContext) {
					Expect(next(ctx, 5)).To(BeEmpty())
					Expect(next(ctx, 4)).To(BeEmpty())
				},
			)

			It("Should report an error on each failing step", func(ctx SpecContext) {
				Expect(next(ctx, 0)).To(errorStatus())
				Expect(next(ctx, 0)).To(errorStatus())
			})

			It(
				"Should report a success on the first clean step after a failure",
				func(ctx SpecContext) {
					Expect(next(ctx, 5)).To(BeEmpty())
					Expect(next(ctx, 0)).To(errorStatus())
					Expect(next(ctx, 5)).To(successStatus())
					Expect(next(ctx, 4)).To(BeEmpty())
				},
			)

			It(
				"Should report a success on the first clean step after a failure of an "+
					"earlier calculator",
				func(ctx SpecContext) {
					g[0].Failed = true
					Expect(next(ctx, 5)).To(successStatus())
					Expect(next(ctx, 4)).To(BeEmpty())
				},
			)

			It(
				"Should report the success again after a failed save",
				func(ctx SpecContext) {
					Expect(next(ctx, 0)).To(errorStatus())
					saved = false
					Expect(next(ctx, 5)).To(successStatus())
					saved = true
					Expect(next(ctx, 5)).To(successStatus())
					Expect(next(ctx, 4)).To(BeEmpty())
				},
			)

			It(
				"Should keep the frame of earlier calculators when one fails",
				func(ctx SpecContext) {
					c, doubled := open(ctx, nil, nil, calctestutil.Calculation{
						Name:       UniqueChannelName(),
						DataType:   telem.Int64T,
						Expression: fmt.Sprintf("return %s * 2", base[0].Name),
					}, graph)
					g = append(g, groupOf(c)...)
					output, changed := g.Next(
						ctx,
						clocked(
							frame.NewUnary(base[0].Key(), telem.NewSeriesV[int64](0)),
						),
						saveReport,
					)
					Expect(changed).To(BeTrue())
					Expect(output.Get(base[0].Key()).Series).To(BeEmpty())
					Expect(output.Get(doubled.Key()).Series[0]).
						To(MatchSeriesDataV[int64](0))
				},
			)
		})

		It("Should close all calculators", func(ctx SpecContext) {
			clocks := newClocks(1)
			b1 := []channel.Channel{{Name: UniqueChannelName(), DataType: telem.Int64T}}
			b2 := []channel.Channel{
				{Name: UniqueChannelName(), DataType: telem.Int64T, Virtual: true},
			}
			calc1, _ := open(ctx, clocks, &b1, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: "return " + b1[0].Name,
			}, graph)
			calc2, _ := open(ctx, clocks, &b2, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: "return " + b2[0].Name,
			}, graph)
			g := groupOf(calc1, calc2)
			Expect(g.Close(ctx)).To(Succeed())
		})

		It("Should execute nested calculators", func(ctx SpecContext) {
			b1 := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			calc1, c1 := open(ctx, nil, &b1, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s + 1", b1[0].Name),
			}, graph)
			calc2, c2 := open(ctx, nil, nil, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: fmt.Sprintf("return %s * 2", c1.Name),
			}, graph)
			g := groupOf(calc1, calc2)
			for i := range 10 {
				d1 := telem.NewSeriesV[int64](10, 20)
				d1.Alignment = telem.NewAlignment(0, uint32(i*2))
				fr := frame.NewMulti([]channel.Key{b1[0].Key()}, []telem.Series{d1})
				output, changed := g.Next(ctx, clocked(fr), saveReport)
				Expect(changed).To(BeTrue())
				Expect(output.Len()).To(BeNumerically(">", 0))
				Expect(output.Get(c1.Key()).Series).ToNot(BeEmpty())
				Expect(output.Get(c2.Key()).Series).ToNot(BeEmpty())
				Expect(
					output.Get(c1.Key()).Series[0],
				).To(MatchSeriesDataV[int64](11, 21))
				Expect(
					output.Get(c2.Key()).Series[0],
				).To(MatchSeriesDataV[int64](22, 42))
			}
		})
	})

	Describe("Errors", func() {
		It("Should return the error a node reports", func(ctx SpecContext) {
			base := []channel.Channel{{
				Name:     UniqueChannelName(),
				DataType: telem.Int64T,
				Virtual:  true,
			}}
			c, calc := open(ctx, nil, &base, calctestutil.Calculation{
				Name:       UniqueChannelName(),
				DataType:   telem.Int64T,
				Expression: "return 100 / " + base[0].Name,
			})
			fr := frame.NewUnary(base[0].Key(), telem.NewSeriesV[int64](0))
			Expect(c.Next(ctx, clocked(fr), frame.NewUnary(
				base[0].Key(),
				telem.NewSeriesV[int64](1),
			))).Error().To(MatchError(HavePrefix(
				"WASM execution failed in node calculation at sample 0/1: " +
					"integer divide by zero",
			)))
			d := telem.NewSeriesV[int64](5)
			d.Alignment = telem.NewAlignment(0, 1)
			of, changed := MustSucceed2(c.Next(
				ctx,
				clocked(frame.NewUnary(base[0].Key(), d)),
				frame.Frame{},
			))
			Expect(changed).To(BeTrue())
			Expect(of.Get(calc.Key()).Series[0]).To(MatchSeriesDataV[int64](20))
		})
	})

	Describe("Leading Literal Type Coercion", func() {
		openWithInferredType := func(
			ctx context.Context,
			bases *[]channel.Channel,
			calc calctestutil.Calculation,
		) (*calculator.Calculator, channel.Channel) {
			GinkgoHelper()
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return channelSvc.NewWriter(tx).CreateMany(ctx, bases)
			})).To(Succeed())
			res := MustSucceed(
				compiler.NewAnalyzer(resolver.ByReader(channelSvc, db), db).
					AnalyzeExpression(
						ctx,
						channel.Channel{Name: calc.Name, Virtual: true},
						calc.Expression,
						false,
						nil,
					),
			)
			calc.DataType = res.ChanDataType
			out := MustSucceed(creator.Create(ctx, calc))
			mod := MustSucceed(compiler.Compile(ctx, db, compiler.Config{
				ChannelService: channelSvc,
				Channel:        out,
				Calculation:    MustSucceed(creator.CalculationOf(ctx, out.Key())),
			}))
			return MustOpenContext(
				calculator.Open(ctx, calculator.Config{Module: mod}),
			), out
		}

		Specify(
			"Float literal * f32 channel should infer f32 and produce correct results",
			func(ctx SpecContext) {
				base := []channel.Channel{{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}}
				c, calc := openWithInferredType(ctx, &base, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					Expression: "return 2.0 * " + base[0].Name,
				})
				Expect(calc.DataType).To(Equal(telem.Float32T))
				fr := frame.NewUnary(
					base[0].Key(),
					telem.NewSeriesV[float32](10.0, 20.0, 30.0),
				)
				of, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
				Expect(changed).To(BeTrue())
				Expect(of.Get(calc.Key()).Series[0]).To(
					MatchSeriesDataV[float32](20.0, 40.0, 60.0),
				)
			},
		)

		Specify(
			"Integer literal - f32 channel should infer f32 and produce correct results",
			func(ctx SpecContext) {
				base := []channel.Channel{{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}}
				c, calc := openWithInferredType(ctx, &base, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					Expression: "return 1000 - " + base[0].Name,
				})
				Expect(calc.DataType).To(Equal(telem.Float32T))
				fr := frame.NewUnary(
					base[0].Key(),
					telem.NewSeriesV[float32](10.0, 20.0),
				)
				of, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
				Expect(changed).To(BeTrue())
				Expect(of.Get(calc.Key()).Series[0]).To(
					MatchSeriesDataV[float32](990.0, 980.0),
				)
			},
		)

		Specify(
			"Float literal / f32 channel should infer f32 and produce correct results",
			func(ctx SpecContext) {
				base := []channel.Channel{{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}}
				c, calc := openWithInferredType(ctx, &base, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					Expression: "return 1000.0 / " + base[0].Name,
				})
				Expect(calc.DataType).To(Equal(telem.Float32T))
				fr := frame.NewUnary(
					base[0].Key(),
					telem.NewSeriesV[float32](10.0, 20.0),
				)
				of, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
				Expect(changed).To(BeTrue())
				Expect(of.Get(calc.Key()).Series[0]).To(
					MatchSeriesDataV[float32](100.0, 50.0),
				)
			},
		)

		Specify(
			"Stale f64 output type from old inference with f32 channel and leading literal",
			func(ctx SpecContext) {
				base := []channel.Channel{{
					Name:     UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return channelSvc.NewWriter(tx).CreateMany(ctx, &base)
				})).To(Succeed())
				calc := MustSucceed(creator.Create(ctx, calctestutil.Calculation{
					Name:       UniqueChannelName(),
					DataType:   telem.Float32T,
					Expression: "return 2.0 * " + base[0].Name,
				}))
				mod := MustSucceed(compiler.Compile(ctx, db, compiler.Config{
					ChannelService: channelSvc,
					Channel:        calc,
					Calculation:    MustSucceed(creator.CalculationOf(ctx, calc.Key())),
				}))
				c := MustOpenContext(
					calculator.Open(ctx, calculator.Config{Module: mod}),
				)
				fr := frame.NewUnary(
					base[0].Key(),
					telem.NewSeriesV[float32](10.0, 20.0, 30.0),
				)
				of, changed := MustSucceed2(c.Next(ctx, clocked(fr), frame.Frame{}))
				Expect(changed).To(BeTrue())
				Expect(of.Get(calc.Key()).Series[0]).To(
					MatchSeriesDataV[float32](20.0, 40.0, 60.0),
				)
			},
		)
	})
})
