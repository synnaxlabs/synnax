// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package iterator_test

import (
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/iterator"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// Every read of a table entry reads the data that the other table of history reads
// stores. A windowed average can also give a value in the middle of a window, at the
// end of a step, so the table checks the value of each stamp that it gives, and that
// the last
// stamp of each window is there.
var _ = Describe(
	"Check: each history read of joins on a slow input and of windows gives its samples",
	func() {
		var (
			node        testutil.Node
			iteratorSvc *iterator.Service
			channelSvc  *channel.Service
			creator     calctestutil.Creator
		)
		BeforeEach(func(ctx SpecContext) {
			node = testutil.NewNode(ctx)
			iteratorSvc, channelSvc, creator.Calculation = openServices(ctx, node)
			creator.DB, creator.Channel = node.DB, channelSvc
		})
		create := func(ctx SpecContext, name string) channel.Channel {
			GinkgoHelper()
			index := channel.Channel{
				Name: name + "_time", DataType: telem.TimestampT, IsIndex: true,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, &index)
			ch := channel.Channel{
				Name: name, DataType: telem.Float32T, LocalIndex: index.LocalKey,
			}
			channeltestutil.Create(ctx, node.DB, channelSvc, &ch)
			return ch
		}
		// store writes scale times its second to ch at the stamps of turns. Each
		// session has one writer, open over all turns.
		store := func(
			ctx SpecContext,
			ch channel.Channel,
			scale float32,
			turns []readTurn,
		) {
			GinkgoHelper()
			writers := make(map[int]*framer.Writer)
			for _, t := range turns {
				if writers[t.session] == nil {
					name := fmt.Sprintf("%s_%d", ch.Name, t.session)
					writers[t.session] = MustSucceed(node.Framer.OpenWriter(
						ctx,
						framer.WriterConfig{
							Keys:           channel.Keys{ch.Index(), ch.Key()},
							Start:          secs(t.seconds[0]),
							Sync:           new(true),
							Authorities:    []control.Authority{10},
							ControlSubject: control.Subject{Name: name, Key: name},
						},
					))
				}
			}
			for _, t := range turns {
				w := writers[t.session]
				authority := func(a control.Authority) {
					GinkgoHelper()
					Expect(w.SetAuthority(framer.WriterConfig{
						Authorities: []control.Authority{a},
					})).To(Succeed())
				}
				values := make([]float32, len(t.seconds))
				for i, s := range t.seconds {
					values[i] = scale * float32(s)
				}
				authority(200)
				Expect(w.Write(frame.NewMulti(
					channel.Keys{ch.Index(), ch.Key()},
					[]telem.Series{
						telem.NewSeries(stampsAt(t.seconds...)),
						telem.NewSeries(values),
					},
				))).To(BeTrue())
				_, authorized := MustSucceed2(w.Commit())
				Expect(authorized).To(BeTrue())
				authority(10)
			}
			for _, w := range writers {
				Expect(w.Close()).To(Succeed())
			}
		}
		// samples appends the value of key at each stamp of fr to values and stamps. It
		// returns false when a series of key has no stamps in fr for its alignments.
		samples := func(
			fr framer.Frame,
			key, index channel.Key,
			stamps []telem.TimeStamp,
			values []float32,
		) ([]telem.TimeStamp, []float32, bool) {
			for _, d := range fr.Get(key).Series {
				if d.Len() == 0 {
					continue
				}
				bounds, found, clock := d.AlignmentBounds(), false, index
				if clock == 0 {
					clock = channel.Key(d.Clock)
				}
				for _, t := range fr.Get(clock).Series {
					held := t.AlignmentBounds()
					if held.Lower > bounds.Lower || bounds.Upper > held.Upper {
						continue
					}
					from := int(bounds.Lower - held.Lower)
					stamps = append(
						stamps,
						t.Unmarshal[telem.TimeStamp]()[from:from+int(d.Len())]...,
					)
					found = true
					break
				}
				if !found {
					return stamps, values, false
				}
				values = append(values, d.Unmarshal[float32]()...)
			}
			return stamps, values, true
		}

		DescribeTable(
			"Should give each stored stamp once, with the value of its samples",
			func(ctx SpecContext, turns, slowTurns []readTurn) {
				in, slow := create(ctx, "table_in"), create(ctx, "table_slow")
				store(ctx, in, 1, turns)
				store(ctx, slow, 100, slowTurns)
				reset := channel.Channel{
					Name: "table_reset_time", DataType: telem.TimestampT, IsIndex: true,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, &reset)
				reset = channel.Channel{
					Name:       "table_reset",
					DataType:   telem.BooleanT,
					LocalIndex: reset.LocalKey,
				}
				channeltestutil.Create(ctx, node.DB, channelSvc, &reset)
				var (
					resetStamps []float64
					resetValues []uint8
				)
				for _, at := range tableResets {
					resetStamps = append(resetStamps, at, at+0.5)
					resetValues = append(resetValues, 1, 0)
				}
				rw := MustSucceed(node.Framer.OpenWriter(ctx, framer.WriterConfig{
					Keys:             channel.Keys{reset.Index(), reset.Key()},
					Start:            secs(resetStamps[0]),
					EnableAutoCommit: new(true),
					ControlSubject:   testSubject,
				}))
				Expect(rw.Write(frame.NewMulti(
					channel.Keys{reset.Index(), reset.Key()},
					[]telem.Series{
						telem.NewSeries(stampsAt(resetStamps...)),
						{DataType: telem.BooleanT, Data: resetValues},
					},
				))).To(BeTrue())
				Expect(rw.Close()).To(Succeed())
				var stored []float64
				for _, t := range turns {
					stored = append(stored, t.seconds...)
				}
				type sample struct {
					at    float64
					value float32
				}
				// average returns the mean of scale times the stored seconds from the
				// start of the 4 s window of at, or its last reset, to at.
				average := func(at float64, scale float32, resets []float64) float32 {
					from := float64(int(at/4)) * 4
					for _, t := range resets {
						if t <= at {
							from = max(from, t)
						}
					}
					var sum, n float32
					for _, s := range stored {
						if s >= from && s <= at {
							sum, n = sum+scale*float32(s), n+1
						}
					}
					return sum / n
				}
				var slowStored []float64
				for _, t := range slowTurns {
					slowStored = append(slowStored, t.seconds...)
				}
				var onSlow []sample
				for _, at := range slowStored {
					last := -1
					for i, s := range stored {
						if s <= at {
							last = i
						}
					}
					if last >= 0 && holds(stored, last, at-stored[last]) {
						onSlow = append(onSlow, sample{
							at, float32(stored[last]) + 100*float32(at),
						})
					}
				}
				window := calculation.Window{Duration: new(4 * telem.Second)}
				resetWindow := calculation.Window{
					Duration: new(4 * telem.Second), Reset: new(reset.Key()),
				}
				avg := func(w calculation.Window) []calculation.Operation {
					return []calculation.Operation{{
						Variant: calculation.AvgOperation{Window: w},
					}}
				}
				type calc struct {
					name, expression, primary string
					operations                []calculation.Operation
					// samples holds each sample of the calculation, or value gives the
					// value at a stamp of a windowed one.
					samples []sample
					value   func(at float64) float32
				}
				var (
					names = make(map[channel.Key]string)
					byKey = make(map[channel.Key]calc)
					keys  channel.Keys
					// indexes holds the index of each calculation that has one.
					indexes = make(map[channel.Key]channel.Key)
					named   = map[string]channel.Key{
						"table_in": in.Key(), "table_slow": slow.Key(),
					}
				)
				for _, c := range []calc{
					{
						name: "on_slow", expression: "table_in + table_slow",
						primary: "table_slow", samples: onSlow,
					},
					{
						name: "window", expression: "table_in * 2", operations: avg(window),
						value: func(at float64) float32 { return average(at, 2, nil) },
					},
					{
						name: "window_nested", expression: "window + 1",
						value: func(at float64) float32 { return average(at, 2, nil) + 1 },
					},
					{name: "window_input", expression: "table_in * 3"},
					{
						name: "window_of", expression: "window_input * 1",
						operations: avg(window),
						value:      func(at float64) float32 { return average(at, 3, nil) },
					},
					{
						name: "window_reset", expression: "table_in * 1",
						operations: avg(resetWindow),
						value: func(at float64) float32 {
							return average(at, 1, tableResets)
						},
					},
				} {
					cfg := calctestutil.Calculation{
						Name:       c.name,
						DataType:   telem.Float32T,
						Expression: "return " + c.expression,
						Operations: c.operations,
					}
					if c.primary != "" {
						cfg.Primary = new(named[c.primary])
					}
					ch := MustSucceed(creator.Create(ctx, cfg))
					named[c.name] = ch.Key()
					if c.value == nil && c.samples == nil {
						continue
					}
					names[ch.Key()], byKey[ch.Key()] = c.name, c
					keys = append(keys, ch.Key())
					indexes[ch.Key()] = ch.Index()
				}
				// A read of each calculation alone, of all of them in two orders, and
				// of
				// some sets in an order of their own.
				sets := make([]channel.Keys, 0, 2*len(keys))
				for _, key := range keys {
					sets = append(sets, channel.Keys{key})
				}
				back := slices.Clone(keys)
				slices.Reverse(back)
				sets = append(sets, keys, back)
				random := rand.New(rand.NewPCG(7653, 1))
				for range 4 {
					set := slices.Clone(keys)
					random.Shuffle(len(set), func(i, j int) {
						set[i], set[j] = set[j], set[i]
					})
					sets = append(sets, set[:2+random.IntN(3)])
				}
				var (
					wrong []string
					dump  strings.Builder
					count int
				)
				for _, set := range sets {
					label := make([]string, len(set))
					for i, key := range set {
						label[i] = names[key]
					}
					for _, r := range historyReads() {
						count++
						fail := func(format string, args ...any) {
							wrong = append(wrong, fmt.Sprintf(
								"[%s] %v: %s",
								strings.Join(
									label,
									" ",
								),
								r,
								fmt.Sprintf(format, args...),
							))
						}
						request := slices.Clone(set)
						for _, key := range set {
							if index := indexes[key]; index != 0 {
								request = append(request, index)
							}
						}
						iter := MustSucceed(iteratorSvc.Open(ctx, iterator.Config{
							Keys: request,
							Bounds: telem.TimeRange{
								Start: secs(r.from), End: secs(r.to),
							},
							ChunkSize: r.chunk,
						}))
						var (
							stamps = make(map[channel.Key][]telem.TimeStamp)
							values = make(map[channel.Key][]float32)
							timed  = true
							steps  = 200
							span   = iterator.AutoSpan
						)
						if r.span != 0 {
							// A step over a gap holds no sample, and does not end the
							// read.
							span, steps = r.span, 2
							if span != telem.TimeSpanMax {
								steps = int(60*telem.Second/span) + 2
							}
						}
						seek, step := iter.SeekFirst, iter.Next
						if r.back {
							seek, step = iter.SeekLast, iter.Prev
						}
						Expect(seek()).To(BeTrue())
						var private []channel.Key
						for i := 0; ; i++ {
							if i == steps {
								if r.span == 0 {
									fail("no end after %d steps", steps)
								}
								break
							}
							if !step(span) {
								if r.span == 0 {
									break
								}
								continue
							}
							// The keys below 2^20 are of no stored channel.
							for key, s := range iter.Value().Entries() {
								for _, k := range []channel.Key{
									key, channel.Key(s.Clock),
								} {
									if k != 0 && k < 1<<20 {
										private = append(private, k)
									}
								}
							}
							for _, key := range set {
								var ok bool
								stamps[key], values[key], ok = samples(
									iter.Value(),
									key,
									indexes[key],
									stamps[key],
									values[key],
								)
								timed = timed && ok
							}
						}
						if err := iter.Error(); err != nil {
							fail("error %v", err)
						}
						Expect(iter.Close()).To(Succeed())
						if len(private) > 0 {
							fail("the frames hold the private keys %v", private)
						}
						if !timed {
							fail("a series has no stamps")
							continue
						}
						for _, key := range set {
							fmt.Fprintln(
								&dump,
								label,
								r,
								names[key],
								stamps[key],
								values[key],
							)
							var (
								wantStamps []telem.TimeStamp
								wantValues []float32
							)
							if r.back {
								// A back read gives the last step first.
								sort.Stable(byStamp{stamps[key], values[key]})
							}
							for _, s := range byKey[key].samples {
								if s.at >= r.from && s.at < r.to {
									wantStamps = append(wantStamps, secs(s.at))
									wantValues = append(wantValues, s.value)
								}
							}
							if value := byKey[key].value; value != nil {
								for i, s := range stored {
									if s < r.from || s >= r.to {
										continue
									}
									last := i+1 == len(stored) || stored[i+1] >= r.to ||
										int(stored[i+1]/4) != int(s/4)
									at := slices.Index(stamps[key], secs(s))
									if at < 0 && !last {
										continue
									}
									wantStamps = append(wantStamps, secs(s))
									want := value(s)
									if at >= 0 && math.Abs(
										float64(values[key][at]-want),
									) < 1e-3 {
										want = values[key][at]
									}
									wantValues = append(wantValues, want)
								}
							}
							if !slices.Equal(stamps[key], wantStamps) {
								got := make([]float64, len(stamps[key]))
								for i, t := range stamps[key] {
									got[i] = float64(t) / float64(telem.Second)
								}
								fail(
									"%s has %d stamps, not %d: %v",
									names[key], len(got), len(wantStamps), got,
								)
							} else if !slices.Equal(values[key], wantValues) {
								fail(
									"%s has values %v, not %v",
									names[key], values[key], wantValues,
								)
							}
						}
					}
				}
				dumpReads(dump.String())
				AddReportEntry("reads", count)
				Expect(count).To(BeNumerically(">", 1000))
				// The first two faults of each set of calculations.
				var shown []string
				seen := make(map[string]int)
				for _, w := range wrong {
					set, _, _ := strings.Cut(w, "]")
					if seen[set]++; seen[set] <= 2 && len(shown) < 24 {
						shown = append(shown, w)
					}
				}
				Expect(wrong).To(BeEmpty(), "%d faults in %d reads, the first:\n%s",
					len(wrong), count, strings.Join(shown, "\n"))
			},
			Entry("of one session", SpecTimeout(4*time.Minute),
				[]readTurn{{0, span(1, 40)}},
				[]readTurn{{0, everyTwo(0, 30)}},
			),
			Entry("of one session with gaps", SpecTimeout(4*time.Minute),
				[]readTurn{{0, span(1, 9)}, {1, span(14, 14)}, {2, span(20, 45)}},
				[]readTurn{{0, everyTwo(0, 30)}},
			),
			Entry("of two sessions in turn", SpecTimeout(4*time.Minute),
				[]readTurn{
					{0, span(1, 7)},
					{1, span(8, 12)},
					{0, span(13, 13)},
					{1, span(14, 14)},
					{0, span(15, 23)},
					{1, span(24, 29)},
					{0, span(30, 40)},
				},
				[]readTurn{{0, everyTwo(0, 30)}},
			),
			Entry("of three sessions in turn with gaps", SpecTimeout(4*time.Minute),
				[]readTurn{
					{0, span(1, 6)},
					{1, span(9, 11)},
					{2, span(12, 12)},
					{0, span(20, 27)},
					{1, span(28, 33)},
					{2, span(40, 45)},
				},
				[]readTurn{
					{0, everyTwo(0, 4)},
					{1, everyTwo(5, 12)},
					{0, everyTwo(13, 13)},
					{1, everyTwo(14, 30)},
				},
			),
		)
	},
)

// holds returns whether a join holds the sample at stamps[at] for a stamp gap seconds
// later: at most 3 times the median of its last 16 intervals, or with no limit when
// fewer than 3 in 4 of them are near the median.
func holds(stamps []float64, at int, gap float64) bool {
	var spans []float64
	for i := max(1, at-15); i <= at; i++ {
		spans = append(spans, stamps[i]-stamps[i-1])
	}
	if len(spans) == 0 {
		return true
	}
	slices.Sort(spans)
	n := len(spans)
	median, near := (spans[(n-1)/2]+spans[n/2])/2, 0
	for _, s := range spans {
		if s <= 2*median && median <= 2*s {
			near++
		}
	}
	return 4*near < 3*n || gap <= 3*median
}

// tableResets are the seconds of the true samples of table_reset. It holds a false
// sample one half second after each.
var tableResets = []float64{6.5, 11, 22, 25.25, 30}

func dumpReads(text string) {
	GinkgoHelper()
	if dir := os.Getenv("READS_DUMP"); dir != "" {
		name := strings.ReplaceAll(CurrentSpecReport().LeafNodeText, " ", "_")
		Expect(os.WriteFile(dir+"/"+name, []byte(text), 0o600)).To(Succeed())
	}
}
