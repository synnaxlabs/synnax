// Copyright 2026 Synnax Labs, Inc.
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
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/directory"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const (
	firstCommit  = "1111111111111111111111111111111111111111"
	secondCommit = "2222222222222222222222222222222222222222"
	standFolder  = "projects/stand 3"
)

var _ = Describe("Applier", func() {
	var (
		c       core
		applier *session.Applier
	)
	BeforeEach(func(ctx SpecContext) {
		c = openCore(ctx)
		applier = MustSucceed(session.NewApplier(session.ApplierConfig{
			ImEx:     c.ImEx,
			Channel:  c.Channel,
			Resource: c.Resource,
			Project:  c.Project,
			Group:    c.Group,
			Arc:      c.Arc,
			Task:     c.Task,
			Impact:   c.Impact,
			Commit:   c.Commit,
			Rack:     c.Rack,
			Stopper:  c.TaskStopper,
		}))
	})

	// filesOf returns the files of the unit of p as the Core holds them now.
	filesOf := func(ctx SpecContext, p *project.Project) map[string]string {
		GinkgoHelper()
		var (
			owner resource.ID
			kinds = sharedTypes
		)
		if p != nil {
			owner = p.ResourceID()
			kinds = []resource.Type{
				resource.TypeArc,
				resource.TypeColor,
				resource.TypeLineplot,
				resource.TypeLog,
				resource.TypePanel,
				resource.TypeSchematic,
				resource.TypeTable,
			}
		}
		tree := session.NewTree(
			ctx, c.ImEx, c.Channel, c.Resource, c.db, nil, owner,
		)
		return contents(append(
			MustSucceed(tree.Files(kinds...)), MustSucceed(tree.Header()),
		))
	}
	plan := func(
		ctx SpecContext,
		unit session.Unit,
		opts session.UnitOptions,
	) (session.UnitResult, error) {
		read, err := applier.Read(unit)
		if err != nil {
			return session.UnitResult{}, err
		}
		tx := c.db.OpenTx()
		defer func() { Expect(tx.Close()).To(Succeed()) }()
		return applier.Plan(ctx, tx, read, opts)
	}
	apply := func(
		ctx SpecContext,
		unit session.Unit,
		opts session.UnitOptions,
	) (session.UnitResult, error) {
		read, err := applier.Read(unit)
		if err != nil {
			return session.UnitResult{}, err
		}
		var res session.UnitResult
		err = c.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			res, err = applier.Apply(ctx, tx, read, opts)
			return err
		})
		return res, err
	}
	createPlot := func(
		ctx SpecContext,
		name string,
		p project.Project,
		in *group.Key,
	) lineplot.LinePlot {
		GinkgoHelper()
		l := defaults.Fill(lineplot.LinePlot{Name: name, Project: &p.Key, Group: in})
		c.write(ctx, func(tx gorp.Tx) error {
			return c.LinePlot.NewWriter(tx).Create(ctx, &l)
		})
		return l
	}
	showTitle := func(ctx SpecContext, l lineplot.LinePlot) {
		GinkgoHelper()
		c.write(ctx, func(tx gorp.Tx) error {
			_, err := c.LinePlot.NewWriter(tx).Apply(
				ctx, l.Key, lineplot.NewSetTitleVisibleAction(
					lineplot.SetTitleVisiblePayload{Visible: true},
				),
			)
			return err
		})
	}
	plots := func(ctx SpecContext) map[string]lineplot.LinePlot {
		GinkgoHelper()
		var all []lineplot.LinePlot
		Expect(c.LinePlot.NewRetrieve().Entries(&all).Exec(ctx, c.db)).To(Succeed())
		return lo.KeyBy(all, func(l lineplot.LinePlot) string { return l.Name })
	}
	// applied applies the files that the Core holds of p, so they are the base of the
	// unit that it returns.
	applied := func(ctx SpecContext, p project.Project) session.Unit {
		GinkgoHelper()
		files := filesOf(ctx, &p)
		MustSucceed(apply(ctx, session.Unit{
			Path: standFolder, Project: &p.Key, Files: files, Commit: firstCommit,
		}, session.UnitOptions{}))
		return session.Unit{
			Path:      standFolder,
			Project:   &p.Key,
			Files:     maps.Clone(files),
			Commit:    secondCommit,
			Base:      new(firstCommit),
			BaseFiles: files,
		}
	}
	// appliedGlobal does for the global records what applied does for a project.
	appliedGlobal := func(ctx SpecContext) session.Unit {
		GinkgoHelper()
		files := filesOf(ctx, nil)
		MustSucceed(apply(
			ctx, session.Unit{Files: files, Commit: firstCommit}, session.UnitOptions{},
		))
		return session.Unit{
			Files:     maps.Clone(files),
			Commit:    secondCommit,
			Base:      new(firstCommit),
			BaseFiles: files,
		}
	}
	edit := func(files map[string]string, at, from, to string) {
		GinkgoHelper()
		Expect(files[at]).To(ContainSubstring(from))
		files[at] = strings.Replace(files[at], from, to, 1)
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

	Describe("NewApplier", func() {
		It("Should name each missing service", func() {
			Expect(session.NewApplier()).Error().To(SatisfyAll(
				MatchError(ContainSubstring("imex")),
				MatchError(ContainSubstring("impact")),
				MatchError(ContainSubstring("commit")),
				MatchError(ContainSubstring("rack")),
				MatchError(ContainSubstring("stopper")),
			))
		})
	})

	Describe("Plan", func() {
		It("Should have no line for files that the Core holds", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			views := c.createGroup(ctx, group.Group{
				Name: "Feed System", Parent: new(p.ResourceID()),
			})
			createPlot(ctx, "Pressure", p, &views.Key)
			res := MustSucceed(plan(ctx, session.Unit{
				Path:    standFolder,
				Project: &p.Key,
				Files:   filesOf(ctx, &p),
				Commit:  firstCommit,
			}, session.UnitOptions{}))
			Expect(res.Lines).To(BeEmpty())
			Expect(res.Project).To(HaveValue(Equal(p.Key)))
			Expect(res.Token).ToNot(BeEmpty())
		})

		It("Should not take a missing key of a part for a change", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			l := defaults.Fill(lineplot.LinePlot{
				Name:    "Pressure",
				Project: &p.Key,
				Rules: []lineplot.Rule{{
					Key: "limit", Label: "Limit", Axis: lineplot.AxisKeyY1,
				}},
			})
			c.write(ctx, func(tx gorp.Tx) error {
				return c.LinePlot.NewWriter(tx).Create(ctx, &l)
			})
			unit := applied(ctx, p)
			at := standFolder + "/lineplots/pressure.json"
			unit.Files[at] = regexp.MustCompile(`"key": *"limit",\s*`).
				ReplaceAllString(unit.Files[at], "")
			Expect(unit.Files[at]).ToNot(Equal(unit.BaseFiles[at]))
			Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).
				To(BeEmpty())
		})

		It("Should not take the line breaks of Windows for a change", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			createAutomation(ctx, c, p, "interlock")
			unit := applied(ctx, p)
			edit(unit.Files, standFolder+"/arc/interlock.arc", "\n", "\r\n")
			Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).
				To(BeEmpty())
		})

		It("Should mark the line of a task that is running", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			key := createAutomation(ctx, c, p, "interlock")
			createAutomation(ctx, c, p, "purge")
			unit := applied(ctx, p)
			keys := MustSucceed(c.Arc.TaskKeys(ctx, c.db, key))
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Status.NewWriter(tx).Set(ctx, &task.Status{
					Owner:   new(task.ResourceID(keys[0])),
					Variant: status.VariantSuccess,
					Message: "Task is running",
					Time:    telem.Now(),
					Details: task.StatusDetails{Running: true},
				})
			})
			edit(unit.Files, standFolder+"/arc/interlock.arc", "x := 1", "x := 2")
			edit(unit.Files, standFolder+"/arc/purge.arc", "x := 1", "x := 2")
			res := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			Expect(line(res, "arc/interlock.json").Running).To(BeTrue())
			Expect(line(res, "arc/interlock.json").AfterText).
				To(HaveValue(Equal("x := 2\n")))
			Expect(line(res, "arc/purge.json").Running).To(BeFalse())
		})

		It("Should name a file that turns the text of an Arc into a graph", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			createAutomation(ctx, c, p, "interlock")
			drawn := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name:    "drawn",
				Project: &p.Key,
				Source:  arc.Source{Variant: arc.GraphSource{}},
			}}}
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Arc.NewWriter(tx).Create(ctx, &drawn)
			})
			unit := applied(ctx, p)
			unit.Files[standFolder+"/arc/interlock.json"] = strings.Replace(
				unit.Files[standFolder+"/arc/drawn.json"], "drawn", "interlock", 1,
			)
			delete(unit.Files, standFolder+"/arc/interlock.arc")
			Expect(plan(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("arc/interlock.json")),
				MatchError(ContainSubstring("text")),
			))
		})

		It("Should name a secret that the Core does not have", func(ctx SpecContext) {
			c.createSecret(ctx, "PLC password", "value")
			unit := session.Unit{Files: filesOf(ctx, nil), Commit: firstCommit}
			edit(
				unit.Files,
				"secrets/plc password.json",
				"PLC password",
				"Pump password",
			)
			Expect(plan(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("secrets/plc password.json")),
				MatchError(ContainSubstring(`no secret is named "Pump password"`)),
			))
		})

		It("Should refuse two entries of one built-in color", func(ctx SpecContext) {
			unit := session.Unit{Files: filesOf(ctx, nil), Commit: firstCommit}
			edit(
				unit.Files,
				"colors/series/colors.json",
				`"builtin":"Series 2"`,
				`"builtin":"Series 1"`,
			)
			Expect(plan(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`holds the built-in color "Series 1" too`)),
			))
		})

		It("Should store nothing", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			plot := createPlot(ctx, "Pressure", p, nil)
			unit := applied(ctx, p)
			edit(unit.Files, standFolder+"/lineplots/pressure.json", "Pressure", "Flow")
			MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			Expect(plots(ctx)).To(HaveKeyWithValue("Pressure", plot))
			var last commit.Commit
			Expect(c.Commit.NewRetrieve().
				Where(commit.MatchUnit(&p.Key)).
				Entry(&last).
				Exec(ctx, c.db)).To(Succeed())
			Expect(last.Hash).To(Equal(firstCommit))
		})

		It("Should plan a new name as a rename and keep the key", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			plot := createPlot(ctx, "Pressure", p, nil)
			unit := applied(ctx, p)
			at := standFolder + "/lineplots/pressure.json"
			edit(unit.Files, at, `"Pressure"`, `"Tank pressure"`)
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{"lineplots/pressure.json"}))
			l := res.Lines[0]
			Expect(l.Change).To(Equal(impact.UnitChangeRename))
			Expect(l.Side).To(Equal(impact.UnitSideFiles))
			Expect(l.Record).To(HaveValue(Equal(plot.ResourceID())))
			Expect(l.Before).To(HaveValue(ContainSubstring(`"Pressure"`)))
			Expect(l.After).To(HaveValue(ContainSubstring(`"Tank pressure"`)))
			Expect(plots(ctx)).To(HaveKeyWithValue(
				"Tank pressure", HaveField("Key", plot.Key),
			))
		})

		It("Should plan a new name of an entry in a list as a rename", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			red := c.createColor(ctx, "Alarm", nil, &p.Key)
			unit := applied(ctx, p)
			edit(unit.Files, standFolder+"/colors/colors.json", `"Alarm"`, `"Warning"`)
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{"colors/colors.json#Warning"}))
			Expect(res.Lines[0].Change).To(Equal(impact.UnitChangeRename))
			Expect(res.Lines[0].From).To(HaveValue(Equal("colors/colors.json#Alarm")))
			Expect(res.Lines[0].Record).To(HaveValue(Equal(red.ResourceID())))
		})

		It("Should plan the new name of a folder as one line", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			views := c.createGroup(ctx, group.Group{
				Name: "Feed", Parent: new(p.ResourceID()),
			})
			pressure := createPlot(ctx, "Pressure", p, &views.Key)
			createPlot(ctx, "Flow", p, &views.Key)
			unit := applied(ctx, p)
			for at, content := range maps.Clone(unit.Files) {
				if to := strings.Replace(at, "/feed", "/oxidizer", 1); to != at {
					delete(unit.Files, at)
					unit.Files[to] = strings.Replace(content, `"Feed"`, `"Oxidizer"`, 1)
				}
			}
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{"lineplots/oxidizer"}))
			Expect(res.Lines[0].Change).To(Equal(impact.UnitChangeRename))
			Expect(res.Lines[0].From).To(HaveValue(Equal("lineplots/feed")))
			Expect(res.Lines[0].Record).To(HaveValue(Equal(views.ResourceID())))
			Expect(plots(ctx)["Pressure"]).To(SatisfyAll(
				HaveField("Key", pressure.Key),
				HaveField("Group", HaveValue(Equal(views.Key))),
			))
		})

		It("Should name each rack that a new Arc automation fits", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			a := createAutomation(ctx, c, p, "interlock")
			unit := applied(ctx, p)
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Arc.NewWriter(tx).Delete(ctx, a)
			})
			var own rack.Rack
			Expect(c.Rack.NewRetrieve().
				Where(rack.MatchIntegration(rack.IntegrationArc)).
				Entry(&own).
				Exec(ctx, c.db)).To(Succeed())
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Rack.NewWriter(tx).Apply(ctx, embeddedRack,
					rack.NewSetAction(rack.SetPayload{
						Path:  []string{"integrations"},
						Value: []rack.Integration{rack.IntegrationArc},
					}),
				)
			})
			unit.Base, unit.BaseFiles = nil, nil
			res := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			l := line(res, "arc/interlock.json")
			Expect(l.Choice).To(BeNil())
			Expect(l.Racks).To(ConsistOf(own.Key, embeddedRack))
			Expect(plan(ctx, unit, session.UnitOptions{Picks: []impact.UnitPick{{
				Path: "arc/interlock.json", Rack: new(rack.Key(9)),
			}}})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("arc/interlock.json")),
				MatchError(ContainSubstring("cannot use rack 9")),
			))
			Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("arc/interlock.json")),
				MatchError(ContainSubstring("needs a rack")),
			))
			res = MustSucceed(apply(ctx, unit, session.UnitOptions{
				Picks: []impact.UnitPick{{
					Path: "arc/interlock.json", Rack: new(embeddedRack),
				}},
			}))
			Expect(line(res, "arc/interlock.json").Choice).
				To(HaveValue(Equal(impact.UnitChoiceApply)))
			var stored arc.Arc
			Expect(c.Arc.NewRetrieve().
				Where(arc.MatchNames("interlock")).
				Entry(&stored).
				Exec(ctx, c.db)).To(Succeed())
			Expect(c.Arc.TaskKeys(ctx, c.db, stored.Base().Key)).To(HaveLen(1))
		})

		It(
			"Should refuse a record that the subject cannot read",
			func(ctx SpecContext) {
				p := c.createProject(ctx, "Stand 3")
				plot := createPlot(ctx, "Pressure", p, nil)
				unit := applied(ctx, p)
				Expect(plan(ctx, unit, session.UnitOptions{
					Retrievable: func(id resource.ID) bool { return id != plot.ResourceID() },
				})).Error().To(MatchError(
					resource.DeniedError{
						ID:      plot.ResourceID(),
						Refused: plot.ResourceID(),
					},
				))
			},
		)
	})

	Describe("Apply", func() {
		It("Should make a new project and store its commit", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			createPlot(ctx, "Pressure", p, nil)
			files := filesOf(ctx, &p)
			edit(files, standFolder+"/project.json", "Stand 3", "Stand 4")
			res := MustSucceed(apply(ctx, session.Unit{
				Path: standFolder, Files: files, Commit: firstCommit,
			}, session.UnitOptions{}))
			Expect(res.Project).To(BeNil())
			Expect(linePaths(res)).To(Equal([]string{
				"lineplots/pressure.json", "project.json",
			}))
			for _, l := range res.Lines {
				Expect(l.Change).To(Equal(impact.UnitChangeCreate))
				Expect(l.Record).To(BeNil())
			}
			var made project.Project
			Expect(c.Project.NewRetrieve().
				Where(project.MatchNames("Stand 4")).
				Entry(&made).
				Exec(ctx, c.db)).To(Succeed())
			var last commit.Commit
			Expect(c.Commit.NewRetrieve().
				Where(commit.MatchUnit(&made.Key)).
				Entry(&last).
				Exec(ctx, c.db)).To(Succeed())
			Expect(last.Hash).To(Equal(firstCommit))
			Expect(last.Path).To(Equal(standFolder))
		})

		It("Should have nothing left to apply after an apply", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			createPlot(ctx, "Pressure", p, nil)
			unit := applied(ctx, p)
			edit(unit.Files, standFolder+"/lineplots/pressure.json", "Pressure", "Flow")
			MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			unit.Base, unit.BaseFiles = &unit.Commit, unit.Files
			Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).
				To(BeEmpty())
		})

		It("Should write schematics that open each other", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			unit := applied(ctx, p)
			createPages(ctx, c, &p.Key)
			files := filesOf(ctx, &p)
			c.write(ctx, func(tx gorp.Tx) error {
				var all []schematic.Schematic
				if err := c.Schematic.NewRetrieve().
					Entries(&all).
					Exec(ctx, tx); err != nil {
					return err
				}
				return c.Schematic.NewWriter(tx).Delete(ctx, lo.Map(all, func(
					s schematic.Schematic,
					_ int,
				) schematic.Key {
					return s.Key
				})...)
			})
			unit.Files = maps.Clone(files)
			MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(filesOf(ctx, &p)).To(Equal(files))

			unit = applied(ctx, p)
			detail := standFolder + "/schematics/detail.json"
			unit.Files[standFolder+"/schematics/zoom.json"] = unit.Files[detail]
			delete(unit.Files, detail)
			edit(unit.Files, standFolder+"/schematics/zoom.json", "Detail", "Zoom")
			edit(unit.Files, standFolder+"/schematics/overview.json", "Detail", "Zoom")
			MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(filesOf(ctx, &p)).To(Equal(unit.Files))
		})

		It("Should write each page before a schematic that opens it", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			unit := applied(ctx, p)
			var (
				plot = defaults.Fill(
					lineplot.LinePlot{Name: "Pressure", Project: &p.Key},
				)
				list = defaults.Fill(log.Log{Name: "Events", Project: &p.Key})
				grid = defaults.Fill(table.Table{Name: "Limits", Project: &p.Key})
				view = schematic.Schematic{Name: "Overview", Project: &p.Key}
			)
			c.write(ctx, func(tx gorp.Tx) error {
				if err := c.LinePlot.NewWriter(tx).Create(ctx, &plot); err != nil {
					return err
				}
				if err := c.Log.NewWriter(tx).Create(ctx, &list); err != nil {
					return err
				}
				if err := c.Table.NewWriter(tx).Create(ctx, &grid); err != nil {
					return err
				}
				for _, page := range []schematic.Page{
					{Type: schematic.PageTypeLineplot, Key: plot.Key.String()},
					{Type: schematic.PageTypeLog, Key: list.Key.String()},
					{Type: schematic.PageTypeTable, Key: grid.Key.String()},
				} {
					ref := defaults.Fill(schematic.OffPageReferenceNodeConfig{})
					ref.Page = page
					view.Nodes = append(view.Nodes, schematic.Node{
						Key:    string(page.Type),
						Config: schematic.NodeConfig{Variant: ref},
					})
				}
				return c.Schematic.NewWriter(tx).Create(ctx, &view)
			})
			unit.Files = filesOf(ctx, &p)
			c.write(ctx, func(tx gorp.Tx) error {
				if err := c.Schematic.NewWriter(tx).Delete(ctx, view.Key); err != nil {
					return err
				}
				if err := c.LinePlot.NewWriter(tx).Delete(ctx, plot.Key); err != nil {
					return err
				}
				if err := c.Log.NewWriter(tx).Delete(ctx, list.Key); err != nil {
					return err
				}
				return c.Table.NewWriter(tx).Delete(ctx, grid.Key)
			})
			Expect(linePaths(MustSucceed(apply(ctx, unit, session.UnitOptions{})))).
				To(ConsistOf(
					"lineplots/pressure.json",
					"logs/events.json",
					"schematics/overview.json",
					"tables/limits.json",
				))
			Expect(filesOf(ctx, &p)).To(Equal(unit.Files))
		})

		It("Should keep an edit in the Core that the files did not make", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			plot := createPlot(ctx, "Pressure", p, nil)
			unit := applied(ctx, p)
			showTitle(ctx, plot)
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			l := line(res, "lineplots/pressure.json")
			Expect(l.Side).To(Equal(impact.UnitSideCore))
			Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
			Expect(plots(ctx)["Pressure"].Title.Visible).To(BeTrue())
		})

		It("Should show an edit in both as a conflict and take the file", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			plot := createPlot(ctx, "Pressure", p, nil)
			unit := applied(ctx, p)
			showTitle(ctx, plot)
			edit(unit.Files, standFolder+"/lineplots/pressure.json", "Pressure", "Flow")
			keep := session.UnitOptions{Picks: []impact.UnitPick{{
				Path: "lineplots/pressure.json", Choice: new(impact.UnitChoiceKeep),
			}}}
			Expect(line(
				MustSucceed(plan(ctx, unit, keep)), "lineplots/pressure.json",
			).Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			l := line(res, "lineplots/pressure.json")
			Expect(l.Side).To(Equal(impact.UnitSideBoth))
			Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceApply)))
			Expect(plots(ctx)["Flow"].Title.Visible).To(BeFalse())
		})

		It("Should show each difference as a conflict with no base", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			plot := createPlot(ctx, "Pressure", p, nil)
			createPlot(ctx, "Unfiled", p, nil)
			unit := applied(ctx, p)
			showTitle(ctx, plot)
			unit.Base, unit.BaseFiles = nil, nil
			delete(unit.Files, standFolder+"/lineplots/unfiled.json")
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{"lineplots/pressure.json"}))
			Expect(res.Lines[0].Side).To(Equal(impact.UnitSideBoth))
			Expect(plots(ctx)).To(HaveKey("Unfiled"))
		})

		It("Should delete a record whose file is gone, and its empty folder", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			views := c.createGroup(ctx, group.Group{
				Name: "Feed", Parent: new(p.ResourceID()),
			})
			createPlot(ctx, "Pressure", p, &views.Key)
			createPlot(ctx, "Unfiled", p, nil)
			unit := applied(ctx, p)
			createPlot(ctx, "Drawn since", p, nil)
			maps.DeleteFunc(unit.Files, func(at, _ string) bool {
				return strings.Contains(at, "/feed/")
			})
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{
				"lineplots/feed", "lineplots/feed/pressure.json",
			}))
			for _, l := range res.Lines {
				Expect(l.Change).To(Equal(impact.UnitChangeDelete))
			}
			Expect(plots(ctx)).To(SatisfyAll(
				HaveLen(2), HaveKey("Unfiled"), HaveKey("Drawn since"),
			))
			Expect(c.Group.NewRetrieve().
				Where(group.MatchKeys(views.Key)).
				Entry(new(group.Group)).
				Exec(ctx, c.db)).To(MatchError(query.ErrNotFound))
		})

		It("Should show the delete of an edited record as a conflict", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			plot := createPlot(ctx, "Pressure", p, nil)
			unit := applied(ctx, p)
			showTitle(ctx, plot)
			delete(unit.Files, standFolder+"/lineplots/pressure.json")
			l := line(
				MustSucceed(plan(ctx, unit, session.UnitOptions{})),
				"lineplots/pressure.json",
			)
			Expect(l.Side).To(Equal(impact.UnitSideBoth))
			Expect(l.Change).To(Equal(impact.UnitChangeDelete))
		})

		It("Should leave out a record that the Core deleted", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			plot := createPlot(ctx, "Pressure", p, nil)
			unit := applied(ctx, p)
			c.write(ctx, func(tx gorp.Tx) error {
				return c.LinePlot.NewWriter(tx).Delete(ctx, plot.Key)
			})
			l := line(
				MustSucceed(apply(ctx, unit, session.UnitOptions{})),
				"lineplots/pressure.json",
			)
			Expect(l.Side).To(Equal(impact.UnitSideCore))
			Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
			Expect(plots(ctx)).To(BeEmpty())
			unit.Commit, unit.Base = firstCommit, new(secondCommit)
			MustSucceed(apply(ctx, unit, session.UnitOptions{
				Picks: []impact.UnitPick{
					{
						Path:   "lineplots/pressure.json",
						Choice: new(impact.UnitChoiceApply),
					},
				},
			}))
			Expect(plots(ctx)).To(HaveKey("Pressure"))
		})

		It("Should pair a moved file with its record when a person picks it", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			plot := createPlot(ctx, "Pressure", p, nil)
			unit := applied(ctx, p)
			from := standFolder + "/lineplots/pressure.json"
			to := standFolder + "/lineplots/feed/pressure.json"
			unit.Files[to] = unit.Files[from]
			delete(unit.Files, from)
			res := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{
				"lineplots/feed/pressure.json", "lineplots/pressure.json",
			}))
			Expect(res.Lines[0].Change).To(Equal(impact.UnitChangeCreate))
			Expect(res.Lines[0].Fits).To(ConsistOf("lineplots/pressure.json"))
			res = MustSucceed(apply(ctx, unit, session.UnitOptions{
				Picks: []impact.UnitPick{{
					Path: "lineplots/feed/pressure.json", From: &res.Lines[0].Fits[0],
				}},
			}))
			Expect(linePaths(res)).To(Equal([]string{"lineplots/feed/pressure.json"}))
			Expect(res.Lines[0].Change).To(Equal(impact.UnitChangeRename))
			Expect(plots(ctx)["Pressure"]).To(SatisfyAll(
				HaveField("Key", plot.Key), HaveField("Group", Not(BeNil())),
			))
		})

		It("Should pair a file with a record that a person renamed in the Core", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			plot := createPlot(ctx, "Pressure", p, nil)
			unit := applied(ctx, p)
			c.write(ctx, func(tx gorp.Tx) error {
				_, err := c.LinePlot.NewWriter(tx).Apply(ctx, plot.Key,
					lineplot.NewSetAction(lineplot.SetPayload{
						Path: []string{"name"}, Value: "Feed Pressure",
					}),
				)
				return err
			})
			pick := impact.UnitPick{
				Path:   "lineplots/pressure.json",
				From:   new("lineplots/feed pressure.json"),
				Choice: new(impact.UnitChoiceApply),
			}
			MustSucceed(apply(
				ctx, unit, session.UnitOptions{Picks: []impact.UnitPick{pick}},
			))
			Expect(plots(ctx)).To(HaveLen(1))
			Expect(plots(ctx)["Pressure"].Key).To(Equal(plot.Key))
		})

		DescribeTable("Should refuse a file as a rename of", func(
			ctx SpecContext,
			path, from, reason string,
		) {
			p := c.createProject(ctx, "Stand 3")
			createPlot(ctx, "Pressure", p, nil)
			unit := applied(ctx, p)
			unit.Files[standFolder+"/lineplots/flow.json"] = strings.Replace(
				unit.Files[standFolder+"/lineplots/pressure.json"],
				"Pressure",
				"Flow",
				1,
			)
			Expect(plan(ctx, unit, session.UnitOptions{Picks: []impact.UnitPick{{
				Path: path, From: &from,
			}}})).Error().To(SatisfyAll(
				MatchError(
					validate.ErrValidation,
				),
				MatchError(ContainSubstring(reason)),
			))
		},
			Entry(
				"a record that has a file",
				"lineplots/flow.json",
				"lineplots/pressure.json",
				"no lineplot with no file is there",
			),
			Entry(
				"another record when it has its own",
				"lineplots/pressure.json",
				"lineplots/flow.json",
				"has a record, so it is no rename",
			),
			Entry(
				"a record when the file does not exist",
				"lineplots/power.json",
				"lineplots/pressure.json",
				`no file is at "lineplots/power.json"`,
			),
		)

		It("Should move an Arc automation to the folder of its file", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			key := createAutomation(ctx, c, p, "interlock")
			unit := applied(ctx, p)
			for _, extension := range []string{".json", ".arc"} {
				from := standFolder + "/arc/interlock" + extension
				unit.Files[standFolder+"/arc/feed/interlock"+extension] = unit.Files[from]
				delete(unit.Files, from)
			}
			MustSucceed(apply(ctx, unit, session.UnitOptions{Picks: []impact.UnitPick{{
				Path: "arc/feed/interlock.json",
				From: new("arc/interlock.json"),
			}}}))
			var (
				stored arc.Arc
				feed   directory.Directory
			)
			Expect(c.Arc.NewRetrieve().
				Where(arc.MatchKeys(key)).
				Entry(&stored).
				Exec(ctx, c.db)).To(Succeed())
			Expect(c.Arc.NewDirectoryRetrieve().
				Where(directory.MatchKeys(*stored.Base().Directory)).
				Entry(&feed).
				Exec(ctx, c.db)).To(Succeed())
			Expect(feed.Name).To(Equal("feed"))
		})

		It("Should refuse a file that names a record whose file is gone", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			c.createColor(ctx, "Unused", nil, &p.Key)
			before := filesOf(ctx, &p)
			red := c.createColor(ctx, "Alarm", nil, &p.Key)
			l := defaults.Fill(lineplot.LinePlot{
				Name:    "Pressure",
				Project: &p.Key,
				Rules: []lineplot.Rule{{
					Key:   "limit",
					Label: "Limit",
					Axis:  lineplot.AxisKeyY1,
					Color: &color.Ref{Variant: color.NamedRef{Key: red.Key}},
				}},
			})
			c.write(ctx, func(tx gorp.Tx) error {
				return c.LinePlot.NewWriter(tx).Create(ctx, &l)
			})
			unit := applied(ctx, p)
			const colors = standFolder + "/colors/colors.json"
			unit.Files[colors] = before[colors]
			Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("lineplots/pressure.json")),
				MatchError(ContainSubstring("Alarm")),
			))
		})

		It("Should refuse a file that names a record by the name it had", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			red := c.createColor(ctx, "Alarm", nil, &p.Key)
			l := defaults.Fill(lineplot.LinePlot{
				Name:    "Pressure",
				Project: &p.Key,
				Rules: []lineplot.Rule{{
					Key:   "limit",
					Label: "Limit",
					Axis:  lineplot.AxisKeyY1,
					Color: &color.Ref{Variant: color.NamedRef{Key: red.Key}},
				}},
			})
			c.write(ctx, func(tx gorp.Tx) error {
				return c.LinePlot.NewWriter(tx).Create(ctx, &l)
			})
			unit := applied(ctx, p)
			edit(unit.Files, standFolder+"/colors/colors.json", `"Alarm"`, `"Warning"`)
			Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("lineplots/pressure.json")),
				MatchError(ContainSubstring("Alarm")),
			))
			edit(unit.Files, standFolder+"/lineplots/pressure.json", "Alarm", "Warning")
			MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(filesOf(ctx, &p)).To(Equal(unit.Files))
		})

		It("Should refuse to delete a built-in color", func(ctx SpecContext) {
			unit := appliedGlobal(ctx)
			const colors = "colors/series/colors.json"
			var file struct {
				Type    string           `json:"type"`
				Version int              `json:"version"`
				Colors  []map[string]any `json:"colors"`
			}
			Expect(json.Unmarshal([]byte(unit.Files[colors]), &file)).To(Succeed())
			gone, i, ok := lo.FindIndexOf(file.Colors, func(n map[string]any) bool {
				return n["builtin"] != nil
			})
			Expect(ok).To(BeTrue())
			file.Colors = slices.Delete(file.Colors, i, i+1)
			unit.Files[colors] = string(MustSucceed(json.Marshal(file)))
			at := fmt.Sprintf("%s#%s", colors, gone["name"])
			Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(colors)),
				MatchError(ContainSubstring("no one can delete it")),
			))
			Expect(line(MustSucceed(apply(ctx, unit, session.UnitOptions{
				Picks: []impact.UnitPick{{
					Path: at, Choice: new(impact.UnitChoiceKeep),
				}},
			})), at).Choice).To(HaveValue(Equal(impact.UnitChoiceKeep)))
		})

		It("Should delete a record that another project's schematic draws only with a "+
			"pick for the schematic", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			valve := defaults.Fill(symbol.Symbol{Name: "Ball valve", Data: symbol.Spec{
				Drawing: symbol.Drawing{Variant: symbol.SVGDrawing{
					Markup: `<svg xmlns="http://www.w3.org/2000/svg"/>`,
				}},
			}})
			var view schematic.Schematic
			c.write(ctx, func(tx gorp.Tx) error {
				if err := c.Schematic.Symbol.NewWriter(tx).Create(
					ctx, &valve,
				); err != nil {
					return err
				}
				view = schematic.Schematic{
					Name: "Overview", Project: &p.Key, Nodes: []schematic.Node{{
						Key: "valve",
						Config: defaults.Fill(schematic.NodeConfig{
							Variant: schematic.SymbolNodeConfig{Spec: symbol.Ref{
								Variant: symbol.CustomRef{Key: valve.Key},
							}},
						}),
					}},
				}
				return c.Schematic.NewWriter(tx).Create(ctx, &view)
			})
			unit := appliedGlobal(ctx)
			delete(unit.Files, "symbols/ball valve.json")
			held := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			Expect(held.Holders.Entries).To(ConsistOf(SatisfyAll(
				HaveField("Record", view.ResourceID()),
				HaveField("Effect", impact.EffectRestrict),
				HaveField("Choices", ContainElement(impact.EffectDelete)),
			)))
			Expect(apply(ctx, unit, session.UnitOptions{})).
				Error().To(BeAssignableToTypeOf(gorp.RestrictError{}))
			MustSucceed(apply(ctx, unit, session.UnitOptions{
				HolderPicks: map[resource.ID]impact.Effect{
					view.ResourceID(): impact.EffectDelete,
				},
			}))
			Expect(c.Schematic.NewRetrieve().
				Where(schematic.MatchKeys(view.Key)).
				Exists(ctx, c.db)).To(BeFalse())
			Expect(filesOf(ctx, nil)).ToNot(HaveKey("symbols/ball valve.json"))
		})

		It("Should refuse a pick for a record that holds no deleted one", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			plot := createPlot(ctx, "Pressure", p, nil)
			createPlot(ctx, "Flow", p, nil)
			unit := applied(ctx, p)
			picks := session.UnitOptions{HolderPicks: map[resource.ID]impact.Effect{
				plot.ResourceID(): impact.EffectDelete,
			}}
			refused := SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(plot.ResourceID().String())),
				MatchError(ContainSubstring("holds no record")),
			)
			Expect(plan(ctx, unit, picks)).Error().To(refused)
			delete(unit.Files, standFolder+"/lineplots/flow.json")
			Expect(plan(ctx, unit, picks)).Error().To(refused)
		})

		It("Should take an Arc automation off its rack when its file has no task", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			key := createAutomation(ctx, c, p, "interlock")
			unit := applied(ctx, p)
			at := standFolder + "/arc/interlock.json"
			var fields map[string]any
			Expect(json.Unmarshal([]byte(unit.Files[at]), &fields)).To(Succeed())
			Expect(fields).To(HaveKey("task"))
			delete(fields, "task")
			unit.Files[at] = string(MustSucceed(json.Marshal(fields)))
			l := line(
				MustSucceed(
					apply(ctx, unit, session.UnitOptions{}),
				),
				"arc/interlock.json",
			)
			Expect(l.Change).To(Equal(impact.UnitChangeUpdate))
			Expect(l.Before).To(HaveValue(ContainSubstring(`"task"`)))
			Expect(l.After).ToNot(HaveValue(ContainSubstring(`"task"`)))
			Expect(c.Arc.TaskKeys(ctx, c.db, key)).To(BeEmpty())
		})

		It(
			"Should delete a certificate with its key, and only when both files go",
			func(
				ctx SpecContext,
			) {
				pem, key := certtestutil.NewPair()
				plant := certificate.Certificate{Variant: certificate.StoredCertificate{
					Base: certificate.Base{Name: "Plant"}, Pem: pem,
				}}
				c.write(ctx, func(tx gorp.Tx) error {
					return c.Certificate.NewWriter(tx).Create(ctx, &plant, []byte(key))
				})
				unit := appliedGlobal(ctx)
				delete(unit.Files, "certificates/plant.json")
				Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("secrets/plant private key.json")),
					MatchError(ContainSubstring("deletes this one too")),
				))
				delete(unit.Files, "secrets/plant private key.json")
				Expect(apply(ctx, unit, session.UnitOptions{Picks: []impact.UnitPick{{
					Path:   "secrets/plant private key.json",
					Choice: new(impact.UnitChoiceKeep),
				}}})).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("secrets/plant private key.json")),
					MatchError(ContainSubstring("deletes this one too")),
				))
				Expect(linePaths(MustSucceed(apply(ctx, unit, session.UnitOptions{})))).
					To(Equal([]string{
						"certificates/plant.json", "secrets/plant private key.json",
					}))
				Expect(filesOf(ctx, nil)).ToNot(SatisfyAny(
					HaveKey("certificates/plant.json"),
					HaveKey("secrets/plant private key.json"),
				))
			},
		)

		It("Should write the global records and leave the projects", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			c.createColor(ctx, "Alarm", nil, nil)
			c.createColor(ctx, "Own", nil, &p.Key)
			files := filesOf(ctx, nil)
			edit(files, "colors/colors.json", `"Alarm"`, `"Warning"`)
			res := MustSucceed(apply(ctx, session.Unit{
				Files: files, Commit: firstCommit,
			}, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{"colors/colors.json#Warning"}))
			Expect(res.Lines[0].Change).To(Equal(impact.UnitChangeCreate))
			var all []color.Named
			Expect(c.Color.NewRetrieve().Entries(&all).Exec(ctx, c.db)).To(Succeed())
			Expect(lo.Map(all, func(n color.Named, _ int) string { return n.Name })).
				To(ContainElements("Alarm", "Own", "Warning"))
		})

		It("Should refuse a base that is not the last commit", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			unit := applied(ctx, p)
			unit.Base = new(secondCommit)
			Expect(apply(ctx, unit, session.UnitOptions{})).
				Error().To(BeAssignableToTypeOf(impact.PlanChangedError{}))
		})

		It("Should refuse the token of another plan", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			plot := createPlot(ctx, "Pressure", p, nil)
			unit := applied(ctx, p)
			edit(unit.Files, standFolder+"/lineplots/pressure.json", "Pressure", "Flow")
			seen := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			showTitle(ctx, plot)
			Expect(apply(ctx, unit, session.UnitOptions{Token: seen.Token})).
				Error().To(BeAssignableToTypeOf(impact.PlanChangedError{}))
			seen = MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			MustSucceed(apply(ctx, unit, session.UnitOptions{Token: seen.Token}))
			Expect(plots(ctx)).To(HaveKey("Flow"))
		})

		It("Should refuse the token of a plan from before another apply", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			unit := applied(ctx, p)
			unit.Base, unit.BaseFiles = nil, nil
			seen := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			other := unit
			other.Commit = "3333333333333333333333333333333333333333"
			MustSucceed(apply(ctx, other, session.UnitOptions{}))
			Expect(apply(ctx, unit, session.UnitOptions{Token: seen.Token})).
				Error().To(BeAssignableToTypeOf(impact.PlanChangedError{}))
		})

		DescribeTable("Should refuse", func(
			ctx SpecContext,
			picks []impact.UnitPick,
			message string,
		) {
			p := c.createProject(ctx, "Stand 3")
			views := c.createGroup(ctx, group.Group{
				Name: "Feed", Parent: new(p.ResourceID()),
			})
			createPlot(ctx, "Pressure", p, &views.Key)
			unit := applied(ctx, p)
			maps.DeleteFunc(unit.Files, func(at, _ string) bool {
				return strings.Contains(at, "/feed/")
			})
			Expect(plan(ctx, unit, session.UnitOptions{Picks: picks})).
				Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
			Entry("a pick for a path with no file", []impact.UnitPick{{
				Path:   "lineplots/presure.json",
				Choice: new(impact.UnitChoiceKeep),
			}}, `no file is at "lineplots/presure.json"`),
			Entry("two picks for one path", []impact.UnitPick{
				{
					Path:   "lineplots/feed/pressure.json",
					Choice: new(impact.UnitChoiceKeep),
				},
				{
					Path:   "lineplots/feed/pressure.json",
					Choice: new(impact.UnitChoiceApply),
				},
			}, `"lineplots/feed/pressure.json" has more than one pick`),
			Entry("a pick to keep a folder", []impact.UnitPick{{
				Path: "lineplots/feed", Choice: new(impact.UnitChoiceKeep),
			}}, `no choice for the folder "lineplots/feed"`),
		)

		DescribeTable("Should refuse files that are no unit", func(
			ctx SpecContext,
			change func(*session.Unit),
			message string,
		) {
			p := c.createProject(ctx, "Stand 3")
			unit := session.Unit{
				Path:    standFolder,
				Project: &p.Key,
				Files:   filesOf(ctx, &p),
				Commit:  firstCommit,
			}
			change(&unit)
			Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
			Entry("no project file", func(u *session.Unit) {
				u.Files = nil
			}, "has no project.json"),
			Entry("a file of another unit", func(u *session.Unit) {
				u.Files["colors/colors.json"] = `{"type":"color","version":0,"colors":[` +
					`{"name":"Alarm","light":"#ff0000"}]}`
			}, "is outside the folder"),
			Entry("a file of a project for the global records", func(u *session.Unit) {
				u.Path, u.Project = "", nil
			}, "is in a project, and the unit is the global records"),
			Entry("a broken file in the base", func(u *session.Unit) {
				u.Base = new(firstCommit)
				u.BaseFiles = map[string]string{standFolder + "/project.json": "{"}
			}, "the files that the unit applied last"),
			Entry("a project for the global records", func(u *session.Unit) {
				u.Path, u.Files = "", nil
			}, "the global records are in no project"),
			Entry("a base for a new project", func(u *session.Unit) {
				u.Project, u.Base = nil, new(firstCommit)
			}, "a new project has no commit"),
		)
	})

	Describe("Find", func() {
		all := func(project.Key) bool { return true }
		It("Should find a project by the folder of its last apply", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			applied(ctx, p)
			found := MustSucceed(applier.Find(ctx, c.db, standFolder, map[string]string{
				standFolder: "Renamed in the files",
			}, all))
			Expect(found.Project).To(HaveValue(Equal(p.Key)))
			Expect(found.Commit.Hash).To(Equal(firstCommit))
		})

		It("Should find a project by its name", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			found := MustSucceed(
				applier.Find(ctx, c.db, "projects/a", map[string]string{
					"projects/a": "Stand 3",
				}, all),
			)
			Expect(found).To(Equal(session.FoundUnit{Project: &p.Key}))
		})

		It("Should offer the project of a folder that left the tree", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			applied(ctx, p)
			c.createProject(ctx, "Never applied")
			found := MustSucceed(
				applier.Find(ctx, c.db, "projects/a", map[string]string{
					"projects/a": "Stand 4",
				}, all),
			)
			Expect(found).To(Equal(session.FoundUnit{Candidates: []project.Key{p.Key}}))
		})

		It("Should offer both when the folder and the name disagree", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			applied(ctx, p)
			named := c.createProject(ctx, "Stand 4")
			found := MustSucceed(applier.Find(ctx, c.db, standFolder, map[string]string{
				standFolder: "Stand 4",
			}, all))
			Expect(found).To(Equal(session.FoundUnit{
				Candidates: []project.Key{p.Key, named.Key},
			}))
		})

		It("Should pass over a project with the name whose files are in another folder",
			func(ctx SpecContext) {
				p := c.createProject(ctx, "Stand 3")
				applied(ctx, p)
				found := MustSucceed(applier.Find(
					ctx, c.db, "projects/a", map[string]string{
						"projects/a": "Stand 3", standFolder: "Stand 4",
					}, all,
				))
				Expect(found).To(Equal(session.FoundUnit{}))
			},
		)

		DescribeTable(
			"Should find among the projects that applied from one folder",
			func(ctx SpecContext, name string, want func(a, b project.Key) types.GomegaMatcher) {
				first := c.createProject(ctx, "Stand 3")
				applied(ctx, first)
				second := c.createProject(ctx, "Stand 4")
				c.write(ctx, func(tx gorp.Tx) error {
					return c.Commit.NewWriter(tx).Set(ctx, &commit.Commit{
						Project: &second.Key, Hash: secondCommit, Path: standFolder,
					})
				})
				found := MustSucceed(applier.Find(
					ctx, c.db, standFolder, map[string]string{standFolder: name}, all,
				))
				Expect(found).To(want(first.Key, second.Key))
			},
			Entry("the one with the name in the file", "Stand 4",
				func(_, b project.Key) types.GomegaMatcher {
					return SatisfyAll(
						HaveField("Project", HaveValue(Equal(b))),
						HaveField("Commit.Hash", secondCommit),
						HaveField("Candidates", BeEmpty()),
					)
				},
			),
			Entry("no project when none has the name", "Stand 5",
				func(a, b project.Key) types.GomegaMatcher {
					return SatisfyAll(
						HaveField("Project", BeNil()),
						HaveField("Candidates", ConsistOf(a, b)),
					)
				},
			),
		)

		It("Should pass over a project that the subject cannot read", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			applied(ctx, p)
			Expect(applier.Find(ctx, c.db, standFolder, map[string]string{
				standFolder: "Stand 3",
			}, func(project.Key) bool { return false })).To(Equal(session.FoundUnit{}))
		})

		It(
			"Should return the last commit of the global records",
			func(ctx SpecContext) {
				Expect(
					applier.Find(ctx, c.db, "", nil, all),
				).To(Equal(session.FoundUnit{}))
				MustSucceed(apply(ctx, session.Unit{
					Files: filesOf(ctx, nil), Commit: firstCommit,
				}, session.UnitOptions{}))
				found := MustSucceed(applier.Find(ctx, c.db, "", nil, all))
				Expect(found.Commit.Hash).To(Equal(firstCommit))
			},
		)

		DescribeTable(
			"Should refuse",
			func(
				ctx SpecContext,
				projects map[string]string,
				message string,
			) {
				Expect(applier.Find(ctx, c.db, "projects/a", projects, all)).
					Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry(
				"a folder with no project",
				map[string]string{},
				"has no project.json",
			),
			Entry("two folders with one name", map[string]string{
				"projects/a": "Stand 3", "projects/b": "Stand 3",
			}, "projects/b"),
		)
	})
})

// createAutomation makes an Arc automation in p with a task on the rack of the Core.
func createAutomation(
	ctx SpecContext,
	c core,
	p project.Project,
	name string,
) arc.Key {
	GinkgoHelper()
	a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
		Name:    name,
		Project: &p.Key,
		Source: arc.Source{Variant: arc.TextSource{
			Text: text.Text{Raw: "x := 1\n"},
		}},
	}}}
	c.write(ctx, func(tx gorp.Tx) error {
		w := c.Arc.NewWriter(tx)
		if err := w.Create(ctx, &a); err != nil {
			return err
		}
		_, err := w.UpdateTask(
			ctx,
			a.Base().Key,
			arc.TaskUpdate{Rack: new(embeddedRack)},
		)
		return err
	})
	return a.Base().Key
}
