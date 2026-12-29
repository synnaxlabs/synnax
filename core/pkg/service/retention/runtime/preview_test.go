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
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/retention/runtime"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		f   *fixture
		svc *runtime.Service
	)
	BeforeEach(func(ctx SpecContext) {
		f = openFixture(ctx)
		svc = MustSucceed(runtime.NewService(f.cfg))
	})

	Describe("NewService", func() {
		DescribeTable("Should refuse a config with no",
			func(field string, unset func(c *runtime.ServiceConfig)) {
				unset(&f.cfg)
				Expect(runtime.NewService(f.cfg)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(field)),
				))
			},
			Entry("database", "db", func(c *runtime.ServiceConfig) { c.DB = nil }),
			Entry("rules", "retention", func(c *runtime.ServiceConfig) {
				c.Retention = nil
			}),
			Entry("channels", "channel", func(c *runtime.ServiceConfig) {
				c.Channel = nil
			}),
			Entry("ranges", "ranger", func(c *runtime.ServiceConfig) {
				c.Ranger = nil
			}),
			Entry("framer", "framer", func(c *runtime.ServiceConfig) {
				c.Framer = nil
			}),
			Entry("statuses", "status", func(c *runtime.ServiceConfig) {
				c.Status = nil
			}),
			Entry("needs", "needs", func(c *runtime.ServiceConfig) {
				c.Needs = nil
			}),
			Entry("disk state", "disk_full", func(c *runtime.ServiceConfig) {
				c.DiskFull = nil
			}),
		)

		It("Should use the system clock when the config has none", func() {
			f.cfg.Clock = nil
			MustSucceed(runtime.NewService(f.cfg))
			Expect(f.cfg.Validate()).To(MatchError(ContainSubstring("clock")))
		})

		It("Should keep the fields that an override does not set", func(
			ctx SpecContext,
		) {
			f.diskFull, f.needs = true, []runtime.Need{{By: "Upload"}}
			cfg := runtime.ServiceConfig{}.Override(f.cfg)
			Expect(cfg.DiskFull()).To(BeTrue())
			Expect(cfg.Needs(ctx)).To(Equal(f.needs))
			// Functions are never equal.
			f.cfg.DiskFull, f.cfg.Needs = nil, nil
			Expect(f.cfg.Override(runtime.ServiceConfig{})).To(Equal(f.cfg))
			Expect(runtime.ServiceConfig{}.Override(f.cfg)).To(Equal(f.cfg))
		})
	})

	Describe("Preview", func() {
		DescribeTable("Should give each channel to its nearest rule",
			func(ctx SpecContext, stored []string, target string, covered ...string) {
				var (
					engine  = f.createProject(ctx)
					outer   = f.createFolder(ctx, engine)
					inner   = f.createFolder(ctx, outer)
					other   = f.createFolder(ctx, f.createProject(ctx))
					targets = map[string]*resource.ID{
						"project": &engine, "outer": &outer, "inner": &inner,
						"core": nil,
					}
					// The counts of days differ, so each set of channels has its own
					// size.
					channels = map[string]channel.Channel{
						"in outer":   f.createChannel(ctx, &outer, 41),
						"in inner":   f.createChannel(ctx, &inner, 42),
						"own":        f.createChannel(ctx, &inner, 44),
						"in other":   f.createChannel(ctx, &other, 48),
						"loose":      f.createChannel(ctx, nil, 56),
						"in project": f.createChannel(ctx, &engine, 72),
					}
				)
				targets["own"] = new(channels["own"].ResourceID())
				for _, name := range stored {
					f.createRules(ctx, retention.Rule{
						Target: targets[name], Keep: new(telem.Hour),
					})
				}
				preview := MustSucceed(svc.Preview(
					ctx, retention.Rule{Target: targets[target], Keep: new(telem.Hour)},
				))
				Expect(preview.Size).To(Equal(f.sizeOf(
					ctx,
					upTo(f.now),
					lo.Map(covered, func(name string, _ int) channel.Channel {
						return channels[name]
					})...,
				)))
				Expect(preview.Freed).To(BeNumerically(">", 0))
			},
			Entry("for a channel", nil, "own", "own"),
			Entry("for a folder", nil, "inner", "in inner", "own"),
			Entry("for a folder that holds folders", nil, "outer",
				"in outer", "in inner", "own"),
			Entry("for a project", nil, "project",
				"in project", "in outer", "in inner", "own"),
			Entry("for a project with a rule on a folder in it", []string{"outer"},
				"project", "in project"),
			Entry("for the whole Core", nil, "core",
				"in project", "in outer", "in inner", "own", "in other", "loose"),
			Entry("for a folder with a rule on a channel", []string{"own"}, "inner",
				"in inner"),
			Entry("for a folder with a rule on a folder in it", []string{"inner"},
				"outer", "in outer"),
			Entry("for the Core with a rule on a project", []string{"project"},
				"core", "in other", "loose"),
			Entry("for a folder under wider rules",
				[]string{"core", "project", "outer"}, "inner", "in inner", "own"),
			Entry("for a rule in the place of the stored one",
				[]string{"inner", "own"}, "inner", "in inner"),
		)

		DescribeTable("Should delete what is older than the base time",
			func(ctx SpecContext, keep telem.TimeSpan, due float64) {
				ch := f.createChannel(ctx, nil, 100)
				preview := MustSucceed(svc.Preview(
					ctx, retention.Rule{Target: new(ch.ResourceID()), Keep: &keep},
				))
				// The rule starts in one day, which makes the samples one day older.
				Expect(preview.Size).To(Equal(f.sizeOf(ctx, upTo(f.ago(due-1)), ch)))
				Expect(preview.Starts).To(Equal(f.now.Add(day)))
				Expect(preview.KeptSize).To(BeZero())
				Expect(preview.KeptRanges).To(BeZero())
			},
			Entry("in steps of one hour for a short time", 2*telem.Hour, 2./24),
			Entry("at the hour before it", 90*telem.Minute, 2./24),
			Entry("in steps of one day for a long time", 90*day, 90.),
			Entry("at the day before it", 60*day+telem.Hour, 61.),
			Entry("in steps of a 30th of it", 5*day+telem.Hour, 5.+1./6),
			Entry("and nothing when all of it is newer", 200*day, 200.),
		)

		It("Should delete nothing with no base time", func(ctx SpecContext) {
			ch := f.createChannel(ctx, nil, 10)
			f.createRange(ctx, f.ago(9).Range(f.ago(8)))
			Expect(svc.Preview(ctx, retention.Rule{
				Target:     new(ch.ResourceID()),
				KeepLonger: []retention.Protection{{}},
			})).To(Equal(retention.Preview{Starts: f.now.Add(day)}))
		})

		It("Should delete nothing in a channel that stores no data", func(
			ctx SpecContext,
		) {
			ch := channel.Channel{
				Name: UniqueChannelName(), DataType: telem.Int64T, Virtual: true,
			}
			f.write(ctx, func(tx gorp.Tx) error {
				return f.services.Channel.NewWriter(tx).Create(ctx, &ch)
			})
			Expect(svc.Preview(ctx, retention.Rule{
				Target: new(ch.ResourceID()), Keep: new(day),
			})).To(Equal(retention.Preview{Starts: f.now.Add(day)}))
		})

		type rng struct {
			label      string
			start, end float64
		}
		type entry struct {
			label string
			keep  telem.TimeSpan
		}
		DescribeTable("Should keep the data that an entry protects",
			func(
				ctx SpecContext,
				entries []entry,
				ranges []rng,
				kept []rng,
				count int,
			) {
				ch := f.createChannel(ctx, nil, 100)
				labels := map[string]label.Key{
					"hot":  f.createLabel(ctx, "Hot fire"),
					"cold": f.createLabel(ctx, "Cold flow"),
				}
				r := retention.Rule{Target: new(ch.ResourceID()), Keep: new(30 * day)}
				for _, e := range entries {
					p := retention.Protection{}
					if e.label != "" {
						p.Label = new(labels[e.label])
					}
					if e.keep != 0 {
						p.Keep = new(e.keep)
					}
					r.KeepLonger = append(r.KeepLonger, p)
				}
				for _, rg := range ranges {
					var keys []label.Key
					if rg.label != "" {
						keys = append(keys, labels[rg.label])
					}
					f.createRange(ctx, f.ago(rg.start).Range(f.ago(rg.end)), keys...)
				}
				var size telem.Size
				for _, k := range kept {
					size += f.sizeOf(ctx, f.ago(k.start).Range(f.ago(k.end)), ch)
				}
				preview := MustSucceed(svc.Preview(ctx, r))
				Expect(preview.KeptSize).To(BeNumerically("~", size, 2*len(kept)))
				Expect(preview.KeptRanges).To(Equal(uint32(count)))
				Expect(preview.Size).To(BeNumerically(
					"~", f.sizeOf(ctx, upTo(f.ago(29)), ch)-size, 2*len(kept)+2,
				))
			},
			Entry("in any range, forever",
				[]entry{{}}, []rng{{"", 90, 80}, {"hot", 60, 50}},
				[]rng{{"", 90, 80}, {"", 60, 50}}, 2),
			Entry("only up to the base time",
				[]entry{{}}, []rng{{"", 40, 5}, {"", 20, 10}},
				[]rng{{"", 40, 29}}, 1),
			Entry("up to the time of the entry",
				[]entry{{"", 60 * day}}, []rng{{"", 90, 40}, {"", 95, 80}},
				[]rng{{"", 59, 40}}, 1),
			Entry("in the ranges with a label",
				[]entry{{"hot", 0}},
				[]rng{{"", 90, 85}, {"hot", 80, 75}, {"cold", 70, 65}},
				[]rng{{"", 80, 75}}, 1),
			Entry("by the longest time that covers it",
				[]entry{{"", 50 * day}, {"hot", 0}, {"cold", 40 * day}},
				[]rng{{"hot", 90, 85}, {"cold", 80, 45}},
				[]rng{{"", 90, 85}, {"", 49, 45}}, 2),
			Entry("once in ranges that overlap",
				[]entry{{}}, []rng{{"", 90, 70}, {"", 80, 60}},
				[]rng{{"", 90, 60}}, 2),
			Entry("and count no range without data",
				[]entry{{}}, []rng{{"", 300, 200}, {"", 90, 80}},
				[]rng{{"", 90, 80}}, 1),
			Entry("and nothing for less than the base time",
				[]entry{{"", 10 * day}}, []rng{{"", 90, 80}}, nil, 0),
			Entry("and nothing with no entry", nil, []rng{{"", 90, 80}}, nil, 0),
		)

		It("Should keep the data in a stored range that ends before it starts", func(
			ctx SpecContext,
		) {
			ch := f.createChannel(ctx, nil, 100)
			// The Writer refuses such a range.
			f.write(ctx, func(tx gorp.Tx) error {
				return gorp.WrapWriter[ranger.Key, *ranger.Range](tx).Set(
					ctx,
					&ranger.Range{
						Key:       uuid.New(),
						TimeRange: f.ago(80).Range(f.ago(90)),
					},
				)
			})
			Expect(MustSucceed(svc.Preview(ctx, retention.Rule{
				Target:     new(ch.ResourceID()),
				Keep:       new(30 * day),
				KeepLonger: []retention.Protection{{}},
			})).KeptSize).To(Equal(f.sizeOf(ctx, f.ago(90).Range(f.ago(80)), ch)))
		})

		It("Should preview a rule that has started at the time now", func(
			ctx SpecContext,
		) {
			ch := f.createChannel(ctx, nil, 60)
			r := retention.Rule{Target: new(ch.ResourceID()), Keep: new(40 * day)}
			f.createRules(ctx, r)
			f.clock.Advance((5 * day).Duration())
			preview := MustSucceed(svc.Preview(ctx, r))
			Expect(preview.Starts).To(Equal(f.now.Add(day)))
			Expect(preview.Size).To(Equal(f.sizeOf(ctx, upTo(f.ago(35)), ch)))
			By("starting again when the time gets shorter")
			r.Keep = new(31 * day)
			preview = MustSucceed(svc.Preview(ctx, r))
			Expect(preview.Starts).To(Equal(f.now.Add(6 * day)))
			Expect(preview.Size).To(Equal(f.sizeOf(ctx, upTo(f.ago(25)), ch)))
		})

		It("Should store and delete nothing", func(ctx SpecContext) {
			ch := f.createChannel(ctx, nil, 50)
			before := f.sizeOf(ctx, upTo(f.now), ch)
			DeferCleanup(f.cfg.Framer.OnHistoryChange(
				func(_ context.Context, c framer.HistoryChange) {
					defer GinkgoRecover()
					Fail(fmt.Sprintf("a preview reported the change %v", c))
				},
			))
			MustSucceed(svc.Preview(ctx, retention.Rule{Keep: new(telem.Hour)}))
			Expect(f.sizeOf(ctx, upTo(f.now), ch)).To(Equal(before))
			Expect(f.cfg.Retention.NewRetrieve().Count(ctx, f.cfg.DB)).To(BeZero())
		})

		It("Should return the errors of a draft", func(ctx SpecContext) {
			Expect(svc.Preview(ctx, retention.Rule{Keep: new(telem.Second)})).Error().
				To(MatchError(validate.ErrValidation))
			Expect(svc.Preview(ctx, retention.Rule{
				Target: new(group.ResourceID(uuid.New())),
			})).Error().To(MatchError(query.ErrNotFound))
		})
	})
})
