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
	"cmp"
	"context"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	lineplotversions "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	symbolv5 "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions/v5"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/notation"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// applyTree applies the tree in the folder dir, whose project and values of the secrets
// a person makes first. It returns the units of the tree.
func (c core) applyTree(ctx SpecContext, dir string) []session.Unit {
	GinkgoHelper()
	c.createSecret(ctx, "PLC password", "hunter2")
	c.createSecret(ctx, "pagerduty alert routing key", "0123456789abcdef")
	stand := c.createProject(ctx, "Stand 3")
	units := []session.Unit{
		{Files: map[string]string{}, Commit: firstCommit},
		{
			Path: standFolder, Project: &stand.Key,
			Files: map[string]string{}, Commit: firstCommit,
		},
	}
	// Only one rack takes an Arc, so the apply picks that one by itself.
	racks := make([][]impact.UnitPick, len(units))
	for at, content := range LoadBundle(dir) {
		i := 0
		rest, inStand := strings.CutPrefix(at, standFolder+"/")
		if inStand {
			i = 1
		}
		units[i].Files[at] = string(content)
		top, _, _ := strings.Cut(rest, "/")
		if path.Ext(at) == ".json" && slices.Contains(
			[]string{"certificates", "secrets", "tasks"}, top,
		) {
			racks[i] = append(racks[i], impact.UnitPick{
				Path: rest, Rack: new(embeddedRack),
			})
		}
	}
	applier := c.applier()
	for i, unit := range units {
		read := MustSucceed(applier.Read(ctx, unit))
		c.write(ctx, func(tx gorp.Tx) error {
			res, err := applier.Apply(
				ctx, tx, read, session.UnitOptions{
					Picks:  racks[i],
					Allows: func(access.Action, resource.ID) bool { return true },
				},
			)
			if err != nil {
				return err
			}
			Expect(res.Lines).ToNot(BeEmpty())
			return nil
		})
	}
	return units
}

var _ = Describe("Files of an older version", func() {
	var (
		c       core
		applier *session.Applier
	)
	BeforeEach(func(ctx SpecContext) {
		c = openCore(ctx)
		applier = c.applier()
	})
	createChannel := func(
		ctx SpecContext, name string, owner *project.Key,
	) channel.Key {
		GinkgoHelper()
		ch := channel.Channel{
			Name: name, DataType: telem.Uint8T, Virtual: true, Project: owner,
		}
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Channel.NewWriter(tx).Create(ctx, &ch)
		})
		return ch.Key()
	}
	plan := func(
		ctx SpecContext, unit session.Unit, opts session.UnitOptions,
	) (session.UnitResult, error) {
		read, err := applier.Read(ctx, unit)
		if err != nil {
			return session.UnitResult{}, err
		}
		tx := c.db.OpenTx()
		defer func() { Expect(tx.Close()).To(Succeed()) }()
		return applier.Plan(ctx, tx, read, opts)
	}
	apply := func(
		ctx SpecContext, unit session.Unit, picks ...impact.UnitPick,
	) session.UnitResult {
		GinkgoHelper()
		read := MustSucceed(applier.Read(ctx, unit))
		var res session.UnitResult
		c.write(ctx, func(tx gorp.Tx) (err error) {
			res, err = applier.Apply(ctx, tx, read, session.UnitOptions{Picks: picks})
			return err
		})
		return res
	}
	// unitOf returns the unit of p with files, by their path in the folder of p.
	unitOf := func(p project.Project, files map[string]string) session.Unit {
		GinkgoHelper()
		all := map[string]string{
			standFolder + "/project.json": `{"version":4,"type":"project",` +
				`"name":"Stand 3"}`,
		}
		for at, text := range files {
			all[standFolder+"/"+at] = text
		}
		return session.Unit{
			Path: standFolder, Project: &p.Key, Files: all, Commit: firstCommit,
		}
	}

	// Each folder is a tree that an export wrote. Once a stable release wrote a format,
	// its folder must stay as it is, and a release with a new format adds a folder.
	DescribeTable("Should apply a tree that a release wrote", func(
		ctx SpecContext, dir string,
	) {
		for _, unit := range c.applyTree(ctx, dir) {
			Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).
				To(BeEmpty())
		}
	},
		Entry("the first format", "testdata/format_1"),
	)

	Context("in a release with one more format of a line plot", func() {
		const red = `{"type":"fixed","value":"#ff0000"}`
		BeforeEach(func() {
			registry := imex.NewService()
			for _, ie := range []imex.ImportExporter{
				c.Label, c.Color, c.Enumeration, c.Scale, c.Text, c.ICD,
				c.RBAC.Role, c.RBAC.Policy, c.Secret, c.Certificate, c.Schematic,
				c.Schematic.Symbol, c.Log, c.Table, c.Video, c.Panel, c.Arc,
				c.Channel, c.Calculation, c.Retention,
				nextPlots{c.LinePlot},
			} {
				Expect(registry.RegisterImportExporter(ie)).To(Succeed())
			}
			Expect(registry.RegisterExporter(c.Task)).To(Succeed())
			c.ImEx = registry
			applier = c.applier()
		})

		It("Should give a record the newest form of its file", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			unit := unitOf(p, map[string]string{
				"lineplots/pressure.json": `{"version":11,"type":"lineplot",` +
					`"name":"Pressure","rules":[{"key":"limit","label":"Limit",` +
					`"axis":"y1","position":4,"color":` + red + `}]}`,
			})
			apply(ctx, unit)
			var l lineplot.LinePlot
			Expect(c.LinePlot.NewRetrieve().Entry(&l).Exec(ctx, c.db)).To(Succeed())
			Expect(l.Rules).To(HaveExactElements(SatisfyAll(
				HaveField("Key", "limit"),
				HaveField("Label", "Limit"),
				HaveField("Units", "psi"),
			)))
			Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).
				To(BeEmpty())
			files, _ := MustSucceed2(applier.Export(ctx, c.db, session.Units{
				Projects: []project.Key{p.Key},
			}, nil))
			Expect(applier.Compare(ctx, c.db, files, standFolder, unit.Files)).
				To(SatisfyAll(HaveLen(2), HaveEach(HaveField("Equal", BeTrue()))))
		})

		It("Should not take a key that the lift makes for a change", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			unit := unitOf(p, map[string]string{
				"lineplots/pressure.json": `{"version":11,"type":"lineplot",` +
					`"name":"Pressure","rules":[{"axis":"y1","position":4,"color":` +
					red + `}]}`,
			})
			apply(ctx, unit)
			var l lineplot.LinePlot
			Expect(c.LinePlot.NewRetrieve().Entry(&l).Exec(ctx, c.db)).To(Succeed())
			Expect(l.Rules).To(HaveExactElements(HaveField("Key", Not(BeEmpty()))))
			Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).
				To(BeEmpty())
		})
	})

	It("Should not take a default that the file leaves out for a change", func(
		ctx SpecContext,
	) {
		p := c.createProject(ctx, "Stand 3")
		plot := `{"version":11,"type":"lineplot","name":"Pressure"}`
		unit := unitOf(p, map[string]string{"lineplots/pressure.json": plot})
		apply(ctx, unit)
		files := texts(c.files(ctx, p.ResourceID(), nil, resource.TypeLineplot))
		text := files[standFolder+"/lineplots/pressure.json"]
		Expect(text).To(MatchRegexp(`"tick_spacing":75`))
		text = regexp.MustCompile(`"tick_spacing":75,?`).ReplaceAllString(text, "")
		text = strings.ReplaceAll(text, ",}", "}")
		for _, unit := range []session.Unit{
			unit, unitOf(p, map[string]string{"lineplots/pressure.json": text}),
		} {
			Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).
				To(BeEmpty())
		}
	})

	It("Should find the built-in text style of a default that a person renamed", func(
		ctx SpecContext,
	) {
		builtin := MustBeOK(lo.Find(text.Builtins(), func(s text.Style) bool {
			return s.Name == "Label"
		}))
		p := c.createProject(ctx, "Stand 3")
		unit := unitOf(p, map[string]string{
			"logs/events.json": `{"version":6,"type":"log","name":"Events"}`,
		})
		rename := func(name string) {
			GinkgoHelper()
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Text.NewWriter(tx).Apply(ctx, builtin.Key, text.NewSetAction(
					text.SetPayload{Path: []string{"name"}, Value: name},
				))
			})
		}
		rename("Body")
		apply(ctx, unit)
		var l log.Log
		Expect(c.Log.NewRetrieve().Entry(&l).Exec(ctx, c.db)).To(Succeed())
		Expect(l.TextStyle.Variant).To(Equal(text.NamedRef{Key: builtin.Key}))
		rename("Small print")
		Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).To(BeEmpty())
	})

	It("Should create a text style of the tree and link the records to it", func(
		ctx SpecContext,
	) {
		p := c.createProject(ctx, "Stand 3")
		unit := unitOf(p, map[string]string{
			"logs/events.json": `{"version":6,"type":"log","name":"Events",
				"text_style":{"type":"named","key":"Banner"}}`,
			"text-styles/banner.json": `{"version":0,"type":"text_style",
				"name":"Banner","size":24,"weight":700}`,
		})
		apply(ctx, unit)
		var (
			s text.Style
			l log.Log
		)
		Expect(c.Text.NewRetrieve().
			Where(text.MatchNames("Banner")).
			Entry(&s).
			Exec(ctx, c.db)).To(Succeed())
		Expect(s).To(SatisfyAll(
			HaveField("Size", BeEquivalentTo(24)),
			HaveField("Project", HaveValue(Equal(p.Key))),
		))
		Expect(c.Log.NewRetrieve().Entry(&l).Exec(ctx, c.db)).To(Succeed())
		Expect(l.TextStyle.Variant).To(Equal(text.NamedRef{Key: s.Key}))
		Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).To(BeEmpty())
	})

	It("Should refuse a link to a text style that no file holds", func(
		ctx SpecContext,
	) {
		p := c.createProject(ctx, "Stand 3")
		Expect(plan(ctx, unitOf(p, map[string]string{
			"logs/events.json": `{"version":6,"type":"log","name":"Events",
				"text_style":{"type":"named","key":"Banner"}}`,
		}), session.UnitOptions{})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("logs/events.json")),
			MatchError(ContainSubstring(`no text_style is at "Banner"`)),
		))
	})

	It("Should keep an edit in the Core of a file that leaves out a text style", func(
		ctx SpecContext,
	) {
		p := c.createProject(ctx, "Stand 3")
		const file = "lineplots/pressure.json"
		unit := unitOf(p, map[string]string{
			file: `{"version":11,"type":"lineplot","name":"Pressure"}`,
		})
		apply(ctx, unit)
		var l lineplot.LinePlot
		Expect(c.LinePlot.NewRetrieve().Entry(&l).Exec(ctx, c.db)).To(Succeed())
		c.write(ctx, func(tx gorp.Tx) error {
			_, err := c.LinePlot.NewWriter(tx).Apply(
				ctx, l.Key, lineplot.NewSetTitleVisibleAction(
					lineplot.SetTitleVisiblePayload{Visible: true},
				),
			)
			return err
		})
		unit.Base, unit.BaseFiles = new(firstCommit), unit.Files
		Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).
			To(ConsistOf(SatisfyAll(
				HaveField("Path", file),
				HaveField("Side", impact.UnitSideCore),
				HaveField("Choice", HaveValue(Equal(impact.UnitChoiceKeep))),
			)))
	})

	It("Should not take a text style that the subject cannot read for a change", func(
		ctx SpecContext,
	) {
		p := c.createProject(ctx, "Stand 3")
		unit := unitOf(p, map[string]string{
			"logs/events.json": `{"version":6,"type":"log","name":"Events"}`,
		})
		apply(ctx, unit)
		Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{
			Retrievable: func(id resource.ID) bool {
				return id.Type != resource.TypeTextStyle
			},
		})).Lines).To(BeEmpty())
	})

	It("Should keep a link that the file leaves out", func(ctx SpecContext) {
		p := c.createProject(ctx, "Stand 3")
		red := c.createColor(ctx, "Alarm red", nil, nil)
		events := defaults.Fill(log.Log{Name: "Events", Project: &p.Key})
		events.Channels = []log.ChannelEntry{defaults.Fill(log.ChannelEntry{
			Channel:  createChannel(ctx, "pressure", &p.Key),
			Notation: notation.NotationStandard,
			Color:    &color.Ref{Variant: color.NamedRef{Key: red.Key}},
		})}
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Log.NewWriter(tx).Create(ctx, &events)
		})
		readable := func(id resource.ID) bool { return id.Type != resource.TypeColor }
		text := texts(
			c.files(ctx, p.ResourceID(), readable, resource.TypeLog),
		)[standFolder+"/logs/events.json"]
		Expect(text).To(ContainSubstring("pressure"))
		Expect(text).ToNot(ContainSubstring("Alarm red"))
		unit := unitOf(p, map[string]string{"logs/events.json": text})
		Expect(MustSucceed(plan(
			ctx, unit, session.UnitOptions{Retrievable: readable},
		)).Lines).To(BeEmpty())
	})

	DescribeTable("Should refuse", func(ctx SpecContext, at, text, message string) {
		p := c.createProject(ctx, "Stand 3")
		Expect(plan(
			ctx, unitOf(p, map[string]string{at: text}), session.UnitOptions{},
		)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(standFolder+"/"+at+": "+message)),
		))
	},
		Entry("a misspelled field", "logs/events.json",
			`{"version":6,"type":"log","name":"Events","chanels":["pressure"]}`,
			"chanels: a file of type log has no such field"),
		Entry("a misspelled field in a list", "lineplots/pressure.json",
			`{"version":11,"type":"lineplot","name":"Pressure","rules":[`+
				`{"axis":"y1","position":4},{"axis":"y1","positions":4}]}`,
			"rules.1.positions: a file of type lineplot has no such field"),
		Entry("a field of another kind of the same entry", "schematics/overview.json",
			`{"version":14,"type":"schematic","name":"Overview","nodes":[`+
				`{"key":"box","config":{"variant":"box","channel":"pressure"}}]}`,
			"nodes.0.config.channel: a file of type schematic has no such field"),
		Entry("a newer version", "logs/events.json",
			`{"version":99,"type":"log","name":"Events"}`,
			`version: this Core supports "log" up to version 6, `+
				"and the file has version 99"),
		Entry("a field of another type", "logs/events.json",
			`{"version":6,"type":"log","name":"Events","channels":"pressure"}`,
			`decode envelope body: failed to decode v6.Log: field "channels"`),
		Entry("a newer project file", "project.json",
			`{"version":99,"type":"project","name":"Stand 3"}`,
			`version: this Core supports "project" up to version 4, `+
				"and the file has version 99"),
	)

	// The files of a release from before trees, as that release exported them.
	Context("from before trees", func() {
		// The channel keys of the files are of another Core.
		DescribeTable("Should apply the file, and export it as a file of today", func(
			ctx SpecContext, typ resource.Type, at, fixture string,
		) {
			text := string(MustSucceed(fs.ReadFile(os.DirFS("../.."), fixture)))
			unit := session.Unit{
				Files: map[string]string{at: text}, Commit: firstCommit,
			}
			rest, inStand := strings.CutPrefix(at, standFolder+"/")
			var owner resource.ID
			if inStand {
				p := c.createProject(ctx, "Stand 3")
				owner = p.ResourceID()
				unit = unitOf(p, map[string]string{rest: text})
			}
			var picks []impact.UnitPick
			if typ == resource.TypeTask {
				picks = append(picks, impact.UnitPick{
					Path: rest, Rack: new(embeddedRack),
				})
			}
			Expect(apply(ctx, unit, picks...).Lines).To(HaveExactElements(
				HaveField("Change", impact.UnitChangeCreate),
			))
			stored := texts(c.files(ctx, owner, nil, typ))
			Expect(stored).To(HaveLen(1))
			if inStand {
				own := standFolder + "/project.json"
				stored[own] = unit.Files[own]
			}
			again := unit
			again.Files = stored
			Expect(MustSucceed(plan(ctx, again, session.UnitOptions{})).Lines).
				To(BeEmpty())
			// The file is as the last apply read it, so the record stays as it is.
			unit.Base, unit.BaseFiles = new(firstCommit), unit.Files
			Expect(apply(ctx, unit).Lines).To(HaveExactElements(SatisfyAll(
				HaveField("Side", impact.UnitSideCore),
				HaveField("Choice", HaveValue(Equal(impact.UnitChoiceKeep))),
			)))
			Expect(MustSucceed(plan(ctx, again, session.UnitOptions{})).Lines).
				To(BeEmpty())
		},
			Entry("a symbol", resource.TypeSchematicSymbol, "symbols/two states.json",
				"schematic/symbol/versions/testdata/import_v3.json"),
			Entry("a line plot", resource.TypeLineplot,
				standFolder+"/lineplots/zeros.json",
				"lineplot/versions/testdata/import_v8_zeros.json"),
			Entry("a log", resource.TypeLog, standFolder+"/logs/events.json",
				"log/versions/testdata/import_v5.json"),
			Entry("a table", resource.TypeTable, standFolder+"/tables/readings.json",
				"table/versions/testdata/import_v6.json"),
			Entry("a table with no type and no name", resource.TypeTable,
				standFolder+"/tables/readings.json",
				"table/versions/testdata/import_v0_state.json"),
			Entry("a task", resource.TypeTask, standFolder+"/tasks/http read.json",
				"task/testdata/released/v0.62.0/http_read.json"),
			Entry("a schematic", resource.TypeSchematic,
				standFolder+"/schematics/readouts.json",
				"schematic/testdata/released/v0.62.0/readouts.json"),
		)

		It("Should update an Arc of any kind with a file that names no kind", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			const file = "arc/interlock.json"
			text := func(raw string) string {
				return `{"version":4,"type":"arc","name":"Interlock",` +
					`"source":{"mode":"text","text":{"raw":"` + raw + `"}}}`
			}
			unit := unitOf(p, map[string]string{file: text("x := 1")})
			apply(ctx, unit)
			next := unitOf(p, map[string]string{file: text("x := 2")})
			next.Base, next.BaseFiles = new(firstCommit), unit.Files
			Expect(apply(ctx, next).Lines).To(ConsistOf(SatisfyAll(
				HaveField("Path", file),
				HaveField("Change", impact.UnitChangeUpdate),
			)))
			var arcs []arc.Arc
			Expect(c.Arc.NewRetrieve().Entries(&arcs).Exec(ctx, c.db)).To(Succeed())
			Expect(arcs).To(HaveLen(1))
			source, ok := arcs[0].Base().Source.Variant.(arc.TextSource)
			Expect(ok).To(BeTrue())
			Expect(source.Text.Materialize().Raw).To(ContainSubstring("x := 2"))
		})

		It("Should apply the file of a project with an older version", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			unit := unitOf(p, nil)
			unit.Files[standFolder+"/project.json"] = `{"version":3,` +
				`"type":"project","name":"Stand 3"}`
			Expect(apply(ctx, unit).Lines).To(BeEmpty())
		})

		It("Should name each file with no name after its own path", func(
			ctx SpecContext,
		) {
			text := string(MustSucceed(fs.ReadFile(
				os.DirFS("../.."), "table/versions/testdata/import_v0_state.json",
			)))
			p := c.createProject(ctx, "Stand 3")
			unit := unitOf(p, map[string]string{
				"tables/readings.json": text, "tables/values.json": text,
			})
			apply(ctx, unit)
			Expect(texts(c.files(ctx, p.ResourceID(), nil, resource.TypeTable))).
				To(SatisfyAll(
					HaveLen(2),
					HaveKeyWithValue(
						standFolder+"/tables/readings.json",
						ContainSubstring(`"name":"readings"`),
					),
					HaveKeyWithValue(
						standFolder+"/tables/values.json",
						ContainSubstring(`"name":"values"`),
					),
				))
			next := unitOf(p, map[string]string{
				"tables/readings.json": text, "tables/limits.json": text,
			})
			next.Base, next.BaseFiles = new(firstCommit), unit.Files
			Expect(MustSucceed(plan(ctx, next, session.UnitOptions{})).Lines).
				To(ContainElement(SatisfyAll(
					HaveField("Path", "tables/limits.json"),
					HaveField("Change", impact.UnitChangeCreate),
					HaveField("Fits", []string{"tables/values.json"}),
				)))
		})

		It("Should give an ICD the enumerations of its fields", func(ctx SpecContext) {
			apply(ctx, session.Unit{
				Files: map[string]string{"icds/plant a.json": string(MustSucceed(
					os.ReadFile("../../icd/testdata/released/v0.62.0/plant_a.json"),
				))},
				Commit: firstCommit,
			})
			files := texts(c.files(ctx, resource.ID{}, nil, resource.TypeICD))
			Expect(files["icds/plant a.json"]).
				To(MatchRegexp(`"enumeration":"[^"]+"`))
		})

		It("Should keep the options and the custom drawings of a schematic", func(
			ctx SpecContext,
		) {
			released := func(name string) string {
				GinkgoHelper()
				return string(MustSucceed(fs.ReadFile(
					os.DirFS("../../schematic/testdata/released/v0.62.0"), name,
				)))
			}
			// An upgrade gives a custom actuator an enumeration that paints it. The
			// file names the symbol by its key.
			painted := []enumeration.Enumeration{{
				Name: "Vent valve",
				Entries: []enumeration.Entry{
					{Key: "off", Value: 0, Name: "Base"},
					{Key: "on", Value: 1, Name: "Active"},
				},
			}}
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Enumeration.NewWriter(tx).CreateMany(ctx, painted)
			})
			paint := &symbol.Paint{Variant: symbol.EntryPaint{State: "active"}}
			vent := symbol.Symbol{
				Name: "Vent valve",
				Data: symbolv5.Actuate(symbol.Spec{
					Scale: 1,
					Drawing: symbol.Drawing{Variant: symbol.SVGDrawing{
						Markup: `<svg><rect class="body"/></svg>`,
					}},
					Parts: []symbol.Part{{
						Key: "body", Name: "Body", Selectors: []string{".body"},
					}},
					States: []symbol.State{{Variant: symbol.EnumerationState{
						Key:         "active",
						Name:        "Active",
						Enumeration: &painted[0].Key,
					}}},
					Looks: []symbol.Look{{
						Key: "body", Part: new("body"), Stroke: paint, Fill: paint,
					}},
				}),
			}
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Schematic.Symbol.NewWriter(tx).Create(ctx, &vent)
			})
			p := c.createProject(ctx, "Stand 3")
			apply(ctx, unitOf(p, map[string]string{
				"schematics/equipment.json": strings.ReplaceAll(
					released("equipment.json"),
					"9287f219-b51f-42ef-b572-da6e885cd1a7",
					vent.Key.String(),
				),
				"schematics/valve panel a.json": released("valve_panel_a.json"),
			}))
			nodes := func(name string) map[string]schematic.NodeConfigVariant {
				GinkgoHelper()
				var all []schematic.Schematic
				Expect(c.Schematic.NewRetrieve().Entries(&all).Exec(ctx, c.db)).
					To(Succeed())
				sch := MustBeOK(lo.Find(all, func(s schematic.Schematic) bool {
					return s.Name == name
				}))
				out := make(map[string]schematic.NodeConfigVariant, len(sch.Nodes))
				for _, n := range sch.Nodes {
					out[n.Key] = n.Config.Variant
				}
				return out
			}
			entries := func(key *enumeration.Key) []string {
				GinkgoHelper()
				Expect(key).ToNot(BeNil())
				var e enumeration.Enumeration
				Expect(c.Enumeration.NewRetrieve().
					Where(enumeration.MatchKeys(*key)).
					Entry(&e).
					Exec(ctx, c.db)).To(Succeed())
				return lo.Map(e.Entries, func(e enumeration.Entry, _ int) string {
					return e.Name
				})
			}
			panel := nodes("Valve panel A")
			state, ok := panel["ind-state"].(schematic.ReadoutNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(entries(state.Enumeration)).To(ConsistOf("Empty", "Full"))
			mode, ok := panel["sel-mode"].(schematic.SelectNodeConfig)
			Expect(ok).To(BeTrue())
			Expect(entries(mode.Enumeration)).To(ConsistOf("Off", "Auto", "Manual"))
			equipment := nodes("Equipment")
			drawn := symbol.RefVariant(symbol.CustomRef{Key: vent.Key})
			Expect(equipment["n084"]).To(HaveField("Spec.Variant", drawn))
			// This node paints the drawing in its own colors.
			Expect(equipment["n106"]).To(SatisfyAll(
				HaveField("Spec.Variant", drawn),
				HaveField("States", HaveExactElements(
					HaveField("Enumeration", Not(BeNil())),
				)),
			))
		})

		It("Should refuse to give a task the file of another type", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			text := string(MustSucceed(os.ReadFile(
				"../../task/testdata/released/v0.62.0/http_read.json",
			)))
			unit := unitOf(p, map[string]string{"tasks/http read.json": text})
			apply(ctx, unit, impact.UnitPick{
				Path: "tasks/http read.json", Rack: new(embeddedRack),
			})
			unit.Files[standFolder+"/tasks/http read.json"] = `{"version":2,` +
				`"type":"mqtt_read","name":"http_read"}`
			Expect(plan(ctx, unit, session.UnitOptions{})).Error().To(MatchError(
				ContainSubstring(
					`"http_read" is a http_read, and the file holds a mqtt_read`,
				),
			))
		})
	})
})

// nextPlots stands for the line plots of a release whose files have one more version.
// There a rule must have a key, and a rule with no units gets some.
type nextPlots struct{ *lineplot.Service }

func (nextPlots) version() imex.Version { return lineplotversions.Latest + 1 }

func (p nextPlots) Format(typ string) imex.Format {
	format := p.Service.Format(typ)
	format.Version = p.version()
	return format
}

func (p nextPlots) Lift(
	ctx context.Context,
	env imex.Envelope,
) (imex.Envelope, error) {
	old := env.Version < p.version()
	env.Version = lineplotversions.Latest
	l, err := lineplotversions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return imex.Envelope{}, err
	}
	for i := range l.Rules {
		if r := &l.Rules[i]; old {
			r.Key = cmp.Or(r.Key, uuid.New().String())
			r.Units = cmp.Or(r.Units, "psi")
		}
	}
	return p.envelopeOf(l)
}

func (p nextPlots) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	env.Version = lineplotversions.Latest
	return p.Service.Decode(ctx, env)
}

func (p nextPlots) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (imex.Envelope, error) {
	key, err := uuid.Parse(id.Key)
	if err != nil {
		return imex.Envelope{}, err
	}
	var l lineplot.LinePlot
	if err = p.NewRetrieve().
		Where(lineplot.MatchKeys(key)).
		Entry(&l).
		Exec(ctx, snap); err != nil {
		return imex.Envelope{}, err
	}
	return p.envelopeOf(l)
}

func (p nextPlots) envelopeOf(l lineplot.LinePlot) (imex.Envelope, error) {
	env := imex.Envelope{
		Version: p.version(), Type: string(resource.TypeLineplot), Name: l.Name,
	}
	if err := env.Encode(l, "group", "project", "ranges", "lines.*.key"); err != nil {
		return imex.Envelope{}, err
	}
	return env, nil
}
