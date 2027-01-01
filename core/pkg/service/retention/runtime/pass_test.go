// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package runtime_test

import (
	"context"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/retention/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// The specs of Run move the clock. Each move past the next hour makes one pass.
var _ = Describe("Run", func() {
	var (
		f    *fixture
		stop func()
	)

	passed := func() {
		GinkgoHelper()
		Eventually(f.clock.Pending).Should(Equal(1))
	}

	// start runs a new service, which makes its first pass at once.
	start := func() {
		GinkgoHelper()
		svc := MustSucceed(runtime.NewService(f.cfg))
		stop = StartRun(svc.Run)
		passed()
	}

	advance := func(d telem.TimeSpan) {
		GinkgoHelper()
		f.clock.Advance(d.Duration())
		passed()
	}

	BeforeEach(func(ctx SpecContext) { f = openFixture(ctx) })

	// stored returns each day before f.now that holds samples of ch, as its count of
	// days before f.now at its start. It asserts that each one still holds all of its
	// samples.
	stored := func(ctx context.Context, ch channel.Channel) []int {
		GinkgoHelper()
		iter := MustSucceed(f.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
			Keys: channel.Keys{ch.Key()}, Bounds: telem.TimeRangeMax,
		}))
		defer func() { Expect(iter.Close()).To(Succeed()) }()
		samples := make(map[int]int)
		for ok := iter.SeekFirst(); ok && iter.Next(telem.TimeSpanMax); {
			for clock := range iter.Value().Series() {
				if clock.DataType != telem.TimestampT {
					continue
				}
				for _, ts := range clock.Unmarshal[telem.TimeStamp]() {
					samples[int((telem.TimeSpan(f.now-ts)+day-1)/day)]++
				}
			}
		}
		days := make([]int, 0, len(samples))
		for d, count := range samples {
			Expect(count).To(Equal(24), "samples of the day %d days ago", d)
			days = append(days, d)
		}
		slices.Sort(days)
		slices.Reverse(days)
		return days
	}

	// from returns each count of days from first down to last.
	from := func(first, last int) []int {
		var days []int
		for d := first; d >= last; d-- {
			days = append(days, d)
		}
		return days
	}

	statusOf := func(ctx context.Context, key retention.Key) status.Status[any] {
		GinkgoHelper()
		var s status.Status[any]
		Expect(f.services.Status.NewRetrieve[any]().
			Where(status.MatchOwners[any](retention.ResourceID(key))).
			Entry(&s).
			Exec(ctx, f.cfg.DB)).To(Succeed())
		return s
	}

	It("Should delete old data 24 hours after a person makes the rule",
		func(ctx SpecContext) {
			ch, other := f.createChannel(ctx, nil, 40), f.createChannel(ctx, nil, 100)
			key := f.createRules(ctx, retention.Rule{
				Target: new(ch.ResourceID()), Keep: new(30 * day),
			})[0]
			start()
			Expect(statusOf(ctx, key)).To(SatisfyAll(
				HaveField("Variant", status.VariantInfo),
				HaveField("Message", "Not started"),
			))
			advance(23 * telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(40, 1)))
			advance(telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(29, 1)))
			Expect(stored(ctx, other)).To(Equal(from(100, 1)))
			Expect(statusOf(ctx, key)).To(SatisfyAll(
				HaveField("Variant", status.VariantSuccess),
				HaveField("Message", HavePrefix("Deleted ")),
				HaveField("Name", MustSucceed(f.cfg.Retention.Resources().Retrieve(
					ctx, f.cfg.DB, []resource.ID{retention.ResourceID(key)},
				))[0].Name),
			))
			By("deleting one more day each day")
			advance(23 * telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(29, 1)))
			advance(telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(28, 1)))
		})

	It("Should report what it deletes as expired", func(ctx SpecContext) {
		ch := f.createChannel(ctx, nil, 40)
		f.createChannel(ctx, nil, 100)
		f.createRules(ctx, retention.Rule{
			Target: new(ch.ResourceID()), Keep: new(30 * day),
		})
		changes := make(chan framer.HistoryChange, 100)
		DeferCleanup(f.cfg.Framer.OnHistoryChange(
			func(_ context.Context, c framer.HistoryChange) { changes <- c },
		))
		start()
		advance(day)
		Expect(stored(ctx, ch)).To(Equal(from(29, 1)))
		Expect(changes).To(Receive(SatisfyAll(
			HaveField("Key", ch.Key()),
			HaveField("Kind", framer.HistoryExpired),
		)))
		Expect(changes).ToNot(Receive())
	})

	It("Should not wait longer for a new rule after a restart",
		func(ctx SpecContext) {
			ch := f.createChannel(ctx, nil, 40)
			f.createChannel(ctx, nil, 100)
			f.createRules(ctx, retention.Rule{
				Target: new(ch.ResourceID()), Keep: new(30 * day),
			})
			start()
			advance(12 * telem.Hour)
			stop()
			start()
			advance(11 * telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(40, 1)))
			advance(telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(29, 1)))
		})

	It("Should log each delete", func(ctx SpecContext) {
		core, logs := observer.New(zapcore.InfoLevel)
		f.cfg.Instrumentation = alamos.New("test", alamos.WithLogger(MustSucceed(
			alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
		)))
		ch := f.createChannel(ctx, nil, 40)
		f.createChannel(ctx, nil, 100)
		size := f.sizeOf(ctx, upTo(f.ago(29)), ch)
		key := f.createRules(ctx, retention.Rule{
			Target: new(ch.ResourceID()), Keep: new(30 * day),
		})[0]
		start()
		advance(day)
		deleted := logs.FilterMessage("deleted telemetry by a retention rule").All()
		Expect(deleted).To(HaveLen(1))
		Expect(deleted[0].ContextMap()).To(Equal(map[string]any{
			"rule":        key.String(),
			"channels":    int64(1),
			"before":      f.ago(29).String(),
			"time_ranges": int64(1),
			"size":        size.String(),
		}))
	})

	It("Should delete video", func(ctx SpecContext) {
		ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.VideoT}
		f.write(ctx, func(tx gorp.Tx) error {
			return f.services.Channel.NewWriter(tx).Create(ctx, &ch)
		})
		var (
			stamps = make([]telem.TimeStamp, 40)
			frames = make([][]byte, len(stamps))
		)
		for i := range stamps {
			stamps[i] = f.ago(float64(40 - i))
			frames[i] = telem.MarshalVariableSample(
				telem.EncodeVideoSample(telem.VideoSample{
					Codec: telem.VideoCodecH264, Keyframe: i%4 == 0, Data: []byte{1},
				}),
			)
		}
		w := f.openWriter(ctx, ch, stamps[0], framer.WriterModePersistStream)
		Expect(MustSucceed(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
			[]telem.Series{
				telem.NewSeries(stamps),
				{DataType: telem.VideoT, Data: slices.Concat(frames...)},
			},
		)))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		f.createChannel(ctx, nil, 100)
		f.createRules(ctx, retention.Rule{
			Target: new(ch.ResourceID()), Keep: new(30 * day),
		})
		start()
		advance(day)
		first := func() telem.TimeStamp {
			GinkgoHelper()
			iter := MustSucceed(f.cfg.Framer.OpenIterator(ctx, framer.IteratorConfig{
				Keys: channel.Keys{ch.Key()}, Bounds: telem.TimeRangeMax,
			}))
			defer func() { Expect(iter.Close()).To(Succeed()) }()
			Expect(iter.SeekFirst()).To(BeTrue())
			Expect(iter.Next(telem.TimeSpanMax)).To(BeTrue())
			for s := range iter.Value().Series() {
				if s.DataType == telem.TimestampT {
					return s.ValueAt[telem.TimeStamp](0)
				}
			}
			return 0
		}
		By("keeping the keyframe that the first frame after the limit needs")
		Expect(first()).To(Equal(f.ago(32)))
		By("deleting it once no frame needs it")
		advance(3 * day)
		Expect(first()).To(Equal(f.ago(28)))
	})

	It("Should make a pass each hour", func(ctx SpecContext) {
		start()
		Expect(f.clock.Deadlines()).To(HaveExactElements(
			f.clock.Now().Add(telem.Hour.Duration()),
		))
		advance(telem.Hour)
		Expect(f.clock.Deadlines()).To(HaveExactElements(
			f.clock.Now().Add(telem.Hour.Duration()),
		))
	})

	It("Should delete nothing with a rule that keeps the data forever",
		func(ctx SpecContext) {
			ch := f.createChannel(ctx, nil, 40)
			key := f.createRules(ctx, retention.Rule{Target: new(ch.ResourceID())})[0]
			start()
			advance(5 * day)
			Expect(stored(ctx, ch)).To(Equal(from(40, 1)))
			Expect(statusOf(ctx, key)).To(HaveField("Message", "Nothing to delete"))
		})

	It("Should keep the data that an entry protects", func(ctx SpecContext) {
		ch, hot := f.createChannel(ctx, nil, 100), f.createLabel(ctx, "Hot fire")
		f.createRange(ctx, f.ago(90).Range(f.ago(80)))
		f.createRange(ctx, f.ago(70).Range(f.ago(60)), hot)
		f.createRange(ctx, f.ago(35).Range(f.ago(5)))
		f.createRules(ctx, retention.Rule{
			Target:     new(ch.ResourceID()),
			Keep:       new(30 * day),
			KeepLonger: []retention.Protection{{Keep: new(50 * day)}, {Label: &hot}},
		})
		start()
		advance(day)
		Expect(stored(ctx, ch)).To(Equal(slices.Concat(from(70, 61), from(35, 1))))
	})

	It("Should delete what the preview says", func(ctx SpecContext) {
		ch, hot := f.createChannel(ctx, nil, 100), f.createLabel(ctx, "Hot fire")
		f.createChannel(ctx, nil, 100)
		f.createRange(ctx, f.ago(90).Range(f.ago(80)))
		f.createRange(ctx, f.ago(70).Range(f.ago(60)), hot)
		rng := f.createRange(ctx, f.ago(50).Range(f.ago(45)), hot)
		r := retention.Rule{
			Target:     new(ch.ResourceID()),
			Keep:       new(30 * day),
			KeepLonger: []retention.Protection{{Label: &hot}},
		}
		var (
			svc    = MustSucceed(runtime.NewService(f.cfg))
			first  = MustSucceed(svc.Preview(ctx, r))
			before = f.sizeOf(ctx, upTo(f.now), ch)
		)
		f.createRules(ctx, r)
		start()
		advance(day)
		after := f.sizeOf(ctx, upTo(f.now), ch)
		Expect(before - after).To(BeNumerically("~", first.Size, 4))

		By("counting the data that a pass holds for the last 24 hours")
		lost := f.sizeOf(ctx, rng.TimeRange, ch)
		f.write(ctx, func(tx gorp.Tx) error {
			return f.cfg.Ranger.NewWriter(tx).Delete(ctx, rng.Key)
		})
		advance(telem.Hour)
		Expect(f.sizeOf(ctx, upTo(f.now), ch)).To(Equal(after))
		Expect(MustSucceed(svc.Preview(ctx, r)).Size).To(
			BeNumerically("~", lost, 4),
		)
	})

	// Each case takes protection from the data of a channel that a rule has long
	// covered. A pass finds that an hour later, and the data goes 24 hours after that.
	type loss struct {
		rules func(
			ctx context.Context, ch channel.Channel, folder resource.ID, hot label.Key,
		) []retention.Rule
		lose func(
			ctx context.Context,
			ch channel.Channel,
			folder resource.ID,
			tx gorp.Tx,
			rng ranger.Range,
			rules []retention.Key,
		) error
		before []int
	}
	keepRanges := func(
		_ context.Context, ch channel.Channel, _ resource.ID, _ label.Key,
	) []retention.Rule {
		return []retention.Rule{{
			Target:     new(ch.ResourceID()),
			Keep:       new(30 * day),
			KeepLonger: []retention.Protection{{}},
		}}
	}
	changeRange := func(path string, value func() any) func(
		context.Context, channel.Channel, resource.ID, gorp.Tx, ranger.Range,
		[]retention.Key,
	) error {
		return func(
			ctx context.Context, _ channel.Channel, _ resource.ID, tx gorp.Tx,
			rng ranger.Range, _ []retention.Key,
		) error {
			return f.cfg.Ranger.NewWriter(tx).Apply(ctx, rng.Key, ranger.NewSetAction(
				ranger.SetPayload{Path: []string{path}, Value: value()},
			))
		}
	}
	for _, restarted := range []bool{false, true} {
		name := "Should wait 24 hours to delete the data of"
		if restarted {
			name += ", also after a restart,"
		}
		DescribeTable(name, func(ctx SpecContext, l loss) {
			var (
				folder = f.createFolder(ctx, f.createProject(ctx))
				ch     = f.createChannel(ctx, nil, 40)
				hot    = f.createLabel(ctx, "Hot fire")
				rng    = f.createRange(ctx, f.ago(40).Range(f.ago(35)), hot)
				rules  = f.createRules(ctx, l.rules(ctx, ch, folder, hot)...)
			)
			f.createChannel(ctx, nil, 29)
			start()
			advance(day)
			Expect(stored(ctx, ch)).To(Equal(l.before))
			f.write(ctx, func(tx gorp.Tx) error {
				return l.lose(ctx, ch, folder, tx, rng, rules)
			})
			advance(telem.Hour)
			Expect(statusOf(ctx, rules[len(rules)-1])).To(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Data is no longer kept"),
			))
			if restarted {
				stop()
				Expect(f.clock.Pending()).To(BeZero())
				start()
			}
			advance(23 * telem.Hour)
			Expect(stored(ctx, ch)).To(ContainElements(40, 36))
			advance(telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(28, 1)))
		},
			Entry("a range that is deleted", loss{
				rules: keepRanges,
				lose: func(
					ctx context.Context, _ channel.Channel, _ resource.ID, tx gorp.Tx,
					rng ranger.Range, _ []retention.Key,
				) error {
					return f.cfg.Ranger.NewWriter(tx).Delete(ctx, rng.Key)
				},
				before: slices.Concat(from(40, 36), from(29, 1)),
			}),
			Entry("a range that moves", loss{
				rules: keepRanges,
				lose: changeRange("time_range", func() any {
					return f.ago(10).Range(f.ago(5))
				}),
				before: slices.Concat(from(40, 36), from(29, 1)),
			}),
			Entry("a range that loses its label", loss{
				rules: func(
					_ context.Context, ch channel.Channel, _ resource.ID, hot label.Key,
				) []retention.Rule {
					return []retention.Rule{{
						Target:     new(ch.ResourceID()),
						Keep:       new(30 * day),
						KeepLonger: []retention.Protection{{Label: &hot}},
					}}
				},
				lose:   changeRange("labels", func() any { return []label.Key{} }),
				before: slices.Concat(from(40, 36), from(29, 1)),
			}),
			Entry("a channel that moves into the folder of a rule", loss{
				rules: func(
					_ context.Context, _ channel.Channel, folder resource.ID, _ label.Key,
				) []retention.Rule {
					return []retention.Rule{{Target: &folder, Keep: new(30 * day)}}
				},
				lose: func(
					ctx context.Context, ch channel.Channel, folder resource.ID,
					tx gorp.Tx, _ ranger.Range, _ []retention.Key,
				) error {
					key, err := resource.ParseUUIDKey(folder)
					if err != nil {
						return err
					}
					return f.services.Channel.NewWriter(tx).
						SetGroup(ctx, &key, ch.Key())
				},
				before: from(40, 1),
			}),
			Entry("a channel whose folder a person ungroups", loss{
				rules: func(
					ctx context.Context, ch channel.Channel, folder resource.ID,
					_ label.Key,
				) []retention.Rule {
					key := MustSucceed(resource.ParseUUIDKey(folder))
					f.write(ctx, func(tx gorp.Tx) error {
						return f.services.Channel.NewWriter(tx).
							SetGroup(ctx, &key, ch.Key())
					})
					return []retention.Rule{{Target: &folder}, {Keep: new(30 * day)}}
				},
				lose: func(
					ctx context.Context, ch channel.Channel, folder resource.ID,
					tx gorp.Tx, _ ranger.Range, _ []retention.Key,
				) error {
					key, err := resource.ParseUUIDKey(folder)
					if err != nil {
						return err
					}
					if err = f.services.Channel.NewWriter(tx).
						SetGroup(ctx, nil, ch.Key()); err != nil {
						return err
					}
					if err = f.cfg.Retention.NewWriter(tx).
						DeleteGroups(ctx, key); err != nil {
						return err
					}
					return f.services.Group.NewWriter(tx).Delete(ctx, key)
				},
				before: from(40, 1),
			}),
			Entry("a channel that loses its own rule", loss{
				rules: func(
					_ context.Context, ch channel.Channel, _ resource.ID, _ label.Key,
				) []retention.Rule {
					return []retention.Rule{
						{Target: new(ch.ResourceID())}, {Keep: new(30 * day)},
					}
				},
				lose: func(
					ctx context.Context, _ channel.Channel, _ resource.ID, tx gorp.Tx,
					_ ranger.Range, rules []retention.Key,
				) error {
					return f.cfg.Retention.NewWriter(tx).Delete(ctx, rules[0])
				},
				before: from(40, 1),
			}),
		)
	}

	DescribeTable("Should wait 24 hours when a range goes in the last hour before",
		func(ctx SpecContext, days int, gone telem.TimeSpan) {
			ch := f.createChannel(ctx, nil, 40)
			f.createChannel(ctx, nil, 100)
			rng := f.createRange(ctx, f.ago(float64(days)).SpanRange(day))
			f.createRules(ctx, retention.Rule{
				Target:     new(ch.ResourceID()),
				Keep:       new(30 * day),
				KeepLonger: []retention.Protection{{}},
			})
			start()
			advance(gone - telem.Hour)
			f.write(ctx, func(tx gorp.Tx) error {
				return f.cfg.Ranger.NewWriter(tx).Delete(ctx, rng.Key)
			})
			advance(telem.Hour)
			advance(23 * telem.Hour)
			Expect(stored(ctx, ch)).To(ContainElement(days))
			Expect(stored(ctx, ch)).NotTo(ContainElement(days + 1))
			advance(telem.Hour)
			Expect(stored(ctx, ch)).NotTo(ContainElement(days))
		},
		Entry("the rule starts", 35, 23*telem.Hour),
		Entry("its data is due", 29, 47*telem.Hour),
	)

	DescribeTable("Should follow a change that a person makes during a pass",
		func(
			ctx SpecContext,
			change func(
				context.Context, gorp.Tx, retention.Key, channel.Channel,
			) error,
			want []int,
		) {
			folder := f.createFolder(ctx, f.createProject(ctx))
			ch := f.createChannel(ctx, &folder, 40)
			f.createChannel(ctx, nil, 100)
			key := f.createRules(ctx, retention.Rule{
				Target:     &folder,
				Keep:       new(30 * day),
				KeepLonger: []retention.Protection{{}},
			})[0]
			// A pass asks for the needs once it knows what to delete.
			var during func(tx gorp.Tx) error
			f.cfg.Needs = func(ctx context.Context) ([]runtime.Need, error) {
				if during == nil {
					return nil, nil
				}
				return nil, f.cfg.DB.WithTx(ctx, during)
			}
			start()
			during = func(tx gorp.Tx) error { return change(ctx, tx, key, ch) }
			advance(day)
			Expect(stored(ctx, ch)).To(Equal(want))
		},
		Entry("a new range",
			func(
				ctx context.Context, tx gorp.Tx, _ retention.Key, _ channel.Channel,
			) error {
				return f.cfg.Ranger.NewWriter(tx).Create(ctx, &ranger.Range{
					Name: "Hot fire", TimeRange: f.ago(40).Range(f.ago(35)),
				})
			},
			slices.Concat(from(40, 36), from(29, 1)),
		),
		Entry("a rule that keeps more",
			func(
				ctx context.Context, tx gorp.Tx, key retention.Key, _ channel.Channel,
			) error {
				return f.cfg.Retention.NewWriter(tx).
					Apply(ctx, key, retention.NewSetAction(
						retention.SetPayload{Path: []string{"keep"}, Value: 35 * day},
					))
			},
			from(40, 1),
		),
		Entry("a rule that is deleted",
			func(
				ctx context.Context, tx gorp.Tx, key retention.Key, _ channel.Channel,
			) error {
				return f.cfg.Retention.NewWriter(tx).Delete(ctx, key)
			},
			from(40, 1),
		),
		Entry("a nearer rule that keeps the data",
			func(
				ctx context.Context, tx gorp.Tx, _ retention.Key, ch channel.Channel,
			) error {
				return f.cfg.Retention.NewWriter(tx).
					Create(ctx, &retention.Rule{Target: new(ch.ResourceID())})
			},
			from(40, 1),
		),
		Entry("a channel that moves out of the folder",
			func(
				ctx context.Context, tx gorp.Tx, _ retention.Key, ch channel.Channel,
			) error {
				return f.services.Channel.NewWriter(tx).SetGroup(ctx, nil, ch.Key())
			},
			from(40, 1),
		),
	)

	It("Should go on when a channel is deleted during a pass", func(ctx SpecContext) {
		var (
			folder = f.createFolder(ctx, f.createProject(ctx))
			gone   = f.createChannel(ctx, &folder, 40)
			ch     = f.createChannel(ctx, &folder, 40)
			key    = f.createRules(ctx, retention.Rule{
				Target: &folder, Keep: new(30 * day),
			})[0]
			during bool
		)
		f.createChannel(ctx, nil, 100)
		f.cfg.Needs = func(ctx context.Context) ([]runtime.Need, error) {
			if !during {
				return nil, nil
			}
			return nil, f.cfg.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return f.services.Channel.NewWriter(tx).Delete(ctx, gone.Key(), false)
			})
		}
		start()
		during = true
		advance(day)
		Expect(stored(ctx, ch)).To(Equal(from(29, 1)))
		Expect(statusOf(ctx, key)).To(HaveField("Variant", status.VariantSuccess))
	})

	It("Should keep the data of a range that comes back", func(ctx SpecContext) {
		var (
			ch  = f.createChannel(ctx, nil, 40)
			tr  = f.ago(40).Range(f.ago(35))
			rng = f.createRange(ctx, tr)
			key = f.createRules(ctx, retention.Rule{
				Target:     new(ch.ResourceID()),
				Keep:       new(30 * day),
				KeepLonger: []retention.Protection{{}},
			})[0]
		)
		f.createChannel(ctx, nil, 100)
		start()
		advance(day)
		f.write(ctx, func(tx gorp.Tx) error {
			return f.cfg.Ranger.NewWriter(tx).Delete(ctx, rng.Key)
		})
		advance(telem.Hour)
		Expect(statusOf(ctx, key)).To(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Data is no longer kept"),
		))
		f.createRange(ctx, tr)
		advance(telem.Hour)
		Expect(statusOf(ctx, key)).To(HaveField("Variant", status.VariantSuccess))
		advance(3 * day)
		Expect(stored(ctx, ch)).To(Equal(slices.Concat(from(40, 36), from(26, 1))))
	})

	It("Should wait 24 hours again when a person shortens the rule",
		func(ctx SpecContext) {
			ch := f.createChannel(ctx, nil, 40)
			f.createChannel(ctx, nil, 100)
			key := f.createRules(ctx, retention.Rule{
				Target: new(ch.ResourceID()), Keep: new(35 * day),
			})[0]
			start()
			advance(day)
			Expect(stored(ctx, ch)).To(Equal(from(34, 1)))
			f.write(ctx, func(tx gorp.Tx) error {
				return f.cfg.Retention.NewWriter(tx).
					Apply(ctx, key, retention.NewSetAction(
						retention.SetPayload{Path: []string{"keep"}, Value: 30 * day},
					))
			})
			advance(23 * telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(34, 1)))
			advance(telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(28, 1)))
		})

	Describe("a delete of more than half of all data", func() {
		It("Should wait 24 hours, across every rule", func(ctx SpecContext) {
			var (
				channels = make([]channel.Channel, 3)
				rules    = make([]retention.Rule, len(channels))
			)
			for i := range channels {
				channels[i] = f.createChannel(ctx, nil, 60)
				rules[i] = retention.Rule{
					Target: new(channels[i].ResourceID()), Keep: new(59 * day),
				}
			}
			keys := f.createRules(ctx, rules...)
			start()
			advance(day)
			By("holding all of them when they together take too much")
			advance(40 * day)
			for i, ch := range channels {
				Expect(stored(ctx, ch)).To(Equal(from(58, 1)))
				Expect(statusOf(ctx, keys[i])).To(SatisfyAll(
					HaveField("Variant", status.VariantWarning),
					HaveField("Message", "Waiting to delete a lot of data"),
				))
			}
			By("not waiting longer after a restart")
			stop()
			start()
			advance(23 * telem.Hour)
			for _, ch := range channels {
				Expect(stored(ctx, ch)).To(Equal(from(58, 1)))
			}
			advance(telem.Hour)
			for i, ch := range channels {
				Expect(stored(ctx, ch)).To(Equal(from(17, 1)))
				Expect(statusOf(ctx, keys[i])).
					To(HaveField("Variant", status.VariantSuccess))
			}
		})

		It("Should not end the wait early when storage fails for one rule",
			func(ctx SpecContext) {
				var (
					broken = f.createChannel(ctx, nil, 60)
					ch     = f.createChannel(ctx, nil, 60)
					other  = f.createChannel(ctx, nil, 60)
				)
				f.createRules(ctx, lo.Map(
					[]channel.Channel{broken, ch, other},
					func(c channel.Channel, _ int) retention.Rule {
						return retention.Rule{
							Target: new(c.ResourceID()), Keep: new(59 * day),
						}
					},
				)...)
				f.node.Framer.SetChannelResolver(f)
				start()
				advance(day)
				advance(40 * day)
				f.broken = broken.Key()
				advance(23 * telem.Hour)
				Expect(stored(ctx, ch)).To(Equal(from(58, 1)))
				advance(telem.Hour)
				Expect(stored(ctx, ch)).To(Equal(from(17, 1)))
			})

		It("Should wait for the next large delete while storage fails for one rule",
			func(ctx SpecContext) {
				var (
					broken = f.createChannel(ctx, nil, 10)
					ch     = f.createChannel(ctx, nil, 60)
				)
				f.createRules(ctx, lo.Map(
					[]channel.Channel{broken, ch},
					func(c channel.Channel, _ int) retention.Rule {
						return retention.Rule{
							Target: new(c.ResourceID()), Keep: new(59 * day),
						}
					},
				)...)
				f.node.Framer.SetChannelResolver(f)
				start()
				advance(day)
				f.broken = broken.Key()
				advance(35 * day)
				advance(day)
				Expect(stored(ctx, ch)).To(Equal(from(22, 1)))
				advance(day)
				Expect(stored(ctx, ch)).To(Equal(from(21, 1)))
				advance(17 * day)
				Expect(stored(ctx, ch)).To(Equal(from(21, 1)))
				advance(day)
				Expect(stored(ctx, ch)).To(Equal(from(3, 1)))
			})

		It("Should wait together with a new rule", func(ctx SpecContext) {
			ch := f.createChannel(ctx, nil, 40)
			key := f.createRules(ctx, retention.Rule{Keep: new(5 * day)})[0]
			start()
			Expect(statusOf(ctx, key)).To(HaveField(
				"Message", "Waiting to delete a lot of data",
			))
			advance(day)
			Expect(stored(ctx, ch)).To(Equal(from(4, 1)))
		})

		It("Should not wait once the rules take no more than half",
			func(ctx SpecContext) {
				ch := f.createChannel(ctx, nil, 40)
				f.createRules(ctx, retention.Rule{
					Target: new(ch.ResourceID()), Keep: new(39 * day),
				})
				start()
				advance(day)
				advance(30 * day)
				other := f.createChannel(ctx, nil, 200)
				advance(telem.Hour)
				Expect(stored(ctx, ch)).To(Equal(from(8, 1)))
				Expect(stored(ctx, other)).To(Equal(from(200, 1)))
			})
	})

	Describe("data that something still needs", func() {
		var (
			ch, free channel.Channel
			key      retention.Key
		)
		BeforeEach(func(ctx SpecContext) {
			folder := f.createFolder(ctx, f.createProject(ctx))
			ch = f.createChannel(ctx, &folder, 40)
			free = f.createChannel(ctx, &folder, 40)
			f.createChannel(ctx, nil, 200)
			key = f.createRules(ctx, retention.Rule{
				Target: &folder, Keep: new(30 * day),
			})[0]
			f.needs = []runtime.Need{{
				By:        "Upload to Sift",
				Channel:   ch.Key(),
				TimeRange: f.ago(35).Range(telem.TimeStampMax),
			}}
			start()
			advance(day)
		})

		It("Should keep it and name what needs it", func(ctx SpecContext) {
			Expect(stored(ctx, ch)).To(Equal(from(35, 1)))
			Expect(stored(ctx, free)).To(Equal(from(29, 1)))
			Expect(statusOf(ctx, key)).To(SatisfyAll(
				HaveField("Variant", status.VariantWarning),
				HaveField("Message", "Old data waits for Upload to Sift"),
			))
		})

		It("Should delete it once nothing needs it", func(ctx SpecContext) {
			f.needs = nil
			advance(telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(29, 1)))
			Expect(statusOf(ctx, key)).To(HaveField("Variant", status.VariantSuccess))
		})

		It("Should not name what needs only time with no data", func(ctx SpecContext) {
			f.needs[0].TimeRange.Start = f.ago(41)
			f.needs[0].TimeRange.End = f.ago(40)
			advance(telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(29, 1)))
			Expect(statusOf(ctx, key)).To(HaveField("Variant", status.VariantSuccess))
		})

		It("Should delete it when the disk is full", func(ctx SpecContext) {
			f.diskFull = true
			advance(telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(29, 1)))
		})
	})

	It("Should ask what still needs data only when a rule deletes", func(
		ctx SpecContext,
	) {
		asked := 0
		f.cfg.Needs = func(context.Context) ([]runtime.Need, error) {
			asked++
			return nil, nil
		}
		ch := f.createChannel(ctx, nil, 40)
		f.createChannel(ctx, nil, 100)
		start()
		f.createRules(ctx, retention.Rule{
			Target: new(ch.ResourceID()), Keep: new(30 * day),
		})
		advance(telem.Hour)
		Expect(asked).To(BeZero())
		advance(day)
		Expect(asked).To(Equal(1))
		Expect(stored(ctx, ch)).ToNot(ContainElement(40))
	})

	It("Should delete nothing in a pass that cannot tell what still needs data",
		func(ctx SpecContext) {
			ch := f.createChannel(ctx, nil, 40)
			f.createChannel(ctx, nil, 100)
			key := f.createRules(ctx, retention.Rule{
				Target: new(ch.ResourceID()), Keep: new(30 * day),
			})[0]
			broken := true
			f.cfg.Needs = func(context.Context) ([]runtime.Need, error) {
				if broken {
					return nil, errors.New("no answer")
				}
				return nil, nil
			}
			start()
			Expect(statusOf(ctx, key)).To(HaveField("Message", "Not started"))
			advance(day)
			Expect(stored(ctx, ch)).To(Equal(from(40, 1)))
			Expect(statusOf(ctx, key)).To(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Message", "Failed to delete old data"),
				HaveField("Description", HaveSuffix("The error was: No answer.")),
			))
			broken = false
			advance(telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(29, 1)))
			Expect(statusOf(ctx, key)).To(HaveField("Variant", status.VariantSuccess))
		})

	DescribeTable("Should go on with the other rules when storage fails for one",
		func(ctx SpecContext, inDelete bool) {
			var (
				broken = f.createChannel(ctx, nil, 40)
				ch     = f.createChannel(ctx, nil, 40)
				keys   = f.createRules(
					ctx,
					retention.Rule{
						Target: new(broken.ResourceID()),
						Keep:   new(30 * day),
					},
					retention.Rule{Target: new(ch.ResourceID()), Keep: new(30 * day)},
				)
				failing bool
			)
			f.createChannel(ctx, nil, 100)
			f.node.Framer.SetChannelResolver(f)
			// A pass asks for the needs after it measures what each rule deletes.
			f.cfg.Needs = func(context.Context) ([]runtime.Need, error) {
				if failing {
					f.broken = broken.Key()
				}
				return nil, nil
			}
			start()
			failing = true
			if !inDelete {
				f.broken = broken.Key()
			}
			advance(day)
			Expect(stored(ctx, ch)).To(Equal(from(29, 1)))
			Expect(statusOf(ctx, keys[1])).To(
				HaveField("Variant", status.VariantSuccess),
			)
			Expect(statusOf(ctx, keys[0])).To(SatisfyAll(
				HaveField("Variant", status.VariantError),
				HaveField("Message", "Failed to delete old data"),
				HaveField("Description", MatchRegexp(`(?i)disk fault\.$`)),
			))
			f.broken, failing = 0, false
			advance(telem.Hour)
			Expect(stored(ctx, broken)).To(Equal(from(29, 1)))
			Expect(statusOf(ctx, keys[0])).To(
				HaveField("Variant", status.VariantSuccess),
			)
		},
		Entry("while it measures what the rule deletes", false),
		Entry("while it deletes", true),
	)

	It("Should delete from the other channels when one refuses", func(ctx SpecContext) {
		var (
			folder = f.createFolder(ctx, f.createProject(ctx))
			held   = f.createChannel(ctx, &folder, 38)
			free   = f.createChannel(ctx, &folder, 40)
			key    = f.createRules(ctx, retention.Rule{
				Target: &folder, Keep: new(30 * day),
			})[0]
		)
		f.createChannel(ctx, nil, 200)
		w := f.openWriter(ctx, held, f.ago(40), framer.WriterModePersistOnly)
		f.record(w, held, f.ago(40), 24)
		start()
		advance(day)
		Expect(stored(ctx, free)).To(Equal(from(29, 1)))
		Expect(statusOf(ctx, key)).To(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Failed to delete the old data of 1 channel"),
			HaveField("Description", ContainSubstring(held.Name)),
			HaveField("Description", ContainSubstring("Recorder")),
		))
		Expect(w.Close()).To(Succeed())
		advance(telem.Hour)
		Expect(stored(ctx, held)).To(Equal(from(29, 1)))
		Expect(statusOf(ctx, key)).To(HaveField("Variant", status.VariantSuccess))
	})

	It("Should delete from a time channel of v0.62 with the many channels of its rule",
		func(ctx SpecContext) {
			// A delete takes from at most 500 channels at once.
			chs := make([]channel.Channel, 501)
			for i := range chs {
				chs[i] = channel.Channel{
					Name: UniqueChannelName(), DataType: telem.Int64T,
				}
			}
			chs[0].DataType = telem.TimestampT
			f.write(ctx, func(tx gorp.Tx) error {
				return f.services.Channel.NewWriter(tx).CreateMany(ctx, &chs)
			})
			clock, data := chs[0], chs[500]
			f.write(ctx, func(tx gorp.Tx) error {
				return gorp.WrapWriter[channel.Key, *channel.RetiredClock](tx).
					Set(ctx, &channel.RetiredClock{
						Key:   clock.Key(),
						Path:  clock.Name,
						Users: channel.Keys{data.Key()},
					})
			})
			// v0.62 stored the stamps of data as the samples of clock.
			keys := []cesium.ChannelKey{uint32(clock.Key()), uint32(data.Key())}
			w := MustSucceed(f.node.Storage.TS.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Types: map[cesium.ChannelKey]telem.DataType{
					keys[0]: telem.TimestampT, keys[1]: telem.Int64T,
				},
				Clock: keys[0],
				Start: f.ago(40),
			}))
			stamps, values := make([]telem.TimeStamp, 40*24), make([]int64, 40*24)
			for i := range stamps {
				stamps[i] = f.ago(40).Add(telem.TimeSpan(i) * telem.Hour)
			}
			MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
				telem.NewSeries(stamps), telem.NewSeries(values),
			}), nil))
			MustSucceed2(w.Commit(ctx, nil))
			Expect(w.Close(ctx)).To(Succeed())
			key := f.createRules(ctx, retention.Rule{Keep: new(30 * day)})[0]
			start()
			advance(day)
			Expect(statusOf(ctx, key)).To(HaveField("Variant", status.VariantSuccess))
			Expect(f.sizeOf(ctx, upTo(f.ago(29)), clock, data)).To(BeZero())
			Expect(stored(ctx, data)).To(Equal(from(29, 1)))
		})

	It("Should try again when every channel refuses", func(ctx SpecContext) {
		var (
			held = f.createChannel(ctx, nil, 38)
			key  = f.createRules(ctx, retention.Rule{
				Target: new(held.ResourceID()), Keep: new(30 * day),
			})[0]
		)
		f.createChannel(ctx, nil, 200)
		w := f.openWriter(ctx, held, f.ago(40), framer.WriterModePersistOnly)
		f.record(w, held, f.ago(40), 24)
		start()
		advance(day)
		Expect(statusOf(ctx, key)).To(SatisfyAll(
			HaveField("Variant", status.VariantWarning),
			HaveField("Message", "Failed to delete the old data of 1 channel"),
			HaveField("Description", ContainSubstring(held.Name)),
		))
		Expect(w.Close()).To(Succeed())
		Expect(stored(ctx, held)).To(Equal(append([]int{40}, from(38, 1)...)))
		advance(telem.Hour)
		Expect(stored(ctx, held)).To(Equal(from(29, 1)))
		Expect(statusOf(ctx, key)).To(HaveField("Variant", status.VariantSuccess))
	})

	It("Should keep the newest sample of a recording, which goes on",
		func(ctx SpecContext) {
			ch := f.createChannel(ctx, nil, 0)
			f.createChannel(ctx, nil, 100)
			w := f.openWriter(ctx, ch, f.ago(20), framer.WriterModePersistStream)
			f.record(w, ch, f.ago(20), 24)
			key := f.createRules(ctx, retention.Rule{
				Target: new(ch.ResourceID()), Keep: new(10 * day),
			})[0]
			start()
			advance(day)
			size := f.sizeOf(ctx, upTo(f.now), ch)
			Expect(size).To(BeNumerically(">", 0))
			Expect(size).To(BeNumerically("<", 100))
			deleted := statusOf(ctx, key)
			Expect(deleted).To(HaveField("Message", HavePrefix("Deleted ")))
			By("not deleting the newest sample again in each pass")
			advance(telem.Hour)
			Expect(statusOf(ctx, key)).To(Equal(deleted))
			f.record(w, ch, f.ago(1), 24)
			Expect(w.Close()).To(Succeed())
			advance(day)
			Expect(stored(ctx, ch)).To(Equal([]int{1}))
		})

	It("Should not make a wait longer when the clock goes back",
		func(ctx SpecContext) {
			ch := f.createChannel(ctx, nil, 40)
			f.createChannel(ctx, nil, 100)
			rng := f.createRange(ctx, f.ago(40).Range(f.ago(35)))
			f.createRules(ctx, retention.Rule{
				Target:     new(ch.ResourceID()),
				Keep:       new(30 * day),
				KeepLonger: []retention.Protection{{}},
			})
			start()
			advance(10 * day)
			f.write(ctx, func(tx gorp.Tx) error {
				return f.cfg.Ranger.NewWriter(tx).Delete(ctx, rng.Key)
			})
			advance(telem.Hour)
			stop()
			f.clock.Advance((-5 * day).Duration())
			start()
			Expect(stored(ctx, ch)).To(ContainElement(40))
			advance(day)
			Expect(stored(ctx, ch)).NotTo(ContainElement(40))
		})

	It("Should wait 24 hours when it finds no record of what a rule covered",
		func(ctx SpecContext) {
			ch := f.createChannel(ctx, nil, 40)
			f.createChannel(ctx, nil, 100)
			key := f.createRules(ctx, retention.Rule{
				Target: new(ch.ResourceID()), Keep: new(35 * day),
			})[0]
			start()
			advance(5 * day)
			Expect(stored(ctx, ch)).To(Equal(from(30, 1)))
			f.write(ctx, func(tx gorp.Tx) error {
				return gorp.WrapWriter[retention.Key, *retention.Coverage](tx).
					Delete(ctx, key)
			})
			advance(23 * telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(30, 1)))
			advance(telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(30, 1)))
			advance(23 * telem.Hour)
			Expect(stored(ctx, ch)).To(Equal(from(29, 1)))
		})

	It("Should stop when the rule goes with its folder",
		func(ctx SpecContext) {
			var (
				folder = f.createFolder(ctx, f.createProject(ctx))
				ch     = f.createChannel(ctx, &folder, 40)
				key    = f.createRules(ctx, retention.Rule{
					Target: &folder, Keep: new(35 * day),
				})[0]
			)
			f.createChannel(ctx, nil, 100)
			start()
			advance(day)
			f.write(ctx, func(tx gorp.Tx) error {
				g := MustSucceed(resource.ParseUUIDKey(folder))
				return f.cfg.Retention.NewWriter(tx).DeleteGroups(ctx, g)
			})
			advance(5 * day)
			Expect(stored(ctx, ch)).To(Equal(from(34, 1)))
			var statuses []status.Status[any]
			Expect(f.services.Status.NewRetrieve[any]().
				Where(status.MatchOwners[any](retention.ResourceID(key))).
				Entries(&statuses).
				Exec(ctx, f.cfg.DB)).To(Succeed())
			Expect(statuses).To(BeEmpty())
		})
})
