// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package session_test

import (
	"encoding/json/v2"
	"maps"
	"path"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Retention rules", func() {
	const (
		siteFolder  = standFolder + "/channels/site"
		siteFile    = siteFolder + "/folder.json"
		channelFile = siteFolder + "/channels.json"

		projectRule = "project.json:retention"
		siteRule    = "channels/site/folder.json:retention"
		busRule     = "channels/site/channels.json:retention#bus_voltage"
		busEntry    = "channels/site/channels.json#bus_voltage"
	)
	var (
		c            core
		applier      *session.Applier
		p            project.Project
		site         group.Group
		bus, current channel.Channel
		acceptance   label.Label
	)
	createFolder := func(ctx SpecContext, name string, in resource.ID) group.Group {
		GinkgoHelper()
		return c.createGroup(ctx, group.Group{
			Name: name, Scope: resource.TypeChannel, Parent: &in,
		})
	}
	BeforeEach(func(ctx SpecContext) {
		c = openCore(ctx)
		applier = c.applier()
		p = c.createProject(ctx, "Stand 3")
		site = createFolder(ctx, "site", p.ResourceID())
		bus = c.createChannel(ctx, "bus_voltage", telem.Float32T, site, &p.Key, nil)
		current = c.createChannel(
			ctx, "bus_current", telem.Float32T, site, &p.Key, nil,
		)
		acceptance = label.Label{Name: "Acceptance", Color: color.Ref{
			Variant: color.FixedRef{Value: xcolor.Color{R: 255, A: 255}},
		}}
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Label.NewWriter(tx).Create(ctx, &acceptance)
		})
	})

	// createRule makes a rule for target, or for the whole Core when target is nil.
	createRule := func(
		ctx SpecContext,
		target *resource.ID,
		keep *telem.TimeSpan,
		longer ...retention.Protection,
	) retention.Rule {
		GinkgoHelper()
		r := retention.Rule{Target: target, Keep: keep, KeepLonger: longer}
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Retention.NewWriter(tx).Create(ctx, &r)
		})
		return r
	}
	days := func(n int) *telem.TimeSpan { return new(telem.TimeSpan(n) * telem.Day) }
	// kept returns how long each rule of on keeps data, by its target.
	kept := func(ctx SpecContext, on core) map[resource.ID]string {
		GinkgoHelper()
		var rules []retention.Rule
		Expect(
			on.Retention.NewRetrieve().Entries(&rules).Exec(ctx, on.db),
		).To(Succeed())
		out := make(map[resource.ID]string, len(rules))
		for _, r := range rules {
			keep := "forever"
			if r.Keep != nil {
				keep = r.Keep.String()
			}
			out[lo.FromPtr(r.Target)] = keep
		}
		return out
	}
	record := func(ctx SpecContext, ch channel.Channel) {
		GinkgoHelper()
		w := MustSucceed(c.Framer.OpenWriter(ctx, framer.WriterConfig{
			Keys:           channel.Keys{ch.Key()},
			Start:          telem.Now(),
			ArrivalTimed:   new(true),
			ControlSubject: control.Subject{Name: "stand"},
		}))
		Expect(w.Write(frame.NewUnary(
			ch.Key(), telem.NewSeriesV[float32](1, 2),
		))).To(BeTrue())
		MustSucceed2(w.Commit())
		Expect(w.Close()).To(Succeed())
	}
	all := func(access.Action, resource.ID) bool { return true }

	// filesOf returns the files of the unit of p, or of the global records for nil, as
	// an export of on writes them.
	filesOf := func(ctx SpecContext, on core, p *project.Key) map[string]string {
		GinkgoHelper()
		units := session.Units{Global: p == nil}
		if p != nil {
			units.Projects = []project.Key{*p}
		}
		files := MustSucceed(on.applier().Export(ctx, on.db, units, nil))
		out := contents(files)
		if p != nil {
			delete(out, "synnax.json")
		}
		return out
	}
	// projectNamed returns the key of the project of on with name, such as one that an
	// apply made.
	projectNamed := func(ctx SpecContext, on core, name string) *project.Key {
		GinkgoHelper()
		var made project.Project
		Expect(on.Project.NewRetrieve().
			Where(project.MatchNames(name)).
			Entry(&made).
			Exec(ctx, on.db)).To(Succeed())
		return &made.Key
	}
	plan := func(
		ctx SpecContext,
		unit session.Unit,
		picks ...impact.UnitPick,
	) (session.UnitResult, error) {
		read, err := applier.Read(ctx, unit)
		if err != nil {
			return session.UnitResult{}, err
		}
		tx := c.db.OpenTx()
		defer func() { Expect(tx.Close()).To(Succeed()) }()
		return applier.Plan(ctx, tx, read, session.UnitOptions{Picks: picks})
	}
	applyWith := func(
		ctx SpecContext,
		on core,
		unit session.Unit,
		opts session.UnitOptions,
	) (session.UnitResult, error) {
		applier := on.applier()
		read, err := applier.Read(ctx, unit)
		if err != nil {
			return session.UnitResult{}, err
		}
		var res session.UnitResult
		err = on.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			res, err = applier.Apply(ctx, tx, read, opts)
			return err
		})
		return res, err
	}
	apply := func(
		ctx SpecContext,
		unit session.Unit,
		picks ...impact.UnitPick,
	) (session.UnitResult, error) {
		return applyWith(
			ctx, c, unit, session.UnitOptions{Picks: picks, Allows: all},
		)
	}
	// applied applies the files that the Core holds of the project, or of the global
	// records for nil, so they are the base of the unit that it returns.
	applied := func(ctx SpecContext, p *project.Key) session.Unit {
		GinkgoHelper()
		unit := session.Unit{
			Project: p, Files: filesOf(ctx, c, p), Commit: firstCommit,
		}
		if p != nil {
			unit.Path = standFolder
		}
		Expect(MustSucceed(apply(ctx, unit)).Lines).To(BeEmpty())
		unit.BaseFiles, unit.Files = unit.Files, maps.Clone(unit.Files)
		unit.Base, unit.Commit = new(firstCommit), secondCommit
		return unit
	}
	// change gives the JSON object at the path at of files to f.
	change := func(files map[string]string, at string, f func(map[string]any)) {
		GinkgoHelper()
		file := map[string]any{}
		if text, ok := files[at]; ok {
			Expect(json.Unmarshal([]byte(text), &file)).To(Succeed())
		}
		f(file)
		files[at] = string(MustSucceed(json.Marshal(file)))
	}
	rule := func(keep string, longer ...any) map[string]any {
		return map[string]any{
			"keep": keep, "keep_longer": append([]any{}, longer...),
		}
	}
	// setRule gives the file of a folder or a project at the path at the rule r, or
	// none for nil.
	setRule := func(files map[string]string, at string, r map[string]any) {
		GinkgoHelper()
		change(files, at, func(file map[string]any) {
			delete(file, "retention")
			delete(file, "retention_version")
			if r != nil {
				file["retention"], file["retention_version"] = r, 0
			}
		})
	}
	// setSite gives the folder of the channels the rule r, or none for nil.
	setSite := func(files map[string]string, r map[string]any) {
		GinkgoHelper()
		setRule(files, siteFile, r)
		change(files, siteFile, func(file map[string]any) { file["name"] = "site" })
	}
	// channelsOf returns the channels that file, a list of channels, holds. A change of
	// one of them changes file.
	channelsOf := func(file map[string]any) []map[string]any {
		GinkgoHelper()
		list, ok := file["channels"].([]any)
		Expect(ok).To(BeTrue())
		return lo.Map(list, func(e any, _ int) map[string]any {
			entry, ok := e.(map[string]any)
			Expect(ok).To(BeTrue())
			return entry
		})
	}
	isBus := func(entry map[string]any, _ int) bool {
		return entry["name"] == "bus_voltage"
	}
	// setBusRule does for the bus voltage what setRule does for a folder.
	setBusRule := func(files map[string]string, r map[string]any) {
		GinkgoHelper()
		change(files, channelFile, func(file map[string]any) {
			delete(file, "retention_version")
			for _, entry := range lo.Filter(channelsOf(file), isBus) {
				delete(entry, "retention")
				if r != nil {
					entry["retention"], file["retention_version"] = r, 0
				}
			}
		})
	}
	// moveBus moves the bus voltage to the list of channels at the path to.
	moveBus := func(files map[string]string, to string) {
		GinkgoHelper()
		var moved []map[string]any
		change(files, channelFile, func(file map[string]any) {
			moved, file["channels"] = lo.FilterReject(channelsOf(file), isBus)
		})
		change(files, to, func(file map[string]any) {
			file["channels"] = append(channelsOf(file), moved...)
		})
	}
	line := func(res session.UnitResult, at string) impact.UnitLine {
		GinkgoHelper()
		return MustBeOK(lo.Find(res.Lines, func(l impact.UnitLine) bool {
			return l.Path == at
		}))
	}
	linePaths := func(res session.UnitResult) []string {
		return lo.Map(
			res.Lines,
			func(l impact.UnitLine, _ int) string { return l.Path },
		)
	}
	pick := func(at string, choice impact.UnitChoice) impact.UnitPick {
		return impact.UnitPick{Path: at, Choice: &choice}
	}
	needsPick := func(at string) OmegaMatcher {
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				at+": the Core would keep recorded data for less time",
			)),
		)
	}

	Describe("Export", func() {
		It("Should write each rule in the file of its target", func(ctx SpecContext) {
			createRule(ctx, nil, days(365))
			createRule(
				ctx,
				new(p.ResourceID()),
				days(90),
				retention.Protection{Label: &acceptance.Key},
				retention.Protection{Keep: days(180)},
			)
			createRule(ctx, new(site.ResourceID()), new(36*telem.Hour))
			createRule(ctx, new(bus.ResourceID()), nil)
			Expect(filesOf(ctx, c, nil)["retention.json"]).To(MatchJSON(
				`{"version": 0, "type": "retention_rule", "keep": "365d",
				"keep_longer": []}`,
			))
			files := filesOf(ctx, c, &p.Key)
			Expect(files).ToNot(HaveKey("retention.json"))
			Expect(files[standFolder+"/project.json"]).To(MatchJSON(
				`{"version": 4, "type": "project", "retention_version": 0,
				"name": "Stand 3", "retention": {"keep": "90d", "keep_longer": [
				{"label": "Acceptance", "keep": "forever"}, {"keep": "180d"}]}}`,
			))
			Expect(files[siteFile]).To(MatchJSON(
				`{"retention_version": 0, "name": "site",
				"retention": {"keep": "1d 12h", "keep_longer": []}}`,
			))
			var list struct {
				RetentionVersion *int             `json:"retention_version"`
				Channels         []map[string]any `json:"channels"`
			}
			Expect(json.Unmarshal([]byte(files[channelFile]), &list)).To(Succeed())
			Expect(list.RetentionVersion).To(HaveValue(BeZero()))
			byName := lo.KeyBy(list.Channels, func(e map[string]any) any {
				return e["name"]
			})
			Expect(byName["bus_voltage"]).To(HaveKeyWithValue(
				"retention", map[string]any{"keep": "forever", "keep_longer": []any{}},
			))
			Expect(byName["bus_current"]).ToNot(HaveKey("retention"))
		})

		It("Should write no field of a rule in a tree with no rule", func(
			ctx SpecContext,
		) {
			files := filesOf(ctx, c, nil)
			Expect(files).ToNot(HaveKey("retention.json"))
			maps.Copy(files, filesOf(ctx, c, &p.Key))
			for at, text := range files {
				Expect(text).ToNot(ContainSubstring("retention"), at)
			}
		})

		DescribeTable("Should name the place of a rule whose label no path names", func(
			ctx SpecContext,
			target func() *resource.ID,
			at string,
		) {
			createRule(
				ctx,
				target(),
				days(30),
				retention.Protection{Label: &acceptance.Key},
			)
			units := session.Units{Global: true, Projects: []project.Key{p.Key}}
			readable := func(id resource.ID) bool { return id != acceptance.ResourceID() }
			Expect(
				c.applier().Export(ctx, c.db, units, readable),
			).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(HavePrefix(at+": no path names the label")),
				))
		},
			Entry(
				"the whole Core", func() *resource.ID { return nil }, "retention.json",
			),
			Entry(
				"a project",
				func() *resource.ID { return new(p.ResourceID()) },
				standFolder+"/project.json",
			),
			Entry(
				"a folder",
				func() *resource.ID { return new(site.ResourceID()) },
				siteFile,
			),
			Entry(
				"a channel",
				func() *resource.ID { return new(bus.ResourceID()) },
				channelFile+"#bus_voltage",
			),
		)

		It("Should give another Core the same rules", func(ctx SpecContext) {
			createRule(
				ctx,
				nil,
				days(365),
				retention.Protection{Label: &acceptance.Key},
			)
			createRule(ctx, new(p.ResourceID()), nil)
			createRule(ctx, new(site.ResourceID()), days(30))
			createRule(ctx, new(bus.ResourceID()), days(7))
			global, stand := filesOf(ctx, c, nil), filesOf(ctx, c, &p.Key)
			next := openCore(ctx)
			opts := session.UnitOptions{Allows: all}
			MustSucceed(applyWith(
				ctx, next, session.Unit{Files: global, Commit: firstCommit}, opts,
			))
			res := MustSucceed(applyWith(ctx, next, session.Unit{
				Path: standFolder, Files: stand, Commit: firstCommit,
			}, opts))
			Expect(linePaths(res)).To(ContainElements(projectRule, siteRule, busRule))
			Expect(filesOf(ctx, next, nil)).To(Equal(global))
			Expect(filesOf(ctx, next, projectNamed(ctx, next, "Stand 3"))).
				To(Equal(stand))
		})
	})

	Describe("Files with a wrong rule", func() {
		DescribeTable("Should name the file and the field",
			func(ctx SpecContext, set func(files map[string]string), message string) {
				unit := applied(ctx, &p.Key)
				set(unit.Files)
				Expect(plan(ctx, unit)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("no keep", func(files map[string]string) {
				setSite(files, map[string]any{"keep_longer": []any{}})
			}, "channels/site/folder.json: retention.keep: required"),
			Entry("no keep_longer", func(files map[string]string) {
				setSite(files, map[string]any{"keep": "30d"})
			}, "channels/site/folder.json: retention.keep_longer: required"),
			Entry("a time in words", func(files map[string]string) {
				setRule(files, standFolder+"/project.json", rule("30 days"))
			}, `project.json: retention.keep: must be written as "30d"`),
			Entry("a time under one hour", func(files map[string]string) {
				setBusRule(files, rule("30m"))
			}, `retention.keep: must be "forever" or at least one hour`),
			Entry("no time in an entry", func(files map[string]string) {
				setSite(files, rule("30d", map[string]any{}))
			}, "folder.json: retention.keep_longer.0.keep: required"),
			Entry("a label that is not there", func(files map[string]string) {
				setSite(files, rule(
					"30d", map[string]any{"label": "Hot fire", "keep": "forever"},
				))
			}, "folder.json: retention.keep_longer.0.label"),
			Entry("two entries with one label", func(files map[string]string) {
				entry := map[string]any{"label": "Acceptance", "keep": "forever"}
				setSite(files, rule("30d", entry, entry))
			}, "folder.json: retention.keep_longer.1.label: another entry"),
			Entry("a name in a rule", func(files map[string]string) {
				r := rule("30d")
				r["name"] = "Site"
				setSite(files, r)
			}, "retention.name"),
			Entry("a field that no file holds", func(files map[string]string) {
				change(files, siteFile, func(file map[string]any) {
					file["name"], file["retentions"] = "site", rule("30d")
				})
			}, "folder.json: retentions"),
			Entry("no version", func(files map[string]string) {
				setSite(files, rule("30d"))
				change(files, siteFile, func(file map[string]any) {
					delete(file, "retention_version")
				})
			}, "retention_version"),
			Entry("a newer version", func(files map[string]string) {
				setSite(files, rule("30d"))
				change(files, siteFile, func(file map[string]any) {
					file["retention_version"] = 99
				})
			}, `"retention_rule" up to version 0, and the file has version 99`),
			Entry("a rule of a folder of another type", func(files map[string]string) {
				at := standFolder + "/logs/site/folder.json"
				files[at] = `{"name": "site"}`
				setRule(files, at, rule("30d"))
			}, "only a folder of channels can have a retention rule"),
			Entry("a rule of a folder with no channel", func(files map[string]string) {
				at := standFolder + "/channels/spare/folder.json"
				files[at] = `{"name": "spare"}`
				setRule(files, at, rule("30d"))
			}, "the folder holds no channel"),
			Entry("a second rule of one folder", func(files map[string]string) {
				setSite(files, rule("30d"))
				at := standFolder + "/channels/spare/folder.json"
				files[at] = `{"name": "site"}`
				setRule(files, at, rule("60d"))
			}, "holds a rule of the folder too"),
			Entry("the rule of the whole Core in a project", func(
				files map[string]string,
			) {
				files["retention.json"] = `{"version": 0, "type": "retention_rule",
					"keep": "30d", "keep_longer": []}`
			}, "retention.json: is outside the folder projects/stand 3 of the unit"),
		)

		It("Should refuse another type in the file of the whole Core", func(
			ctx SpecContext,
		) {
			unit := applied(ctx, nil)
			unit.Files["retention.json"] = `{"version": 0, "type": "label", "name": "A"}`
			Expect(plan(ctx, unit)).Error().To(MatchError(ContainSubstring(
				`retention.json: type: must be "retention_rule"`,
			)))
		})
	})

	Describe("Plan and apply", func() {
		It("Should have no line for rules that the Core holds", func(ctx SpecContext) {
			createRule(ctx, new(p.ResourceID()), days(90))
			createRule(ctx, new(site.ResourceID()), days(30))
			createRule(ctx, new(bus.ResourceID()), nil)
			unit := applied(ctx, &p.Key)
			Expect(MustSucceed(plan(ctx, unit)).Lines).To(BeEmpty())
		})

		It("Should create, change, and delete rules", func(ctx SpecContext) {
			createRule(ctx, new(p.ResourceID()), days(90))
			stored := createRule(ctx, new(bus.ResourceID()), days(7))
			unit := applied(ctx, &p.Key)
			setRule(unit.Files, standFolder+"/project.json", nil)
			setSite(unit.Files, rule("30d"))
			setBusRule(unit.Files, rule("forever", map[string]any{"keep": "8d"}))
			res := MustSucceed(apply(ctx, unit))
			Expect(linePaths(res)).To(ConsistOf(projectRule, siteRule, busRule))
			for _, l := range res.Lines {
				Expect(l.Type).To(Equal(resource.TypeRetentionRule))
				Expect(l.Side).To(Equal(impact.UnitSideFiles))
				Expect(l.Shortened).To(BeZero())
			}
			Expect(line(res, projectRule).Change).To(Equal(impact.UnitChangeDelete))
			Expect(line(res, projectRule).Before).
				To(HaveValue(ContainSubstring(`"90d"`)))
			Expect(line(res, siteRule).Change).To(Equal(impact.UnitChangeCreate))
			Expect(line(res, siteRule).After).To(HaveValue(ContainSubstring(`"30d"`)))
			Expect(line(res, busRule).Change).To(Equal(impact.UnitChangeUpdate))
			Expect(line(res, busRule).Record).
				To(HaveValue(Equal(retention.ResourceID(stored.Key))))
			Expect(kept(ctx, c)).To(Equal(map[resource.ID]string{
				site.ResourceID(): "30d", bus.ResourceID(): "forever",
			}))
			var now retention.Rule
			Expect(c.Retention.NewRetrieve().
				Where(retention.MatchKeys(stored.Key)).
				Entry(&now).
				Exec(ctx, c.db)).To(Succeed())
			Expect(now.KeepLonger).To(ConsistOf(retention.Protection{Keep: days(8)}))
			Expect(
				filesOf(ctx, c, &p.Key)[siteFile],
			).To(MatchJSON(unit.Files[siteFile]))
		})

		It("Should change the rule of a channel and keep its calculation", func(
			ctx SpecContext,
		) {
			calc := calculation.Calculation{Expression: "return site.bus_voltage * 2"}
			double := c.createChannel(
				ctx, "double_voltage", telem.Float32T, site, &p.Key, &calc,
			)
			createRule(ctx, new(double.ResourceID()), days(7))
			unit := applied(ctx, &p.Key)
			entryOf := func(file map[string]any) map[string]any {
				GinkgoHelper()
				return MustBeOK(lo.Find(
					channelsOf(file),
					func(e map[string]any) bool { return e["name"] == "double_voltage" },
				))
			}
			expression := func() string {
				GinkgoHelper()
				var stored calculation.Calculation
				Expect(c.Calculation.NewRetrieve().
					Where(calculation.MatchOutputs(double.Key())).
					Entry(&stored).
					Exec(ctx, c.db)).To(Succeed())
				return stored.Expression
			}
			change(unit.Files, channelFile, func(file map[string]any) {
				Expect(file).To(And(
					HaveKey("calculation_version"), HaveKey("retention_version"),
				))
				Expect(entryOf(file)).To(HaveKey("calculation"))
				entryOf(file)["retention"] = rule("60d")
			})
			res := MustSucceed(apply(ctx, unit))
			Expect(res.Lines).To(HaveExactElements(
				HaveField("Type", resource.TypeRetentionRule),
			))
			Expect(kept(ctx, c)).To(HaveKeyWithValue(double.ResourceID(), "60d"))
			Expect(expression()).To(Equal(calc.Expression))

			By("Deleting the rule")
			unit = applied(ctx, &p.Key)
			change(unit.Files, channelFile, func(file map[string]any) {
				delete(entryOf(file), "retention")
				delete(file, "retention_version")
			})
			MustSucceed(apply(ctx, unit))
			Expect(kept(ctx, c)).To(BeEmpty())
			Expect(expression()).To(Equal(calc.Expression))
		})

		It("Should apply the rule of the whole Core only with the global records", func(
			ctx SpecContext,
		) {
			createRule(ctx, nil, days(30))
			record(ctx, bus)
			unit := applied(ctx, nil)
			change(unit.Files, "retention.json", func(file map[string]any) {
				file["keep"] = "7d"
			})
			res := MustSucceed(plan(ctx, unit))
			Expect(linePaths(res)).To(Equal([]string{"retention.json"}))
			Expect(res.Lines[0].Choice).To(BeNil())
			Expect(res.Lines[0].Shortened).To(BeEquivalentTo(1))
			Expect(apply(ctx, unit)).Error().To(needsPick("retention.json"))
			MustSucceed(
				apply(ctx, unit, pick("retention.json", impact.UnitChoiceApply)),
			)
			Expect(kept(ctx, c)).To(Equal(map[resource.ID]string{{}: "7d"}))
			delete(unit.Files, "retention.json")
			unit.Base, unit.Commit = new(unit.Commit), firstCommit
			unit.BaseFiles["retention.json"] = strings.Replace(
				unit.BaseFiles["retention.json"], "30d", "7d", 1,
			)
			MustSucceed(apply(ctx, unit))
			Expect(kept(ctx, c)).To(BeEmpty())
		})

		It("Should make a new project with its rules without a pick", func(
			ctx SpecContext,
		) {
			createRule(ctx, new(p.ResourceID()), days(90))
			createRule(ctx, new(site.ResourceID()), days(30))
			createRule(ctx, new(bus.ResourceID()), days(7))
			next := strings.NewReplacer(
				standFolder, "projects/stand 4", "Stand 3", "Stand 4",
			)
			files := make(map[string]string)
			for at, content := range filesOf(ctx, c, &p.Key) {
				files[next.Replace(at)] = next.Replace(content)
			}
			MustSucceed(apply(ctx, session.Unit{
				Path: "projects/stand 4", Files: files, Commit: firstCommit,
			}))
			Expect(filesOf(ctx, c, projectNamed(ctx, c, "Stand 4"))).To(Equal(files))
		})

		It("Should keep the rules of targets with another name", func(ctx SpecContext) {
			createRule(ctx, new(p.ResourceID()), days(90))
			createRule(ctx, new(site.ResourceID()), days(30))
			createRule(ctx, new(bus.ResourceID()), days(7))
			record(ctx, bus)
			unit := applied(ctx, &p.Key)
			change(unit.Files, standFolder+"/project.json", func(file map[string]any) {
				file["name"] = "Stand 5"
			})
			change(unit.Files, siteFile, func(file map[string]any) {
				file["name"] = "plant"
			})
			change(unit.Files, channelFile, func(file map[string]any) {
				for _, entry := range lo.Filter(channelsOf(file), isBus) {
					entry["name"] = "bus_volts"
				}
			})
			before := kept(ctx, c)
			res := MustSucceed(apply(ctx, unit))
			Expect(linePaths(res)).To(ConsistOf(
				"project.json",
				"channels/site",
				"channels/site/channels.json#bus_volts",
			))
			Expect(kept(ctx, c)).To(Equal(before))
		})

		It("Should take the other changes of a channel whose rule stays", func(
			ctx SpecContext,
		) {
			createRule(ctx, new(bus.ResourceID()), days(7))
			unit := applied(ctx, &p.Key)
			setBusRule(unit.Files, rule("30d"))
			unit.Files[channelFile] = strings.Replace(
				unit.Files[channelFile], "Channel bus_voltage", "Main bus", 1,
			)
			res := MustSucceed(apply(ctx, unit, pick(busRule, impact.UnitChoiceKeep)))
			Expect(linePaths(res)).To(ConsistOf(busEntry, busRule))
			Expect(line(res, busRule).After).To(Equal(line(res, busRule).Before))
			Expect(kept(ctx, c)).To(HaveKeyWithValue(bus.ResourceID(), "7d"))
			Expect(filesOf(ctx, c, &p.Key)[channelFile]).
				To(ContainSubstring("Main bus"))
		})

		It("Should keep the Core as it is for a rule whose folder stays out", func(
			ctx SpecContext,
		) {
			unit := applied(ctx, &p.Key)
			lab := standFolder + "/channels/lab"
			unit.Files[lab+"/channels.json"] = unit.Files[channelFile]
			change(unit.Files, lab+"/channels.json", func(file map[string]any) {
				entry := channelsOf(file)[0]
				entry["name"], file["channels"] = "spare", []any{entry}
			})
			unit.Files[lab+"/folder.json"] = `{"name": "lab"}`
			setRule(unit.Files, lab+"/folder.json", rule("30d"))
			const at = "channels/lab/folder.json:retention"
			out := pick("channels/lab/channels.json#spare", impact.UnitChoiceKeep)
			Expect(plan(ctx, unit, out, pick(at, impact.UnitChoiceApply))).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"folder.json: retention: needs its channel or folder too",
					)),
				))
			res := MustSucceed(apply(ctx, unit, out))
			Expect(line(res, at).Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
			Expect(kept(ctx, c)).To(BeEmpty())
		})

		Context("With a folder that lost its channels in the Core", func() {
			var unit session.Unit
			BeforeEach(func(ctx SpecContext) {
				createRule(ctx, new(site.ResourceID()), days(30))
				unit = applied(ctx, &p.Key)
				c.write(ctx, func(tx gorp.Tx) error {
					w := c.Channel.NewWriter(tx)
					return errors.Join(
						w.Delete(ctx, bus.Key(), false),
						w.Delete(ctx, current.Key(), false),
					)
				})
			})
			channels := []impact.UnitPick{
				pick(busEntry, impact.UnitChoiceApply),
				pick("channels/site/channels.json#bus_current", impact.UnitChoiceApply),
			}

			It("Should change the rule of the folder", func(ctx SpecContext) {
				setSite(unit.Files, rule("60d"))
				res := MustSucceed(apply(ctx, unit, channels...))
				l := line(res, siteRule)
				Expect(l.Change).To(Equal(impact.UnitChangeUpdate))
				Expect(l.Before).To(HaveValue(ContainSubstring(`"30d"`)))
				Expect(kept(ctx, c)).To(Equal(map[resource.ID]string{
					site.ResourceID(): "60d",
				}))
				Expect(
					filesOf(ctx, c, &p.Key)[siteFile],
				).To(MatchJSON(unit.Files[siteFile]))
			})

			It("Should delete the rule of the folder", func(ctx SpecContext) {
				setSite(unit.Files, nil)
				res := MustSucceed(apply(ctx, unit, channels...))
				Expect(line(res, siteRule).Change).To(Equal(impact.UnitChangeDelete))
				Expect(kept(ctx, c)).To(BeEmpty())
			})

			It("Should have no line for an equal rule", func(ctx SpecContext) {
				res := MustSucceed(apply(ctx, unit, channels...))
				Expect(linePaths(res)).ToNot(ContainElement(siteRule))
				Expect(kept(ctx, c)).To(Equal(map[resource.ID]string{
					site.ResourceID(): "30d",
				}))
			})

			It("Should delete the rule with a folder that the files leave out", func(
				ctx SpecContext,
			) {
				delete(unit.Files, siteFile)
				delete(unit.Files, channelFile)
				Expect(linePaths(MustSucceed(apply(ctx, unit)))).
					To(HaveExactElements("channels/site"))
				Expect(kept(ctx, c)).To(BeEmpty())
			})

			It("Should not export the folder", func(ctx SpecContext) {
				Expect(filesOf(ctx, c, &p.Key)).ToNot(HaveKey(siteFile))
			})
		})

		DescribeTable("Should change the rule of an empty folder in its place",
			func(ctx SpecContext, global bool, at string) {
				var (
					owner  *project.Key
					folder group.Group
				)
				if global {
					folder = c.createGroup(ctx, group.Group{
						Name: "lab", Scope: resource.TypeChannel,
					})
				} else {
					owner, folder = &p.Key, createFolder(ctx, "lab", site.ResourceID())
				}
				feed := c.createChannel(
					ctx, "feed_pt", telem.Float32T, folder, owner, nil,
				)
				createRule(ctx, new(folder.ResourceID()), days(30))
				unit := applied(ctx, owner)
				c.write(ctx, func(tx gorp.Tx) error {
					return c.Channel.NewWriter(tx).Delete(ctx, feed.Key(), false)
				})
				file := path.Join(unit.Path, at, "folder.json")
				setRule(unit.Files, file, rule("60d"))
				res := MustSucceed(apply(
					ctx,
					unit,
					pick(at+"/channels.json#feed_pt", impact.UnitChoiceApply),
				))
				Expect(line(res, at+"/folder.json:retention").Change).
					To(Equal(impact.UnitChangeUpdate))
				Expect(kept(ctx, c)).To(Equal(map[resource.ID]string{
					folder.ResourceID(): "60d",
				}))
			},
			Entry("in a folder with channels", false, "channels/site/lab"),
			Entry("of the global records", true, "channels/lab"),
		)

		It("Should ignore the rule of an empty folder in another project", func(
			ctx SpecContext,
		) {
			other := c.createProject(ctx, "Stand 4")
			same := createFolder(ctx, "site", other.ResourceID())
			createRule(ctx, new(same.ResourceID()), days(90))
			unit := applied(ctx, &p.Key)
			setSite(unit.Files, rule("60d"))
			Expect(line(MustSucceed(apply(ctx, unit)), siteRule).Change).
				To(Equal(impact.UnitChangeCreate))
			Expect(kept(ctx, c)).To(Equal(map[resource.ID]string{
				same.ResourceID(): "90d", site.ResourceID(): "60d",
			}))
		})

		It("Should change the rule of a folder beside an empty one", func(
			ctx SpecContext,
		) {
			// Both names are one path on a disk that ignores case.
			empty := createFolder(ctx, "Pumps", p.ResourceID())
			createRule(ctx, new(empty.ResourceID()), days(90))
			pumps := createFolder(ctx, "pumps", p.ResourceID())
			c.createChannel(ctx, "feed_pt", telem.Float32T, pumps, &p.Key, nil)
			createRule(ctx, new(pumps.ResourceID()), days(30))
			unit := applied(ctx, &p.Key)
			const at = "channels/pumps/folder.json"
			setRule(unit.Files, standFolder+"/"+at, rule("60d"))
			res := MustSucceed(apply(ctx, unit))
			Expect(linePaths(res)).To(HaveExactElements(at + ":retention"))
			Expect(kept(ctx, c)).To(Equal(map[resource.ID]string{
				empty.ResourceID(): "90d", pumps.ResourceID(): "60d",
			}))
		})

		It("Should refuse a pick for a rule that no tree has", func(ctx SpecContext) {
			unit := applied(ctx, &p.Key)
			Expect(plan(ctx, unit, pick(busRule, impact.UnitChoiceKeep))).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(`no file is at "`+busRule+`"`)),
				))
		})

		It("Should delete a label with its last use in a rule", func(ctx SpecContext) {
			createRule(ctx, nil, days(30), retention.Protection{Label: &acceptance.Key})
			unit := applied(ctx, nil)
			delete(unit.Files, "labels/acceptance.json")
			change(unit.Files, "retention.json", func(file map[string]any) {
				file["keep_longer"] = []any{}
			})
			res := MustSucceed(apply(ctx, unit))
			Expect(linePaths(res)).
				To(ConsistOf("retention.json", "labels/acceptance.json"))
			Expect(res.Holders.Entries).To(BeEmpty())
		})

		It("Should not make a rule wait again for another order of its entries", func(
			ctx SpecContext,
		) {
			stored := createRule(
				ctx,
				new(site.ResourceID()),
				days(30),
				retention.Protection{Label: &acceptance.Key},
				retention.Protection{Keep: days(60)},
			)
			record(ctx, bus)
			// The rule started long ago.
			started := telem.Now().Add(-10 * telem.Day)
			c.write(ctx, func(tx gorp.Tx) error {
				_, err := c.Retention.NewWriter(tx).SetCoverage(ctx, retention.Coverage{
					Rule: stored.Key, Starts: started,
				})
				return err
			})
			before := MustSucceed(c.Retention.Coverage(ctx, c.db, stored.Key))
			unit := applied(ctx, &p.Key)
			setSite(unit.Files, rule(
				"30d",
				map[string]any{"keep": "60d"},
				map[string]any{"label": "Acceptance", "keep": "forever"},
			))
			res := MustSucceed(apply(ctx, unit))
			Expect(line(res, siteRule).Shortened).To(BeZero())
			Expect(c.Retention.Coverage(ctx, c.db, stored.Key)).To(Equal(before))
		})

		It("Should tell a rule from a channel with the name of its field", func(
			ctx SpecContext,
		) {
			c.createChannel(ctx, "retention", telem.Float32T, site, &p.Key, nil)
			unit := applied(ctx, &p.Key)
			setBusRule(unit.Files, rule("30d"))
			unit.Files[channelFile] = strings.Replace(
				unit.Files[channelFile], "Channel retention", "A pump", 1,
			)
			Expect(linePaths(MustSucceed(apply(ctx, unit)))).To(ConsistOf(
				busRule, "channels/site/channels.json#retention",
			))
		})

		It("Should name a rule whose label the files delete", func(ctx SpecContext) {
			createRule(ctx, nil, days(30), retention.Protection{Label: &acceptance.Key})
			unit := applied(ctx, nil)
			delete(unit.Files, "labels/acceptance.json")
			Expect(plan(ctx, unit)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("retention.json: keep_longer.0.label")),
			))
		})

		It("Should fail when a rule changed after the plan", func(ctx SpecContext) {
			stored := createRule(ctx, new(site.ResourceID()), days(30))
			unit := applied(ctx, &p.Key)
			setSite(unit.Files, rule("60d"))
			seen := MustSucceed(plan(ctx, unit))
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Retention.NewWriter(tx).Apply(ctx, stored.Key,
					retention.NewSetAction(retention.SetPayload{
						Path: []string{"keep"}, Value: *days(40),
					}),
				)
			})
			Expect(applyWith(ctx, c, unit, session.UnitOptions{
				Token: seen.Token, Allows: all,
			})).Error().To(MatchError(impact.PlanChangedError{Plan: seen.Holders}))
			Expect(kept(ctx, c)).To(HaveKeyWithValue(site.ResourceID(), "40d"))
		})
	})

	Describe("The right to delete samples", func() {
		var unit session.Unit
		BeforeEach(func(ctx SpecContext) {
			createRule(ctx, new(site.ResourceID()), days(30))
			unit = applied(ctx, &p.Key)
		})
		// refusing allows all but the delete of every sample, which the rule of a
		// folder needs.
		refusing := session.UnitOptions{
			Allows: func(action access.Action, id resource.ID) bool {
				return action != access.ActionDelete ||
					id != resource.ID{Type: resource.TypeFramer}
			},
		}
		DescribeTable("Should refuse a subject without it",
			func(ctx SpecContext, to map[string]any) {
				setSite(unit.Files, to)
				Expect(applyWith(ctx, c, unit, refusing)).Error().To(SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(standFolder)),
					// A path error would reach a client as a refusal of a value.
					WithTransform(func(err error) bool {
						_, ok := errors.AsType[validate.PathError](err)
						return ok
					}, BeFalse()),
				))
				Expect(kept(ctx, c)).To(HaveKeyWithValue(site.ResourceID(), "30d"))
				MustSucceed(plan(ctx, unit))
			},
			Entry("to change a rule", rule("60d")),
			Entry("to delete a rule", nil),
		)

		It("Should refuse a subject that cannot read a rule", func(ctx SpecContext) {
			var rules []retention.Rule
			Expect(c.Retention.NewRetrieve().Entries(&rules).Exec(ctx, c.db)).
				To(Succeed())
			Expect(rules).To(HaveLen(1))
			id := retention.ResourceID(rules[0].Key)
			opts := session.UnitOptions{
				Allows:      all,
				Retrievable: func(of resource.ID) bool { return of != id },
			}
			Expect(applyWith(ctx, c, unit, opts)).Error().
				To(MatchError(resource.DeniedError{ID: id, Refused: id}))
			// The caller of an export checks each record that it returns.
			Expect(MustSucceed(c.applier().Export(
				ctx, c.db, session.Units{Projects: []project.Key{p.Key}}, nil,
			))).To(ContainElement(HaveField("Records", ContainElement(id))))
		})

		It("Should not need it for a rule that stays", func(ctx SpecContext) {
			unit.Files[channelFile] = strings.Replace(
				unit.Files[channelFile], "Channel bus_voltage", "Main bus", 1,
			)
			MustSucceed(applyWith(ctx, c, unit, refusing))
			unit.Base, unit.Commit = new(unit.Commit), firstCommit
			unit.BaseFiles = maps.Clone(unit.Files)
			setSite(unit.Files, rule("60d"))
			opts := refusing
			opts.Picks = []impact.UnitPick{pick(siteRule, impact.UnitChoiceKeep)}
			MustSucceed(applyWith(ctx, c, unit, opts))
			Expect(kept(ctx, c)).To(HaveKeyWithValue(site.ResourceID(), "30d"))
		})
	})

	Describe("A shorter time for recorded data", func() {
		It("Should apply a longer time without a pick", func(ctx SpecContext) {
			createRule(ctx, new(site.ResourceID()), days(30))
			record(ctx, bus)
			unit := applied(ctx, &p.Key)
			setSite(unit.Files, rule("60d"))
			res := MustSucceed(apply(ctx, unit))
			Expect(line(res, siteRule).Shortened).To(BeZero())
			Expect(kept(ctx, c)).To(HaveKeyWithValue(site.ResourceID(), "60d"))
		})

		It("Should ask for a pick for a new rule and for a shorter one", func(
			ctx SpecContext,
		) {
			record(ctx, bus)
			record(ctx, current)
			unit := applied(ctx, &p.Key)
			setSite(unit.Files, rule("30d"))
			res := MustSucceed(plan(ctx, unit))
			Expect(line(res, siteRule).Shortened).To(BeEquivalentTo(2))
			Expect(line(res, siteRule).Choice).To(BeNil())
			Expect(apply(ctx, unit)).Error().To(needsPick(siteRule))
			Expect(kept(ctx, c)).To(BeEmpty())
			chosen := pick(siteRule, impact.UnitChoiceApply)
			res = MustSucceed(plan(ctx, unit, chosen))
			Expect(line(res, siteRule).Choice).
				To(HaveValue(Equal(impact.UnitChoiceApply)))
			MustSucceed(applyWith(ctx, c, unit, session.UnitOptions{
				Picks:  []impact.UnitPick{chosen},
				Token:  res.Token,
				Allows: all,
			}))
			unit.Base, unit.Commit = new(unit.Commit), firstCommit
			unit.BaseFiles = maps.Clone(unit.Files)
			setSite(unit.Files, rule("7d"))
			Expect(apply(ctx, unit)).Error().To(needsPick(siteRule))
		})

		It("Should not count a channel with no data or with a rule of its own", func(
			ctx SpecContext,
		) {
			createRule(ctx, new(bus.ResourceID()), days(7))
			record(ctx, bus)
			unit := applied(ctx, &p.Key)
			setSite(unit.Files, rule("30d"))
			Expect(line(MustSucceed(apply(ctx, unit)), siteRule).Shortened).
				To(BeZero())
		})

		It("Should test what the picked lines do together", func(ctx SpecContext) {
			createRule(ctx, new(bus.ResourceID()), days(90))
			createRule(ctx, new(site.ResourceID()), days(30))
			record(ctx, bus)
			unit := applied(ctx, &p.Key)
			setBusRule(unit.Files, nil)
			setSite(unit.Files, rule("180d"))
			res := MustSucceed(plan(ctx, unit))
			for _, at := range []string{busRule, siteRule} {
				Expect(line(res, at).Shortened).To(BeZero())
				Expect(line(res, at).Choice).
					To(HaveValue(Equal(impact.UnitChoiceApply)))
			}
			stays := pick(siteRule, impact.UnitChoiceKeep)
			res = MustSucceed(plan(ctx, unit, stays))
			Expect(line(res, busRule).Shortened).To(BeEquivalentTo(1))
			Expect(line(res, busRule).Choice).To(BeNil())
			Expect(apply(ctx, unit, stays)).Error().To(needsPick(busRule))
			Expect(kept(ctx, c)).To(Equal(map[resource.ID]string{
				bus.ResourceID(): "90d", site.ResourceID(): "30d",
			}))
			MustSucceed(apply(
				ctx, unit, stays, pick(busRule, impact.UnitChoiceApply),
			))
			Expect(kept(ctx, c)).To(Equal(map[resource.ID]string{
				site.ResourceID(): "30d",
			}))
		})

		It("Should ask for the line of a channel that moves under a rule", func(
			ctx SpecContext,
		) {
			lab := createFolder(ctx, "lab", p.ResourceID())
			c.createChannel(ctx, "spare", telem.Float32T, lab, &p.Key, nil)
			createRule(ctx, new(lab.ResourceID()), days(7))
			record(ctx, bus)
			unit := applied(ctx, &p.Key)
			moveBus(unit.Files, standFolder+"/channels/lab/channels.json")
			from, at := busEntry, "channels/lab/channels.json#bus_voltage"
			res := MustSucceed(plan(ctx, unit, impact.UnitPick{Path: at, From: &from}))
			Expect(line(res, at).Change).To(Equal(impact.UnitChangeRename))
			Expect(line(res, at).Shortened).To(BeEquivalentTo(1))
			Expect(line(res, at).Choice).To(BeNil())
			Expect(apply(ctx, unit, impact.UnitPick{Path: at, From: &from})).Error().
				To(needsPick(at))
			MustSucceed(apply(ctx, unit, impact.UnitPick{
				Path: at, From: &from, Choice: new(impact.UnitChoiceApply),
			}))
		})

		It("Should ask for the line of a folder that moves under a rule", func(
			ctx SpecContext,
		) {
			lab := createFolder(ctx, "lab", p.ResourceID())
			c.createChannel(ctx, "spare", telem.Float32T, lab, &p.Key, nil)
			createRule(ctx, new(lab.ResourceID()), days(7))
			record(ctx, bus)
			unit := applied(ctx, &p.Key)
			files := make(map[string]string)
			for at, text := range unit.Files {
				files[strings.Replace(at, "channels/site/", "channels/lab/site/", 1)] = text
			}
			unit.Files = files
			const at = "channels/lab/site"
			res := MustSucceed(plan(ctx, unit))
			Expect(linePaths(res)).To(Equal([]string{at}))
			Expect(res.Lines[0].Shortened).To(BeEquivalentTo(1))
			Expect(res.Lines[0].Choice).To(BeNil())
			Expect(apply(ctx, unit)).Error().To(needsPick(at))
			MustSucceed(apply(ctx, unit, pick(at, impact.UnitChoiceApply)))
		})
	})

	Describe("The line that shortens the time", func() {
		// shortened returns the paths of the lines of the plan that shorten a time.
		shortened := func(
			ctx SpecContext, unit session.Unit, picks ...impact.UnitPick,
		) []string {
			GinkgoHelper()
			res := MustSucceed(plan(ctx, unit, picks...))
			return lo.FilterMap(
				res.Lines,
				func(l impact.UnitLine, _ int) (string, bool) {
					return l.Path, l.Shortened > 0
				},
			)
		}
		BeforeEach(func(ctx SpecContext) { record(ctx, bus) })

		It("Should be the delete of a rule that kept data longer", func(
			ctx SpecContext,
		) {
			createRule(ctx, new(bus.ResourceID()), days(365))
			createRule(ctx, new(site.ResourceID()), days(30))
			unit := applied(ctx, &p.Key)
			setBusRule(unit.Files, nil)
			setSite(unit.Files, rule("180d"))
			Expect(shortened(ctx, unit)).To(Equal([]string{busRule}))
		})

		It("Should not be a folder that only gets another name", func(
			ctx SpecContext,
		) {
			createRule(ctx, new(site.ResourceID()), days(30))
			unit := applied(ctx, &p.Key)
			files := make(map[string]string)
			for at, text := range unit.Files {
				files[strings.Replace(at, "/site/", "/plant/", 1)] = text
			}
			unit.Files = files
			at := standFolder + "/channels/plant/folder.json"
			setRule(files, at, rule("7d"))
			change(files, at, func(file map[string]any) { file["name"] = "plant" })
			Expect(shortened(ctx, unit)).
				To(Equal([]string{"channels/plant/folder.json:retention"}))
		})

		It("Should not be the rule that a channel moves away from", func(
			ctx SpecContext,
		) {
			lab := createFolder(ctx, "lab", p.ResourceID())
			c.createChannel(ctx, "spare", telem.Float32T, lab, &p.Key, nil)
			createRule(ctx, new(site.ResourceID()), days(30))
			createRule(ctx, new(lab.ResourceID()), days(20))
			unit := applied(ctx, &p.Key)
			moveBus(unit.Files, standFolder+"/channels/lab/channels.json")
			setSite(unit.Files, rule("7d"))
			from, at := busEntry, "channels/lab/channels.json#bus_voltage"
			Expect(shortened(ctx, unit, impact.UnitPick{Path: at, From: &from})).
				To(Equal([]string{at}))
		})

		It("Should be a channel and the shorter rule that it moves under", func(
			ctx SpecContext,
		) {
			lab := createFolder(ctx, "lab", p.ResourceID())
			c.createChannel(ctx, "spare", telem.Float32T, lab, &p.Key, nil)
			createRule(ctx, new(lab.ResourceID()), days(30))
			unit := applied(ctx, &p.Key)
			moveBus(unit.Files, standFolder+"/channels/lab/channels.json")
			setRule(unit.Files, standFolder+"/channels/lab/folder.json", rule("7d"))
			from, at := busEntry, "channels/lab/channels.json#bus_voltage"
			Expect(shortened(ctx, unit, impact.UnitPick{Path: at, From: &from})).
				To(Equal([]string{at, "channels/lab/folder.json:retention"}))
		})

		It("Should count no channel that the apply deletes", func(ctx SpecContext) {
			unit := applied(ctx, &p.Key)
			setSite(unit.Files, rule("7d"))
			change(unit.Files, channelFile, func(file map[string]any) {
				file["channels"] = lo.Reject(channelsOf(file), isBus)
			})
			Expect(shortened(ctx, unit, pick(busEntry, impact.UnitChoiceApply))).
				To(BeEmpty())
			Expect(shortened(ctx, unit, pick(busEntry, impact.UnitChoiceKeep))).
				To(Equal([]string{siteRule}))
		})
	})

	Describe("Copy", func() {
		copyTo := func(
			ctx SpecContext,
			on core,
			files map[string]string,
			allows func(access.Action, resource.ID) bool,
		) session.Copy {
			GinkgoHelper()
			copier := copierOf(on)
			read := MustSucceed(copier.ReadProject(ctx, files, nil))
			var out session.Copy
			Expect(on.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
				out, err = copier.CreateProject(ctx, tx, read, session.CopyOptions{
					RenameIfTaken: true, Allows: allows,
				})
				return err
			})).To(Succeed())
			return out
		}
		var files map[string]string
		BeforeEach(func(ctx SpecContext) {
			createRule(ctx, nil, days(365))
			createRule(ctx, new(p.ResourceID()), days(90))
			createRule(ctx, new(site.ResourceID()), days(30), retention.Protection{
				Label: &acceptance.Key,
			})
			createRule(ctx, new(bus.ResourceID()), days(7))
			exported, _ := MustSucceed2(copierOf(c).Export(ctx, c.db, p.Key, nil))
			files = contents(exported)
		})

		It("Should make the rules of the project, its folders, and its channels", func(
			ctx SpecContext,
		) {
			Expect(files).ToNot(HaveKey("retention.json"))
			made := copyTo(ctx, c, files, all)
			Expect(made.LeftOut).To(BeEmpty())
			rules := kept(ctx, c)
			Expect(rules).To(HaveLen(7))
			Expect(rules).To(HaveKeyWithValue(made.Project.ResourceID(), "90d"))
		})

		It("Should leave out a rule whose label is not there", func(ctx SpecContext) {
			next := openCore(ctx)
			made := copyTo(ctx, next, files, all)
			Expect(made.LeftOut).To(ConsistOf(session.LeftOut{
				File:   siteFile,
				Path:   []string{"retention"},
				Reason: "It names a label that this Core does not have.",
			}))
			Expect(kept(ctx, next)).To(HaveLen(2))
		})

		It("Should leave out the rules that the subject has no right to make", func(
			ctx SpecContext,
		) {
			made := copyTo(ctx, c, files, func(access.Action, resource.ID) bool {
				return false
			})
			Expect(made.LeftOut).To(HaveLen(3))
			Expect(made.LeftOut).To(ContainElement(session.LeftOut{
				File:   standFolder + "/project.json",
				Path:   []string{"retention"},
				Reason: "You cannot delete the samples of its channels.",
			}))
			Expect(made.LeftOut).To(ContainElement(SatisfyAll(
				HaveField("File", channelFile),
				HaveField(
					"Path",
					HaveExactElements("channels", Not(BeEmpty()), "retention"),
				),
			)))
			Expect(kept(ctx, c)).To(HaveLen(4))
		})

		It("Should leave out the rule of the whole Core", func(ctx SpecContext) {
			files["retention.json"] = filesOf(ctx, c, nil)["retention.json"]
			next := openCore(ctx)
			made := copyTo(ctx, next, files, all)
			Expect(made.LeftOut).To(ContainElement(session.LeftOut{
				File: "retention.json", Reason: "It is the rule of the whole Core.",
			}))
			Expect(kept(ctx, next)).ToNot(HaveKey(resource.ID{}))
		})
	})
})
