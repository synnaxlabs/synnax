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
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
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
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

const (
	firstCommit  = "1111111111111111111111111111111111111111"
	secondCommit = "2222222222222222222222222222222222222222"
	standFolder  = "projects/stand 3"
)

func (c core) applier() *session.Applier {
	GinkgoHelper()
	return MustSucceed(session.NewApplier(session.ApplierConfig{
		ImEx:             c.ImEx,
		Retention:        c.Retention,
		Channel:          c.Channel,
		Calculation:      c.Calculation,
		Resource:         c.Resource,
		Project:          c.Project,
		Group:            c.Group,
		Arc:              c.Arc,
		Task:             c.Task,
		RetentionRuntime: c.RetentionRuntime,
		ChannelTree:      c.Tree,
		Impact:           c.Impact,
		Commit:           c.Commit,
		Rack:             c.Rack,
		Status:           c.Status,
	}))
}

var _ = Describe("Applier", func() {
	var (
		c       core
		applier *session.Applier
	)
	BeforeEach(func(ctx SpecContext) {
		c = openCore(ctx)
		applier = c.applier()
	})

	// filesOf returns the files of the unit of p as the Core holds them now.
	filesOf := func(ctx SpecContext, p *project.Project) map[string]string {
		GinkgoHelper()
		var (
			owner resource.ID
			kinds = append([]resource.Type{resource.TypeChannel}, sharedTypes...)
		)
		if p != nil {
			owner = p.ResourceID()
			kinds = []resource.Type{
				resource.TypeArc,
				resource.TypeChannel,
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
		read, err := applier.Read(ctx, unit)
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
		read, err := applier.Read(ctx, unit)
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

	// report stores the status of the task with key, which runs or not.
	report := func(ctx SpecContext, key task.Key, running bool) {
		GinkgoHelper()
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Status.NewWriter(tx).Set(ctx, &task.Status{
				Owner:   new(task.ResourceID(key)),
				Variant: status.VariantSuccess,
				Message: "Reported by the task",
				Time:    telem.Now(),
				Details: task.StatusDetails{Running: running},
			})
		})
	}

	Describe("NewApplier", func() {
		It("Should name each missing service", func() {
			Expect(session.NewApplier()).Error().To(SatisfyAll(
				MatchError(ContainSubstring("imex")),
				MatchError(ContainSubstring("retention: ")),
				MatchError(ContainSubstring("retention_runtime")),
				MatchError(ContainSubstring("channel_tree")),
				MatchError(ContainSubstring("impact")),
				MatchError(ContainSubstring("commit")),
				MatchError(ContainSubstring("rack")),
				MatchError(ContainSubstring("status")),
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
			report(ctx, MustSucceed(c.Arc.TaskKeys(ctx, c.db, key))[0], true)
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

		It("Should tell apart entries whose names differ after a #", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			first := c.createColor(ctx, "Alarm #1", nil, &p.Key)
			c.createColor(ctx, "Alarm #3", nil, &p.Key)
			unit := applied(ctx, p)
			edit(
				unit.Files, standFolder+"/colors/colors.json",
				`"Alarm #1"`, `"Alarm #2"`,
			)
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{"colors/colors.json#Alarm #2"}))
			Expect(res.Lines[0].Change).To(Equal(impact.UnitChangeRename))
			Expect(res.Lines[0].From).
				To(HaveValue(Equal("colors/colors.json#Alarm #1")))
			Expect(res.Lines[0].Record).To(HaveValue(Equal(first.ResourceID())))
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

		It("Should not take a file for another one whose name differs after a #", func(
			ctx SpecContext,
		) {
			const was, is = "lineplots/pump #1.json", "lineplots/pump #3.json"
			p := c.createProject(ctx, "Stand 3")
			createPlot(ctx, "Pump #1", p, nil)
			unit := applied(ctx, p)
			unit.Files[standFolder+"/"+is] = strings.Replace(
				unit.Files[standFolder+"/"+was], "Pump #1", "Pump #3", 1,
			)
			delete(unit.Files, standFolder+"/"+was)
			res := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(ConsistOf(was, is))
			Expect(line(res, was).Change).To(Equal(impact.UnitChangeDelete))
			Expect(line(res, is).Change).To(Equal(impact.UnitChangeCreate))
			Expect(line(res, is).Fits).To(Equal([]string{was}))
		})

		It("Should plan the new name of a folder with a # in its name", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			rigs := make([]group.Group, 2)
			for i, name := range []string{"Rig #1", "Rig #2"} {
				rigs[i] = c.createGroup(ctx, group.Group{
					Name: name, Parent: new(p.ResourceID()),
				})
				createPlot(ctx, "Pressure", p, &rigs[i].Key)
			}
			unit := applied(ctx, p)
			for at, content := range maps.Clone(unit.Files) {
				if to := strings.Replace(at, "/rig #1", "/rig #3", 1); to != at {
					delete(unit.Files, at)
					unit.Files[to] = strings.Replace(content, "Rig #1", "Rig #3", 1)
				}
			}
			res := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{"lineplots/rig #3"}))
			Expect(res.Lines[0].Change).To(Equal(impact.UnitChangeRename))
			Expect(res.Lines[0].From).To(HaveValue(Equal("lineplots/rig #1")))
			Expect(res.Lines[0].Record).To(HaveValue(Equal(rigs[0].ResourceID())))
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
				MatchError(ContainSubstring("arc/interlock.json: cannot use rack 9")),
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

		Describe("Restore", func() {
			restore := session.UnitOptions{Restore: true}

			It("Should take back an edit that only the Core made", func(
				ctx SpecContext,
			) {
				p := c.createProject(ctx, "Stand 3")
				plot := createPlot(ctx, "Pressure", p, nil)
				unit := applied(ctx, p)
				showTitle(ctx, plot)
				l := line(
					MustSucceed(apply(ctx, unit, restore)), "lineplots/pressure.json",
				)
				Expect(l.Side).To(Equal(impact.UnitSideCore))
				Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceApply)))
				Expect(filesOf(ctx, &p)).To(Equal(unit.Files))
			})

			It("Should make a record again that the Core deleted", func(
				ctx SpecContext,
			) {
				p := c.createProject(ctx, "Stand 3")
				plot := createPlot(ctx, "Pressure", p, nil)
				unit := applied(ctx, p)
				c.write(ctx, func(tx gorp.Tx) error {
					return c.LinePlot.NewWriter(tx).Delete(ctx, plot.Key)
				})
				l := line(
					MustSucceed(apply(ctx, unit, restore)), "lineplots/pressure.json",
				)
				Expect(l.Side).To(Equal(impact.UnitSideCore))
				Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceApply)))
				Expect(plots(ctx)).To(HaveKeyWithValue(
					"Pressure", HaveField("Key", Not(Equal(plot.Key))),
				))
				Expect(filesOf(ctx, &p)).To(Equal(unit.Files))
			})

			It("Should make a record again that the base has in another form", func(
				ctx SpecContext,
			) {
				p := c.createProject(ctx, "Stand 3")
				plot := createPlot(ctx, "Pressure", p, nil)
				unit := applied(ctx, p)
				edit(
					unit.BaseFiles,
					standFolder+"/lineplots/pressure.json", "Pressure", "pressure",
				)
				c.write(ctx, func(tx gorp.Tx) error {
					return c.LinePlot.NewWriter(tx).Delete(ctx, plot.Key)
				})
				l := line(
					MustSucceed(apply(ctx, unit, restore)), "lineplots/pressure.json",
				)
				Expect(l.Side).To(Equal(impact.UnitSideBoth))
				Expect(l.Choice).To(HaveValue(Equal(impact.UnitChoiceApply)))
				Expect(plots(ctx)).To(HaveKey("Pressure"))
			})

			It("Should keep an edit that a person picks", func(ctx SpecContext) {
				p := c.createProject(ctx, "Stand 3")
				plot := createPlot(ctx, "Pressure", p, nil)
				unit := applied(ctx, p)
				showTitle(ctx, plot)
				MustSucceed(apply(ctx, unit, session.UnitOptions{
					Restore: true,
					Picks: []impact.UnitPick{{
						Path:   "lineplots/pressure.json",
						Choice: new(impact.UnitChoiceKeep),
					}},
				}))
				Expect(plots(ctx)["Pressure"].Title.Visible).To(BeTrue())
			})

			It("Should keep a record that no file ever had", func(ctx SpecContext) {
				p := c.createProject(ctx, "Stand 3")
				unit := applied(ctx, p)
				createPlot(ctx, "Drawn since", p, nil)
				Expect(apply(ctx, unit, restore)).To(HaveField("Lines", BeEmpty()))
				Expect(plots(ctx)).To(HaveKey("Drawn since"))
			})

			It("Should leave the commit of the unit, and return the project", func(
				ctx SpecContext,
			) {
				p := c.createProject(ctx, "Stand 3")
				createPlot(ctx, "Pressure", p, nil)
				unit := applied(ctx, p)
				edit(
					unit.Files,
					standFolder+"/lineplots/pressure.json", "Pressure", "Flow",
				)
				Expect(apply(ctx, unit, restore)).To(HaveField("Owner", &p.Key))
				Expect(plots(ctx)).To(HaveKey("Flow"))
				var last commit.Commit
				Expect(c.Commit.NewRetrieve().
					Where(commit.MatchUnit(&p.Key)).
					Entry(&last).
					Exec(ctx, c.db)).To(Succeed())
				Expect(last.Hash).To(Equal(firstCommit))
			})

			It("Should return the project that it makes, with no commit", func(
				ctx SpecContext,
			) {
				p := c.createProject(ctx, "Stand 3")
				createPlot(ctx, "Pressure", p, nil)
				files := filesOf(ctx, &p)
				edit(files, standFolder+"/project.json", "Stand 3", "Stand 4")
				res := MustSucceed(apply(ctx, session.Unit{
					Path: standFolder, Files: files, Commit: firstCommit,
				}, restore))
				var made project.Project
				Expect(c.Project.NewRetrieve().
					Where(project.MatchNames("Stand 4")).
					Entry(&made).
					Exec(ctx, c.db)).To(Succeed())
				Expect(res.Owner).To(HaveValue(Equal(made.Key)))
				Expect(c.Commit.NewRetrieve().
					Where(commit.MatchUnit(res.Owner)).
					Entry(new(commit.Commit)).
					Exec(ctx, c.db)).To(MatchError(query.ErrNotFound))
			})

			It("Should return no project for the Global tier", func(ctx SpecContext) {
				Expect(apply(ctx, appliedGlobal(ctx), restore)).
					To(HaveField("Owner", BeNil()))
			})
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
				feed   folder.Folder
			)
			Expect(c.Arc.NewRetrieve().
				Where(arc.MatchKeys(key)).
				Entry(&stored).
				Exec(ctx, c.db)).To(Succeed())
			Expect(c.Arc.NewFolderRetrieve().
				Where(folder.MatchKeys(*stored.Base().Folder)).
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

		It("Should take the token of a plan of the same files with the line breaks of "+
			"Windows", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			createAutomation(ctx, c, p, "interlock")
			unit := applied(ctx, p)
			edit(unit.Files, standFolder+"/arc/interlock.arc", "x := 1", "x := 2")
			seen := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			windows := func(files map[string]string) map[string]string {
				return lo.MapValues(files, func(text, _ string) string {
					return strings.ReplaceAll(text, "\n", "\r\n")
				})
			}
			unit.Files, unit.BaseFiles = windows(unit.Files), windows(unit.BaseFiles)
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{Token: seen.Token}))
			Expect(line(res, "arc/interlock.json").AfterText).
				To(HaveValue(Equal("x := 2\n")))
		})

		It("Should refuse the token of a plan that shows a deleted task as stopped",
			func(ctx SpecContext) {
				p := c.createProject(ctx, "Stand 3")
				key := createAutomation(ctx, c, p, "interlock")
				running := MustSucceed(c.Arc.TaskKeys(ctx, c.db, key))[0]
				unit := applied(ctx, p)
				delete(unit.Files, standFolder+"/arc/interlock.json")
				delete(unit.Files, standFolder+"/arc/interlock.arc")
				seen := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
				Expect(line(seen, "arc/interlock.json").Running).To(BeFalse())
				report(ctx, running, true)
				Expect(apply(ctx, unit, session.UnitOptions{Token: seen.Token})).
					Error().To(BeAssignableToTypeOf(impact.PlanChangedError{}))

				By("Taking the token once the caller stopped the task")
				seen = MustSucceed(plan(ctx, unit, session.UnitOptions{}))
				Expect(line(seen, "arc/interlock.json").Running).To(BeTrue())
				Expect(seen.Stops).To(Equal([]resource.ID{task.ResourceID(running)}))
				report(ctx, running, false)
				MustSucceed(apply(ctx, unit, session.UnitOptions{
					Token: seen.Token, Stopped: seen.Stops,
				}))
			})

		It("Should take the token of a plan with a changed task that stopped", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			key := createAutomation(ctx, c, p, "interlock")
			running := MustSucceed(c.Arc.TaskKeys(ctx, c.db, key))[0]
			unit := applied(ctx, p)
			edit(unit.Files, standFolder+"/arc/interlock.arc", "x := 1", "x := 2")
			report(ctx, running, true)
			seen := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			report(ctx, running, false)
			MustSucceed(apply(ctx, unit, session.UnitOptions{Token: seen.Token}))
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
				Path:   "lineplots/no such plot.json",
				Choice: new(impact.UnitChoiceKeep),
			}}, `no file is at "lineplots/no such plot.json"`),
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
				u.Files["colors/colors.json"] = `{"type":"color","version":1,"colors":[` +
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

	Describe("Channels", func() {
		const (
			folder = standFolder + "/channels/feed"
			file   = folder + "/channels.json"
			entry  = "channels/feed/channels.json#"
		)
		var (
			p          project.Project
			feed       group.Group
			pt, double channel.Channel
		)
		BeforeEach(func(ctx SpecContext) {
			p = c.createProject(ctx, "Stand 3")
			feed = c.createGroup(ctx, group.Group{
				Name:   "feed",
				Scope:  resource.TypeChannel,
				Parent: new(p.ResourceID()),
			})
			pt = c.createChannel(ctx, "pt_1", telem.Float32T, feed, &p.Key, nil)
			double = c.createChannel(ctx, "pt_1_double", telem.Float32T, feed, &p.Key,
				&calculation.Calculation{Expression: "return feed.pt_1 * 2"})
		})
		// calculations returns the expression of each calculation in a project, by its
		// channel. The Core has calculations of its own in Global.
		calculations := func(ctx SpecContext) map[channel.Key]string {
			GinkgoHelper()
			var channels []channel.Channel
			Expect(c.Channel.NewRetrieve().Entries(&channels).Exec(ctx, c.db)).
				To(Succeed())
			inProject := set.New[channel.Key]()
			for _, ch := range channels {
				if ch.Project != nil {
					inProject.Add(ch.Key())
				}
			}
			var all []calculation.Calculation
			Expect(c.Calculation.NewRetrieve().Entries(&all).Exec(ctx, c.db)).
				To(Succeed())
			out := make(map[channel.Key]string)
			for _, calc := range all {
				if inProject.Contains(calc.Output) {
					out[calc.Output] = calc.Expression
				}
			}
			return out
		}
		named := func(ctx SpecContext, name string) []channel.Channel {
			GinkgoHelper()
			var all []channel.Channel
			Expect(c.Channel.NewRetrieve().Entries(&all).Exec(ctx, c.db)).To(Succeed())
			return lo.Filter(all, func(ch channel.Channel, _ int) bool {
				return ch.Handle == name
			})
		}
		// remove takes the entry with name out of the file of channels at.
		remove := func(files map[string]string, at, name string) {
			GinkgoHelper()
			var list struct {
				Version            int              `json:"version"`
				CalculationVersion *int             `json:"calculation_version,omitempty"`
				Type               string           `json:"type"`
				Channels           []map[string]any `json:"channels"`
			}
			Expect(json.Unmarshal([]byte(files[at]), &list)).To(Succeed())
			list.Channels = slices.DeleteFunc(
				list.Channels,
				func(e map[string]any) bool {
					return e["name"] == name
				},
			)
			files[at] = string(MustSucceed(json.Marshal(list)))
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

		It("Should have no line for channels that the Core holds", func(
			ctx SpecContext,
		) {
			unit := applied(ctx, p)
			unit.Base, unit.BaseFiles = nil, nil
			Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).
				To(BeEmpty())
		})

		It("Should make each channel and its calculation from one entry", func(
			ctx SpecContext,
		) {
			next := strings.NewReplacer(
				standFolder, "projects/stand 4", "Stand 3", "Stand 4",
			)
			files := make(map[string]string)
			for at, content := range filesOf(ctx, &p) {
				files[next.Replace(at)] = next.Replace(content)
			}
			res := MustSucceed(apply(ctx, session.Unit{
				Path: "projects/stand 4", Files: files, Commit: firstCommit,
			}, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{
				entry + "pt_1", entry + "pt_1_double", "project.json",
			}))
			made := line(res, entry+"pt_1_double")
			Expect(made.Type).To(Equal(resource.TypeChannel))
			Expect(made.Change).To(Equal(impact.UnitChangeCreate))
			Expect(made.After).To(HaveValue(ContainSubstring("return feed.pt_1 * 2")))
			fresh := MustBeOK(lo.Find(
				named(ctx, "pt_1_double"),
				func(ch channel.Channel) bool { return ch.Key() != double.Key() },
			))
			var stand4 project.Project
			Expect(c.Project.NewRetrieve().
				Where(project.MatchNames("Stand 4")).
				Entry(&stand4).
				Exec(ctx, c.db)).To(Succeed())
			Expect(fresh.Project).To(HaveValue(Equal(stand4.Key)))
			Expect(calculations(ctx)).To(HaveKeyWithValue(
				fresh.Key(), "return feed.pt_1 * 2",
			))
		})

		It("Should show a new expression as a change of its channel", func(
			ctx SpecContext,
		) {
			unit := applied(ctx, p)
			edit(unit.Files, file, "feed.pt_1 * 2", "feed.pt_1 * 3")
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{entry + "pt_1_double"}))
			Expect(res.Lines[0].Change).To(Equal(impact.UnitChangeUpdate))
			Expect(res.Lines[0].Record).To(HaveValue(Equal(double.ResourceID())))
			Expect(res.Lines[0].Before).To(HaveValue(ContainSubstring("* 2")))
			Expect(res.Lines[0].After).To(HaveValue(ContainSubstring("* 3")))
			Expect(calculations(ctx)).To(HaveKeyWithValue(
				double.Key(), "return feed.pt_1 * 3",
			))
		})

		Describe("Units of a calculation", func() {
			list := regexp.MustCompile(`(?s),\s*"units":\s*\[.*?\]`)
			var unit session.Unit
			BeforeEach(func(ctx SpecContext) {
				c.write(ctx, func(tx gorp.Tx) error {
					return c.Channel.NewWriter(tx).
						AddUnits(ctx, map[channel.Key]string{pt.Key(): "psi"})
				})
				unit = applied(ctx, p)
				Expect(list.FindString(unit.Files[file])).To(SatisfyAll(
					ContainSubstring("feed.pt_1"), ContainSubstring(`"psi"`),
				))
			})

			It("Should have no line for a file with no list", func(ctx SpecContext) {
				unit.Files[file] = list.ReplaceAllString(unit.Files[file], "")
				Expect(MustSucceed(plan(ctx, unit, session.UnitOptions{})).Lines).
					To(BeEmpty())
			})

			It("Should show and write another unit", func(ctx SpecContext) {
				unit.Files[file] = list.ReplaceAllStringFunc(
					unit.Files[file],
					func(l string) string {
						return strings.Replace(l, `"psi"`, `"bar"`, 1)
					},
				)
				Expect(linePaths(MustSucceed(
					apply(ctx, unit, session.UnitOptions{}),
				))).To(Equal([]string{entry + "pt_1_double"}))
				Expect(filesOf(ctx, &p)).To(Equal(unit.Files))
			})

			It("Should refuse units that are no list, with their path", func(
				ctx SpecContext,
			) {
				unit.Files[file] = list.ReplaceAllString(
					unit.Files[file], `, "units": "psi"`,
				)
				Expect(plan(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("channels.1.calculation: ")),
					MatchError(ContainSubstring(`field "units" expects`)),
				))
			})
		})

		It("Should write a calculation after the ones that it reads", func(
			ctx SpecContext,
		) {
			c.createChannel(ctx, "zero", telem.Float32T, feed, &p.Key,
				&calculation.Calculation{Expression: "return feed.pt_1 - feed.pt_1"})
			unit := applied(ctx, p)
			units := `","operations":[],"units":[{"channel":"`
			edit(
				unit.Files, file,
				"feed.pt_1 * 2"+units+"feed.pt_1", "feed.zero * 2"+units+"feed.zero",
			)
			edit(unit.Files, file, "feed.pt_1 - feed.pt_1", "feed.pt_1 * 0")
			MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(filesOf(ctx, &p)).To(Equal(unit.Files))
		})

		It("Should delete the calculation that an entry has no more", func(
			ctx SpecContext,
		) {
			unit := applied(ctx, p)
			unit.Files[file] = regexp.MustCompile(
				`(?s),\s*"calculation":\s*\{.*?\]\s*\}`,
			).ReplaceAllString(unit.Files[file], "")
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{entry + "pt_1_double"}))
			Expect(calculations(ctx)).To(BeEmpty())
			Expect(named(ctx, "pt_1_double")).
				To(HaveExactElements(HaveField("RawKey", double.Key())))
		})

		It("Should keep a renamed channel and what the files link to it", func(
			ctx SpecContext,
		) {
			l := defaults.Fill(log.Log{
				Name:    "Events",
				Project: &p.Key,
				Channels: []log.ChannelEntry{
					defaults.Fill(log.ChannelEntry{Channel: pt.Key()}),
				},
			})
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Log.NewWriter(tx).Create(ctx, &l)
			})
			unit := applied(ctx, p)
			edit(unit.Files, file, `"pt_1"`, `"pt_01"`)

			By("Refusing each file that still names the old path")
			Expect(plan(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					file+`: channels.1.calculation: no channel is at "feed.pt_1"`,
				)),
			))
			edit(unit.Files, file, "feed.pt_1 ", "feed.pt_01 ")
			edit(unit.Files, file, `"feed.pt_1"`, `"feed.pt_01"`)
			Expect(plan(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"logs/events.json: channels.0.channel: "+
						`no channel is at "feed.pt_1"`,
				)),
			))
			edit(unit.Files, standFolder+"/logs/events.json", "feed.pt_1", "feed.pt_01")

			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			renamed := line(res, entry+"pt_01")
			Expect(renamed.Change).To(Equal(impact.UnitChangeRename))
			Expect(renamed.From).To(HaveValue(Equal(entry + "pt_1")))
			Expect(renamed.Record).To(HaveValue(Equal(pt.ResourceID())))
			Expect(named(ctx, "pt_01")).
				To(HaveExactElements(HaveField("RawKey", pt.Key())))
			Expect(filesOf(ctx, &p)).To(Equal(unit.Files))
		})

		It("Should rename each channel that one text names", func(ctx SpecContext) {
			c.createChannel(ctx, "pt_2", telem.Float32T, feed, &p.Key, nil)
			sum := c.createChannel(ctx, "sum", telem.Float32T, feed, &p.Key,
				&calculation.Calculation{Expression: "return feed.pt_1 + feed.pt_2"})
			unit := applied(ctx, p)
			edit(unit.Files, file, `"pt_1"`, `"pt_01"`)
			edit(unit.Files, file, `"pt_2"`, `"pt_20"`)
			edit(unit.Files, file, "feed.pt_1 *", "feed.pt_01 *")
			edit(unit.Files, file, "feed.pt_1 + feed.pt_2", "feed.pt_01 + feed.pt_20")
			edit(unit.Files, file, `"feed.pt_1"`, `"feed.pt_01"`)
			edit(unit.Files, file, `"feed.pt_1"`, `"feed.pt_01"`)

			By("Refusing the file that still names the old path in its units")
			Expect(plan(ctx, unit, session.UnitOptions{})).Error().To(MatchError(
				file + ": channels.3.calculation.units.1.channel: " +
					`no channel is at "feed.pt_2": validation error`,
			))
			edit(unit.Files, file, `"feed.pt_2"`, `"feed.pt_20"`)
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{
				entry + "pt_01", entry + "pt_1_double", entry + "pt_20", entry + "sum",
			}))
			Expect(calculations(ctx)).To(HaveKeyWithValue(
				sum.Key(), "return feed.pt_01 + feed.pt_20",
			))
			Expect(filesOf(ctx, &p)).To(Equal(unit.Files))
		})

		It("Should name each channel that cannot take its new name", func(
			ctx SpecContext,
		) {
			c.createChannel(ctx, "pt_2", telem.Float32T, feed, &p.Key, nil)
			unit := applied(ctx, p)
			edit(unit.Files, file, `"pt_1_double"`, `"pt_1.double"`)
			edit(unit.Files, file, `"pt_2"`, `"pt_2.spare"`)
			Expect(plan(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(file+": channels.1.name: ")),
				MatchError(ContainSubstring(file+": channels.2.name: ")),
			))
		})

		It("Should keep the calculation of a renamed channel", func(ctx SpecContext) {
			unit := applied(ctx, p)
			edit(unit.Files, file, `"pt_1_double"`, `"pt_1_twice"`)
			res := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{entry + "pt_1_twice"}))
			Expect(named(ctx, "pt_1_twice")).To(BeEmpty())
			before := calculations(ctx)
			MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(named(ctx, "pt_1_twice")).
				To(HaveExactElements(HaveField("RawKey", double.Key())))
			Expect(calculations(ctx)).To(Equal(before))
			Expect(filesOf(ctx, &p)).To(Equal(unit.Files))
		})

		It("Should rename a calculation together with the channels that it reads", func(
			ctx SpecContext,
		) {
			reset := c.createChannel(
				ctx, "pt_1_reset", telem.BooleanT, feed, &p.Key, nil,
			)
			quad := c.createChannel(ctx, "pt_1_quad", telem.Float32T, feed, &p.Key,
				&calculation.Calculation{
					Expression: "return feed.pt_1_double * 2 + feed.pt_1",
					Primary:    new(pt.Key()),
					Operations: []calculation.Operation{{
						Variant: calculation.AvgOperation{
							Window: calculation.Window{Reset: new(reset.Key())},
						},
					}},
				})
			unit := applied(ctx, p)
			unit.Files[file] = strings.NewReplacer(
				`"pt_1`, `"pt_01`, "feed.pt_1", "feed.pt_01",
			).Replace(unit.Files[file])
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{
				entry + "pt_01", entry + "pt_01_double", entry + "pt_01_quad",
				entry + "pt_01_reset",
			}))
			Expect(res.Lines).To(HaveEach(SatisfyAll(
				HaveField("Change", impact.UnitChangeRename),
				HaveField("Side", impact.UnitSideFiles),
			)))
			Expect(calculations(ctx)).To(Equal(map[channel.Key]string{
				double.Key(): "return feed.pt_01 * 2",
				quad.Key():   "return feed.pt_01_double * 2 + feed.pt_01",
			}))
			Expect(filesOf(ctx, &p)).To(Equal(unit.Files))
		})

		DescribeTable("Should rename a calculation together with a channel in quotes",
			func(ctx SpecContext, from, reads, to, nowReads string) {
				c.createChannel(ctx, from, telem.Float32T, feed, &p.Key, nil)
				sum := c.createChannel(ctx, "sum", telem.Float32T, feed, &p.Key,
					&calculation.Calculation{Expression: "return 3 * " + reads})
				unit := applied(ctx, p)
				edit(unit.Files, file, `"`+from+`"`, `"`+to+`"`)
				edit(unit.Files, file, `"sum"`, `"total"`)
				edit(unit.Files, file, "3 * "+reads, "3 * "+nowReads)
				edit(unit.Files, file, `"feed.`+from+`"`, `"feed.`+to+`"`)
				res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
				Expect(linePaths(res)).To(ConsistOf(entry+to, entry+"total"))
				Expect(res.Lines).
					To(HaveEach(HaveField("Change", impact.UnitChangeRename)))
				Expect(calculations(ctx)).To(HaveKeyWithValue(
					sum.Key(), "return 3 * "+nowReads,
				))
			},
			Entry("before and after",
				"tank_1", "'feed.tank_1'", "tank_01", "'feed.tank_01'"),
			Entry("only after", "tank_1", "feed.tank_1", "tank_01", "'feed.tank_01'"),
			Entry("only before", "tank_1", "'feed.tank_1'", "tank_01", "feed.tank_01"),
		)

		It("Should rename a calculation that reads a renamed folder", func(
			ctx SpecContext,
		) {
			results := c.createGroup(ctx, group.Group{
				Name:   "results",
				Scope:  resource.TypeChannel,
				Parent: new(p.ResourceID()),
			})
			triple := c.createChannel(ctx, "triple", telem.Float32T, results, &p.Key,
				&calculation.Calculation{Expression: "return feed.pt_1 * 3"})
			unit := applied(ctx, p)
			unit.Files[standFolder+"/channels/supply/channels.json"] = strings.ReplaceAll(
				unit.Files[file],
				"feed.pt_1",
				"supply.pt_1",
			)
			delete(unit.Files, file)
			at := standFolder + "/channels/results/channels.json"
			edit(unit.Files, at, "feed.pt_1", "supply.pt_1")
			edit(unit.Files, at, "feed.pt_1", "supply.pt_1")
			edit(unit.Files, at, `"triple"`, `"pt_1_triple"`)
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(line(res, "channels/results/channels.json#pt_1_triple").Change).
				To(Equal(impact.UnitChangeRename))
			Expect(calculations(ctx)).To(HaveKeyWithValue(
				triple.Key(), "return supply.pt_1 * 3",
			))
		})

		It("Should not rename a calculation whose expression changed otherwise", func(
			ctx SpecContext,
		) {
			unit := applied(ctx, p)
			edit(unit.Files, file, `"pt_1"`, `"pt_01"`)
			edit(unit.Files, file, `"pt_1_double"`, `"pt_01_triple"`)
			edit(unit.Files, file, "feed.pt_1 * 2", "feed.pt_01 * 3")
			edit(unit.Files, file, `"feed.pt_1"`, `"feed.pt_01"`)
			res := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			Expect(line(res, entry+"pt_01").Change).
				To(Equal(impact.UnitChangeRename))
			Expect(line(res, entry+"pt_01_triple").Change).
				To(Equal(impact.UnitChangeCreate))
			Expect(line(res, entry+"pt_1_double").Change).
				To(Equal(impact.UnitChangeDelete))
		})

		It("Should send only the new description of a channel", func(
			ctx SpecContext,
		) {
			unit := applied(ctx, p)
			edit(unit.Files, file, `"Channel pt_1"`, `"Tank pressure"`)
			rec := &Recorder[channel.Key, channel.Action]{}
			DeferCleanup(c.Channel.Actions().OnChange(rec.Record))
			MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(rec.Snapshot()).To(HaveExactElements(SatisfyAll(
				HaveField("Key", pt.Key()),
				HaveField("Actions", HaveLen(1)),
			)))
		})

		DescribeTable("Should move a channel that a person pairs", func(
			ctx SpecContext,
			to, parent string,
		) {
			c.createChannel(ctx, "spare", telem.Float32T, feed, &p.Key, nil)
			spare := named(ctx, "spare")[0]
			unit := applied(ctx, p)
			at := standFolder + "/" + to
			unit.Files[at] = unit.Files[file]
			for _, name := range []string{"pt_1", "pt_1_double"} {
				remove(unit.Files, at, name)
			}
			remove(unit.Files, file, "spare")
			seen := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			Expect(line(seen, to+"#spare").Fits).To(ContainElement(entry + "spare"))
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{
				Picks: []impact.UnitPick{{
					Path: to + "#spare", From: new(entry + "spare"),
				}},
			}))
			Expect(linePaths(res)).To(ContainElement(to + "#spare"))
			Expect(line(res, to+"#spare").Change).To(Equal(impact.UnitChangeRename))
			moved := named(ctx, "spare")
			Expect(moved).To(HaveExactElements(HaveField("RawKey", spare.Key())))
			var in string
			if moved[0].Group != nil {
				var g group.Group
				Expect(c.Group.NewRetrieve().
					Where(group.MatchKeys(*moved[0].Group)).
					Entry(&g).
					Exec(ctx, c.db)).To(Succeed())
				in = g.Name
			}
			Expect(in).To(Equal(parent))
			Expect(moved[0].Project).To(HaveValue(Equal(p.Key)))
		},
			Entry("to another folder", "channels/supply/channels.json", "supply"),
			Entry("to the top of the project", "channels/channels.json", ""),
		)

		It("Should refuse a stored channel that becomes virtual", func(
			ctx SpecContext,
		) {
			c.createChannel(ctx, "spare", telem.Float32T, feed, &p.Key, nil)
			unit := applied(ctx, p)
			unit.Files[file] = regexp.MustCompile(
				`("name":\s*"spare"[^}]*"virtual":\s*)false`,
			).ReplaceAllString(unit.Files[file], "${1}true")
			Expect(unit.Files[file]).ToNot(Equal(unit.BaseFiles[file]))
			Expect(plan(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(file+": channels.2.virtual: ")),
			))
		})

		It("Should give a calculation the new type of its channel and its input", func(
			ctx SpecContext,
		) {
			unit := applied(ctx, p)
			unit.Files[file] = strings.ReplaceAll(
				unit.Files[file], `"float32"`, `"float64"`,
			)
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{
				entry + "pt_1", entry + "pt_1_double",
			}))
			for _, name := range []string{"pt_1", "pt_1_double"} {
				Expect(named(ctx, name)).
					To(HaveExactElements(HaveField("DataType", telem.Float64T)))
			}
			Expect(filesOf(ctx, &p)).To(Equal(unit.Files))
		})

		It("Should move the channels of a renamed folder", func(ctx SpecContext) {
			unit := applied(ctx, p)
			unit.Files[standFolder+"/channels/supply/channels.json"] = strings.ReplaceAll(
				unit.Files[file],
				"feed.pt_1",
				"supply.pt_1",
			)
			delete(unit.Files, file)
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{
				"channels/supply", "channels/supply/channels.json#pt_1_double",
			}))
			Expect(res.Lines[0].Change).To(Equal(impact.UnitChangeRename))
			Expect(named(ctx, "pt_1")).To(HaveExactElements(SatisfyAll(
				HaveField("RawKey", pt.Key()),
				HaveField("Group", HaveValue(Equal(feed.Key))),
			)))
			Expect(calculations(ctx)).To(HaveKeyWithValue(
				double.Key(), "return supply.pt_1 * 2",
			))
		})

		Context("with text that names a global channel", func() {
			var program arc.Arc
			textOf := func(ctx SpecContext) string {
				GinkgoHelper()
				var a arc.Arc
				Expect(c.Arc.NewRetrieve().
					Where(arc.MatchKeys(program.Base().Key)).
					Entry(&a).
					Exec(ctx, c.db)).To(Succeed())
				source, ok := a.Base().Source.Variant.(arc.TextSource)
				Expect(ok).To(BeTrue())
				return source.Text.Materialize().Raw
			}
			createProgram := func(ctx SpecContext, owner *project.Key) {
				GinkgoHelper()
				program = arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name:    "Watch",
					Project: owner,
					Source: arc.Source{Variant: arc.TextSource{
						Text: text.Text{Raw: "site.meter -> site.total\n"},
					}},
				}}}
				c.write(ctx, func(tx gorp.Tx) error {
					return c.Arc.NewWriter(tx).Create(ctx, &program)
				})
			}
			BeforeEach(func(ctx SpecContext) {
				site := c.createGroup(ctx, group.Group{
					Name: "site", Scope: resource.TypeChannel,
				})
				c.createChannel(ctx, "meter", telem.Float32T, site, nil, nil)
				c.createChannel(ctx, "total", telem.Float32T, site, nil, nil)
			})

			It("Should let the text of a project follow a rename", func(
				ctx SpecContext,
			) {
				createProgram(ctx, &p.Key)
				unit := appliedGlobal(ctx)
				edit(
					unit.Files, "channels/site/channels.json", `"meter"`, `"meter_kw"`,
				)
				MustSucceed(apply(ctx, unit, session.UnitOptions{}))
				Expect(textOf(ctx)).To(Equal("site.meter_kw -> site.total\n"))
			})

			It("Should let the text of a project follow a renamed folder", func(
				ctx SpecContext,
			) {
				createProgram(ctx, &p.Key)
				unit := appliedGlobal(ctx)
				unit.Files["channels/plant/channels.json"] = unit.Files["channels/site/channels.json"]
				delete(unit.Files, "channels/site/channels.json")
				res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
				Expect(linePaths(res)).To(Equal([]string{"channels/plant"}))
				Expect(textOf(ctx)).To(Equal("plant.meter -> plant.total\n"))
			})
		})

		It(
			"Should refuse the file of an Arc that names a channel by its old path",
			func(
				ctx SpecContext,
			) {
				c.write(ctx, func(tx gorp.Tx) error {
					return c.Arc.NewWriter(tx).Create(ctx, &arc.Arc{
						Variant: arc.AutomationArc{Base: arc.Base{
							Name:    "Watch",
							Project: &p.Key,
							Source: arc.Source{Variant: arc.TextSource{
								Text: text.Text{Raw: "feed.pt_1 -> feed.out\n"},
							}},
						}},
					})
				})
				unit := applied(ctx, p)
				edit(unit.Files, file, `"pt_1"`, `"pt_01"`)
				edit(unit.Files, file, "feed.pt_1 ", "feed.pt_01 ")
				edit(unit.Files, file, `"feed.pt_1"`, `"feed.pt_01"`)
				Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"arc/watch.json: the text names a channel by the path that it had",
					)),
				))
				edit(
					unit.Files,
					standFolder+"/arc/watch.arc",
					"feed.pt_1",
					"feed.pt_01",
				)
				MustSucceed(apply(ctx, unit, session.UnitOptions{}))
				Expect(filesOf(ctx, &p)).To(Equal(unit.Files))
			},
		)

		It("Should refuse a new type that an unchanged calculation does not hold", func(
			ctx SpecContext,
		) {
			unit := applied(ctx, p)
			edit(unit.Files, file, `"float32"`, `"float64"`)
			Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					file+": channels.1.data_type: "+
						"the expression gives float64, but the file says float32",
				)),
			))
		})

		It("Should refuse a file that names a channel whose entry is gone", func(
			ctx SpecContext,
		) {
			c.createChannel(ctx, "spare", telem.Float32T, feed, &p.Key, nil)
			spare := named(ctx, "spare")[0]
			l := defaults.Fill(log.Log{
				Name:    "Events",
				Project: &p.Key,
				Channels: []log.ChannelEntry{
					defaults.Fill(log.ChannelEntry{Channel: spare.Key()}),
				},
			})
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Log.NewWriter(tx).Create(ctx, &l)
			})
			unit := applied(ctx, p)
			remove(unit.Files, file, "spare")
			Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"logs/events.json: channels.0.channel: "+
						`no channel is at "feed.spare"`,
				)),
			))
		})

		It("Should send a client the file of each wrong link", func(ctx SpecContext) {
			names := []string{"spare", "stock"}
			entries := make([]log.ChannelEntry, len(names))
			for i, name := range names {
				ch := c.createChannel(ctx, name, telem.Float32T, feed, &p.Key, nil)
				entries[i] = defaults.Fill(log.ChannelEntry{Channel: ch.Key()})
			}
			logs := []log.Log{
				defaults.Fill(log.Log{
					Name: "Events", Project: &p.Key, Channels: entries,
				}),
				defaults.Fill(log.Log{
					Name: "Faults", Project: &p.Key, Channels: entries[:1],
				}),
			}
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Log.NewWriter(tx).CreateMany(ctx, &logs)
			})
			unit := applied(ctx, p)
			for _, name := range names {
				remove(unit.Files, file, name)
			}
			Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(
				WithTransform(overWire, SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(standFolder+"/logs/events.json: "+
						`channels.0.channel: no channel is at "feed.spare"`)),
					MatchError(ContainSubstring(standFolder+"/logs/events.json: "+
						`channels.1.channel: no channel is at "feed.stock"`)),
					MatchError(ContainSubstring(standFolder+"/logs/faults.json: "+
						`channels.0.channel: no channel is at "feed.spare"`)),
				)),
			)
		})

		It("Should send a client the file of each unknown field", func(
			ctx SpecContext,
		) {
			unit := applied(ctx, p)
			edit(unit.Files, file, `"float32"`, `"float32", "colour": 1, "size": 2`)
			Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(
				WithTransform(overWire, SatisfyAll(
					MatchError(ContainSubstring(file+": channels.0.colour: ")),
					MatchError(ContainSubstring(file+": channels.0.size: ")),
				)),
			)
		})

		It("Should send a client the folder whose new name is taken", func(
			ctx SpecContext,
		) {
			unit := applied(ctx, p)
			c.createGroup(ctx, group.Group{
				Name: "supply", Scope: resource.TypeChannel,
			})
			unit.Files[standFolder+"/channels/supply/channels.json"] = strings.Replace(
				unit.Files[file], "feed.pt_1", "supply.pt_1", 1,
			)
			delete(unit.Files, file)
			Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(
				WithTransform(overWire, SatisfyAll(
					MatchError(ContainSubstring("channels/supply: ")),
					MatchError(ContainSubstring("already exists in Global")),
				)),
			)
		})

		It("Should refuse a graph Arc that reads a channel whose entry is gone", func(
			ctx SpecContext,
		) {
			spare := c.createChannel(ctx, "spare", telem.Float32T, feed, &p.Key, nil)
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name:    "interlock",
				Project: &p.Key,
				Source: arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
					Nodes: graph.Nodes{{Key: "on"}},
					Inputs: map[string]msgpack.EncodedJSON{
						"on": {"type": "on", "channel": spare.Key()},
					},
				}}},
			}}}
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Arc.NewWriter(tx).Create(ctx, &a)
			})
			unit := applied(ctx, p)
			remove(unit.Files, file, "spare")
			Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					`arc/interlock.json: units.0.channel: no channel is at "feed.spare"`,
				)),
			))
		})

		DescribeTable("Should refuse a calculation that reads a channel whose entry "+
			"is gone", func(
			ctx SpecContext,
			expression, message string,
		) {
			unit := applied(ctx, p)
			remove(unit.Files, file, "pt_1")
			edit(unit.Files, file, "feed.pt_1 * 2", expression)
			Expect(plan(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(file+": channels.0.calculation"+message)),
			))
		},
			Entry("in a file with the same calculation", "feed.pt_1 * 2",
				`.expression: reads the channel of "channels/feed/channels.json#pt_1"`),
			Entry("in a file with a new expression", "feed.pt_1 * 3",
				`.units.0.channel: no channel is at "feed.pt_1"`),
		)

		It("Should refuse the token of a plan that counts other holders", func(
			ctx SpecContext,
		) {
			site := c.createGroup(ctx, group.Group{
				Name: "site", Scope: resource.TypeChannel,
			})
			spare := c.createChannel(ctx, "spare", telem.Float32T, site, nil, nil)
			unit := appliedGlobal(ctx)
			remove(unit.Files, "channels/site/channels.json", "spare")
			seen := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Log.NewWriter(tx).Create(ctx, new(defaults.Fill(log.Log{
					Name:    "Events",
					Project: &p.Key,
					Channels: []log.ChannelEntry{
						defaults.Fill(log.ChannelEntry{Channel: spare.Key()}),
					},
				})))
			})
			Expect(apply(ctx, unit, session.UnitOptions{Token: seen.Token})).
				Error().To(BeAssignableToTypeOf(impact.PlanChangedError{}))
		})

		It(
			"Should take the token of a plan with a new Arc that names a deleted channel",
			func(ctx SpecContext) {
				c.createChannel(ctx, "spare", telem.Float32T, feed, &p.Key, nil)
				source := createAutomation(ctx, c, p, "interlock")
				unit := applied(ctx, p)
				c.write(ctx, func(tx gorp.Tx) error {
					return c.Arc.NewWriter(tx).Delete(ctx, source)
				})
				for _, at := range []string{"/arc/interlock.json", "/arc/interlock.arc"} {
					delete(unit.BaseFiles, standFolder+at)
				}
				unit.Files[standFolder+"/arc/interlock.arc"] = "feed.spare -> feed.pt_1\n"
				remove(unit.Files, file, "spare")
				seen := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
				Expect(line(seen, "arc/interlock.json").Change).
					To(Equal(impact.UnitChangeCreate))
				Expect(line(seen, entry+"spare").Change).
					To(Equal(impact.UnitChangeDelete))
				Expect(seen.Holders.Entries).To(BeEmpty())
				MustSucceed(apply(ctx, unit, session.UnitOptions{Token: seen.Token}))
			},
		)

		It("Should delete a channel with no recorded data, and its calculation", func(
			ctx SpecContext,
		) {
			unit := applied(ctx, p)
			remove(unit.Files, file, "pt_1_double")
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{entry + "pt_1_double"}))
			Expect(res.Lines[0].Change).To(Equal(impact.UnitChangeDelete))
			Expect(named(ctx, "pt_1_double")).To(BeEmpty())
			Expect(calculations(ctx)).To(BeEmpty())
		})

		It("Should delete recorded data only when a person picks it", func(
			ctx SpecContext,
		) {
			spare := c.createChannel(
				ctx, "spare", telem.Float32T, feed, &p.Key, nil,
			)
			record(ctx, spare)
			unit := applied(ctx, p)
			remove(unit.Files, file, "spare")
			res := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			Expect(linePaths(res)).To(Equal([]string{entry + "spare"}))
			Expect(res.Lines[0].Change).To(Equal(impact.UnitChangeDelete))
			Expect(res.Lines[0].Choice).To(BeNil())
			Expect(apply(ctx, unit, session.UnitOptions{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					file+": channels.2: holds recorded data, "+
						"so a person must pick its delete",
				)),
			))
			MustSucceed(apply(ctx, unit, session.UnitOptions{
				Picks: []impact.UnitPick{{
					Path: entry + "spare", Choice: new(impact.UnitChoiceApply),
				}},
			}))
			Expect(named(ctx, "spare")).To(BeEmpty())
		})

		It("Should keep a recorded channel whose entry is gone when picked", func(
			ctx SpecContext,
		) {
			spare := c.createChannel(
				ctx, "spare", telem.Float32T, feed, &p.Key, nil,
			)
			record(ctx, spare)
			unit := applied(ctx, p)
			remove(unit.Files, file, "spare")
			res := MustSucceed(apply(ctx, unit, session.UnitOptions{
				Picks: []impact.UnitPick{{
					Path: entry + "spare", Choice: new(impact.UnitChoiceKeep),
				}},
			}))
			Expect(line(res, entry+"spare").Choice).
				To(HaveValue(Equal(impact.UnitChoiceKeep)))
			Expect(named(ctx, "spare")).
				To(HaveExactElements(HaveField("RawKey", spare.Key())))
		})

		It("Should ask for the one recorded channel of a file that is gone", func(
			ctx SpecContext,
		) {
			spare := c.createChannel(
				ctx, "spare", telem.Float32T, feed, &p.Key, nil,
			)
			record(ctx, spare)
			unit := applied(ctx, p)
			delete(unit.Files, file)
			res := MustSucceed(plan(ctx, unit, session.UnitOptions{}))
			Expect(line(res, entry+"spare").Choice).To(BeNil())
			for _, name := range []string{"pt_1", "pt_1_double"} {
				Expect(line(res, entry+name).Choice).
					To(HaveValue(Equal(impact.UnitChoiceApply)))
			}
			MustSucceed(apply(ctx, unit, session.UnitOptions{
				Picks: []impact.UnitPick{{
					Path: entry + "spare", Choice: new(impact.UnitChoiceApply),
				}},
			}))
			Expect(filesOf(ctx, &p)).To(Equal(unit.Files))
		})
	})

	Describe("Find", func() {
		all := func(project.Key) bool { return true }
		// unitQuery asks for the project of a tree with one project.
		unitQuery := func(folder, name string) session.UnitQuery {
			return session.UnitQuery{
				Path: folder, Projects: map[string]string{folder: name},
			}
		}
		It("Should find a project by the folder of its last apply", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			applied(ctx, p)
			found := MustSucceed(applier.Find(
				ctx, c.db, unitQuery(standFolder, "Renamed in the files"), all,
			))
			Expect(found.Project).To(HaveValue(Equal(p.Key)))
			Expect(found.Commit.Hash).To(Equal(firstCommit))
		})

		It("Should find a project by its name", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			found := MustSucceed(
				applier.Find(ctx, c.db, unitQuery("projects/a", "Stand 3"), all),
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
				applier.Find(ctx, c.db, unitQuery("projects/a", "Stand 4"), all),
			)
			Expect(found).To(Equal(session.FoundUnit{Candidates: []project.Key{p.Key}}))
		})

		It("Should offer both when the folder and the name disagree", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			applied(ctx, p)
			named := c.createProject(ctx, "Stand 4")
			found := MustSucceed(applier.Find(
				ctx, c.db, unitQuery(standFolder, "Stand 4"), all,
			))
			Expect(found).To(Equal(session.FoundUnit{
				Candidates: []project.Key{p.Key, named.Key},
			}))
		})

		It("Should return the last commit of the project that a person picks", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			applied(ctx, p)
			q := unitQuery("projects/a", "Stand 4")
			q.Pick = &p.Key
			found := MustSucceed(applier.Find(ctx, c.db, q, all))
			Expect(found.Project).To(HaveValue(Equal(p.Key)))
			Expect(found.Candidates).To(BeEmpty())
			Expect(found.Commit.Hash).To(Equal(firstCommit))
			Expect(applier.Find(ctx, c.db, q, func(project.Key) bool { return false })).
				Error().To(MatchError(query.ErrNotFound))
		})

		It("Should pass over a project with the name whose files are in another folder",
			func(ctx SpecContext) {
				p := c.createProject(ctx, "Stand 3")
				applied(ctx, p)
				found := MustSucceed(applier.Find(
					ctx, c.db, session.UnitQuery{
						Path: "projects/a",
						Projects: map[string]string{
							"projects/a": "Stand 3", standFolder: "Stand 4",
						},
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
					ctx, c.db, unitQuery(standFolder, name), all,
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
			Expect(applier.Find(
				ctx,
				c.db,
				unitQuery(standFolder, "Stand 3"),
				func(project.Key) bool { return false },
			)).To(Equal(session.FoundUnit{}))
		})

		It(
			"Should return the last commit of the global records",
			func(ctx SpecContext) {
				Expect(
					applier.Find(ctx, c.db, session.UnitQuery{}, all),
				).To(Equal(session.FoundUnit{}))
				MustSucceed(apply(ctx, session.Unit{
					Files: filesOf(ctx, nil), Commit: firstCommit,
				}, session.UnitOptions{}))
				found := MustSucceed(applier.Find(ctx, c.db, session.UnitQuery{}, all))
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
				Expect(applier.Find(ctx, c.db, session.UnitQuery{
					Path: "projects/a", Projects: projects,
				}, all)).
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
