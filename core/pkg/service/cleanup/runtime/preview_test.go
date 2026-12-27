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
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/cleanup"
	"github.com/synnaxlabs/synnax/pkg/service/cleanup/runtime"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	framertestutil "github.com/synnaxlabs/synnax/pkg/service/framer/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	const day = 24 * telem.Hour
	var (
		cfg      runtime.ServiceConfig
		services framertestutil.Services
		projects *project.Service
		clock    *timetestutil.Clock
		now      telem.TimeStamp
		svc      *runtime.Service
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		services = framertestutil.OpenServices(ctx, node)
		projects = MustOpen(
			project.OpenService(ctx, project.ServiceConfig{DB: node.DB}),
		)
		// A step of a limit starts at each full hour and each full day.
		start := time.Date(2026, time.June, 1, 0, 0, 0, 0, time.UTC)
		clock = timetestutil.NewClock(start)
		now = telem.NewTimeStamp(start)
		cfg = runtime.ServiceConfig{
			DB:      node.DB,
			Channel: services.Channel,
			Clock:   clock,
			Cleanup: MustOpen(cleanup.OpenService(
				ctx, cleanup.ServiceConfig{DB: node.DB, Clock: clock},
			)),
			Ranger: MustOpen(ranger.OpenService(
				ctx, ranger.ServiceConfig{DB: node.DB, Group: services.Group},
			)),
			Framer: MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
				DB:           node.DB,
				Framer:       node.Framer,
				Channel:      services.Channel,
				Calculation:  services.Calculation,
				ChannelGraph: services.ChannelGraph,
			})),
		}
		svc = MustSucceed(runtime.NewService(cfg))
	})

	write := func(ctx SpecContext, f func(tx gorp.Tx) error) {
		GinkgoHelper()
		Expect(cfg.DB.WithTx(ctx, f)).To(Succeed())
	}
	createFolder := func(ctx SpecContext, parent resource.ID) resource.ID {
		GinkgoHelper()
		g := group.Group{
			Name:   UniqueChannelName(),
			Scope:  resource.TypeChannel,
			Parent: &parent,
		}
		write(ctx, func(tx gorp.Tx) error {
			return services.Group.NewWriter(tx).Create(ctx, &g)
		})
		return g.ResourceID()
	}
	createProject := func(ctx SpecContext) resource.ID {
		GinkgoHelper()
		p := project.Project{Name: UniqueChannelName()}
		write(ctx, func(tx gorp.Tx) error {
			return projects.NewWriter(tx).Create(ctx, &p)
		})
		return p.ResourceID()
	}
	// createChannel creates a channel in parent, a folder or a project, with one sample
	// for each hour of the last days before now.
	createChannel := func(
		ctx SpecContext, parent *resource.ID, days int,
	) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{Name: UniqueChannelName(), DataType: telem.Int64T}
		if parent != nil {
			key := MustSucceed(resource.ParseUUIDKey(*parent))
			if parent.Type == resource.TypeProject {
				ch.Project = &key
			} else {
				ch.Group = &key
			}
		}
		write(ctx, func(tx gorp.Tx) error {
			return services.Channel.NewWriter(tx).Create(ctx, &ch)
		})
		var (
			start  = now.Add(-telem.TimeSpan(days) * day)
			values = make([]int64, 24*days)
			stamps = make([]telem.TimeStamp, len(values))
		)
		for i := range stamps {
			stamps[i] = start.Add(telem.TimeSpan(i) * telem.Hour)
			values[i] = int64(i)
		}
		w := MustSucceed(cfg.Framer.OpenWriter(ctx, framer.WriterConfig{
			Start:          start,
			Keys:           channel.Keys{ch.Key()},
			ControlSubject: control.Subject{Name: "test"},
		}))
		Expect(w.Write(frame.NewMulti(
			channel.Keys{w.Clocks()[ch.Key()], ch.Key()},
			[]telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)},
		))).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		return ch
	}
	createRange := func(
		ctx SpecContext, tr telem.TimeRange, labels ...label.Key,
	) {
		GinkgoHelper()
		r := ranger.Range{Name: "Hot fire", TimeRange: tr, Labels: labels}
		write(ctx, func(tx gorp.Tx) error {
			return cfg.Ranger.NewWriter(tx).Create(ctx, &r)
		})
	}
	createLabel := func(ctx SpecContext, name string) label.Key {
		GinkgoHelper()
		l := label.Label{Name: name, Color: color.Ref{Variant: color.FixedRef{
			Value: MustSucceed(xcolor.Parse("#ff0000")),
		}}}
		write(ctx, func(tx gorp.Tx) error {
			return services.Label.NewWriter(tx).Create(ctx, &l)
		})
		return l.Key
	}
	createRules := func(ctx SpecContext, rules ...cleanup.Rule) {
		GinkgoHelper()
		write(ctx, func(tx gorp.Tx) error {
			return cfg.Cleanup.NewWriter(tx).CreateMany(ctx, &rules)
		})
	}
	// ago returns the time that is days before now.
	ago := func(days float64) telem.TimeStamp {
		return now.Add(-telem.TimeSpan(days * float64(day)))
	}
	sizeOf := func(
		ctx SpecContext, tr telem.TimeRange, channels ...channel.Channel,
	) telem.Size {
		GinkgoHelper()
		keys := lo.Map(channels, func(c channel.Channel, _ int) channel.Key {
			return c.Key()
		})
		return MustSucceed(
			cfg.Framer.PreviewDelete(ctx, keys, tr, nil, nil),
		).Size
	}
	upTo := func(end telem.TimeStamp) telem.TimeRange {
		return telem.TimeStampMin.Range(end)
	}

	Describe("NewService", func() {
		DescribeTable("Should refuse a config with no",
			func(field string, clear func(c *runtime.ServiceConfig)) {
				clear(&cfg)
				Expect(runtime.NewService(cfg)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(field)),
				))
			},
			Entry("database", "db", func(c *runtime.ServiceConfig) { c.DB = nil }),
			Entry("rules", "cleanup", func(c *runtime.ServiceConfig) {
				c.Cleanup = nil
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
		)

		It("Should use the system clock when the config has none", func() {
			cfg.Clock = nil
			MustSucceed(runtime.NewService(cfg))
			Expect(cfg.Validate()).To(MatchError(ContainSubstring("clock")))
		})

		It("Should keep the fields that an override does not set", func() {
			Expect(cfg.Override(runtime.ServiceConfig{})).To(Equal(cfg))
			Expect(runtime.ServiceConfig{}.Override(cfg)).To(Equal(cfg))
			Expect(MustSucceed(config.New(runtime.ServiceConfig{}, cfg))).
				To(Equal(cfg))
		})
	})

	Describe("Preview", func() {
		DescribeTable("Should give each channel to its nearest rule",
			func(ctx SpecContext, stored []string, target string, covered ...string) {
				var (
					engine  = createProject(ctx)
					outer   = createFolder(ctx, engine)
					inner   = createFolder(ctx, outer)
					other   = createFolder(ctx, createProject(ctx))
					targets = map[string]*resource.ID{
						"project": &engine, "outer": &outer, "inner": &inner,
						"core": nil,
					}
					// The counts of days differ, so each set of channels has its own
					// size.
					channels = map[string]channel.Channel{
						"in outer":   createChannel(ctx, &outer, 41),
						"in inner":   createChannel(ctx, &inner, 42),
						"own":        createChannel(ctx, &inner, 44),
						"in other":   createChannel(ctx, &other, 48),
						"loose":      createChannel(ctx, nil, 56),
						"in project": createChannel(ctx, &engine, 72),
					}
				)
				targets["own"] = new(channels["own"].ResourceID())
				for _, name := range stored {
					createRules(ctx, cleanup.Rule{
						Target: targets[name], Keep: new(telem.Hour),
					})
				}
				preview := MustSucceed(svc.Preview(
					ctx, cleanup.Rule{Target: targets[target], Keep: new(telem.Hour)},
				))
				Expect(preview.Size).To(Equal(sizeOf(
					ctx,
					upTo(now),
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
				ch := createChannel(ctx, nil, 100)
				preview := MustSucceed(svc.Preview(
					ctx, cleanup.Rule{Target: new(ch.ResourceID()), Keep: &keep},
				))
				// The rule starts in one day, which makes the samples one day older.
				Expect(preview.Size).To(Equal(sizeOf(ctx, upTo(ago(due-1)), ch)))
				Expect(preview.Starts).To(Equal(now.Add(day)))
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
			ch := createChannel(ctx, nil, 10)
			createRange(ctx, ago(9).Range(ago(8)))
			Expect(svc.Preview(ctx, cleanup.Rule{
				Target:     new(ch.ResourceID()),
				KeepLonger: []cleanup.Protection{{}},
			})).To(Equal(cleanup.Preview{Starts: now.Add(day)}))
		})

		It("Should delete nothing in a channel that stores no data", func(
			ctx SpecContext,
		) {
			ch := channel.Channel{
				Name: UniqueChannelName(), DataType: telem.Int64T, Virtual: true,
			}
			write(ctx, func(tx gorp.Tx) error {
				return services.Channel.NewWriter(tx).Create(ctx, &ch)
			})
			Expect(svc.Preview(ctx, cleanup.Rule{
				Target: new(ch.ResourceID()), Keep: new(day),
			})).To(Equal(cleanup.Preview{Starts: now.Add(day)}))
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
				ch := createChannel(ctx, nil, 100)
				labels := map[string]label.Key{
					"hot":  createLabel(ctx, "Hot fire"),
					"cold": createLabel(ctx, "Cold flow"),
				}
				r := cleanup.Rule{Target: new(ch.ResourceID()), Keep: new(30 * day)}
				for _, e := range entries {
					p := cleanup.Protection{}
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
					createRange(ctx, ago(rg.start).Range(ago(rg.end)), keys...)
				}
				var size telem.Size
				for _, k := range kept {
					size += sizeOf(ctx, ago(k.start).Range(ago(k.end)), ch)
				}
				preview := MustSucceed(svc.Preview(ctx, r))
				Expect(preview.KeptSize).To(BeNumerically("~", size, 2*len(kept)))
				Expect(preview.KeptRanges).To(Equal(uint32(count)))
				Expect(preview.Size).To(BeNumerically(
					"~", sizeOf(ctx, upTo(ago(29)), ch)-size, 2*len(kept)+2,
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
			ch := createChannel(ctx, nil, 100)
			// The Writer refuses such a range.
			write(ctx, func(tx gorp.Tx) error {
				return gorp.WrapWriter[ranger.Key, *ranger.Range](tx).Set(
					ctx,
					&ranger.Range{Key: uuid.New(), TimeRange: ago(80).Range(ago(90))},
				)
			})
			Expect(MustSucceed(svc.Preview(ctx, cleanup.Rule{
				Target:     new(ch.ResourceID()),
				Keep:       new(30 * day),
				KeepLonger: []cleanup.Protection{{}},
			})).KeptSize).To(Equal(sizeOf(ctx, ago(90).Range(ago(80)), ch)))
		})

		It("Should preview a rule that has started at the time now", func(
			ctx SpecContext,
		) {
			ch := createChannel(ctx, nil, 60)
			r := cleanup.Rule{Target: new(ch.ResourceID()), Keep: new(40 * day)}
			createRules(ctx, r)
			clock.Advance((5 * day).Duration())
			preview := MustSucceed(svc.Preview(ctx, r))
			Expect(preview.Starts).To(Equal(now.Add(day)))
			Expect(preview.Size).To(Equal(sizeOf(ctx, upTo(ago(35)), ch)))
			By("starting again when the time gets shorter")
			r.Keep = new(31 * day)
			preview = MustSucceed(svc.Preview(ctx, r))
			Expect(preview.Starts).To(Equal(now.Add(6 * day)))
			Expect(preview.Size).To(Equal(sizeOf(ctx, upTo(ago(25)), ch)))
		})

		It("Should store and delete nothing", func(ctx SpecContext) {
			ch := createChannel(ctx, nil, 50)
			before := sizeOf(ctx, upTo(now), ch)
			MustSucceed(svc.Preview(ctx, cleanup.Rule{Keep: new(telem.Hour)}))
			Expect(sizeOf(ctx, upTo(now), ch)).To(Equal(before))
			Expect(cfg.Cleanup.NewRetrieve().Count(ctx, cfg.DB)).To(BeZero())
		})

		It("Should return the errors of a draft", func(ctx SpecContext) {
			Expect(svc.Preview(ctx, cleanup.Rule{Keep: new(telem.Second)})).Error().
				To(MatchError(validate.ErrValidation))
			Expect(svc.Preview(ctx, cleanup.Rule{
				Target: new(group.ResourceID(uuid.New())),
			})).Error().To(MatchError(query.ErrNotFound))
		})
	})
})
