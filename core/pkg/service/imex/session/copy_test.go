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
	"maps"
	"regexp"
	"slices"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/labjack/device"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/schematic/symbol"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	servicetext "github.com/synnaxlabs/synnax/pkg/service/text"
	"github.com/synnaxlabs/x/curve"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// createPages makes two schematics in owner that open each other, and returns the
// first one.
func createPages(
	ctx SpecContext, on core, owner *project.Key,
) schematic.Schematic {
	GinkgoHelper()
	pair := []schematic.Schematic{
		{Key: uuid.New(), Name: "Overview", Project: owner},
		{Key: uuid.New(), Name: "Detail", Project: owner},
	}
	on.write(ctx, func(tx gorp.Tx) error {
		for i := range pair {
			ref := defaults.Fill(schematic.OffPageReferenceNodeConfig{})
			ref.Page = schematic.Page{
				Type: schematic.PageTypeSchematic, Key: pair[1-i].Key.String(),
			}
			pair[i].Nodes = []schematic.Node{{
				Key: "page", Config: schematic.NodeConfig{Variant: ref},
			}}
			err := on.Schematic.NewWriter(tx).Create(ctx, &pair[i])
			if err != nil {
				return err
			}
		}
		return nil
	})
	return pair[0]
}

func copierOf(c core) *session.Copier {
	GinkgoHelper()
	return MustSucceed(session.NewCopier(session.CopierConfig{
		ImEx:        c.ImEx,
		Retention:   c.Retention,
		Channel:     c.Channel,
		Calculation: c.Calculation,
		Resource:    c.Resource,
		Project:     c.Project,
		Group:       c.Group,
		Arc:         c.Arc,
		Task:        c.Task,
	}))
}

var _ = Describe("Copier", func() {
	var c core
	BeforeEach(func(ctx SpecContext) { c = openCore(ctx) })
	export := func(ctx SpecContext, of core, key project.Key) map[string]string {
		GinkgoHelper()
		files, _ := MustSucceed2(copierOf(of).Export(ctx, of.db, key, nil))
		return contents(files)
	}
	create := func(
		ctx SpecContext,
		to core,
		files map[string]string,
		opts session.CopyOptions,
	) (session.Copy, error) {
		GinkgoHelper()
		copier := copierOf(to)
		read := MustSucceed(copier.ReadProject(ctx, files))
		var out session.Copy
		err := to.db.WithTx(ctx, func(tx gorp.Tx) (err error) {
			out, err = copier.CreateProject(ctx, tx, read, opts)
			return err
		})
		return out, err
	}
	createChannel := func(ctx SpecContext, to core, name string) channel.Key {
		GinkgoHelper()
		ch := channel.Channel{Name: name, DataType: telem.Uint8T, Virtual: true}
		to.write(ctx, func(tx gorp.Tx) error {
			return to.Channel.NewWriter(tx).Create(ctx, &ch)
		})
		return ch.Key()
	}
	createDevice := func(ctx SpecContext, on core) device.Device {
		GinkgoHelper()
		dev := device.Device{
			Rack:       embeddedRack,
			Name:       "T7",
			Serial:     470010001,
			Connection: device.ConnectionUSB,
			Model:      device.ModelT7,
		}
		on.write(ctx, func(tx gorp.Tx) error {
			return on.LabJack.Devices.NewWriter(tx).Create(ctx, &dev)
		})
		return dev
	}
	createPlot := func(
		ctx SpecContext,
		name string,
		owner project.Key,
		in *group.Key,
		named color.Key,
	) lineplot.LinePlot {
		GinkgoHelper()
		p := defaults.Fill(lineplot.LinePlot{
			Name:    name,
			Project: &owner,
			Group:   in,
			Rules: []lineplot.Rule{{
				Key:   "limit",
				Label: "Limit",
				Axis:  lineplot.AxisKeyY1,
				Color: &color.Ref{Variant: color.NamedRef{Key: named}},
			}},
		})
		c.write(ctx, func(tx gorp.Tx) error {
			return c.LinePlot.NewWriter(tx).Create(ctx, &p)
		})
		return p
	}
	// createStand makes a project with a record of each kind of folder, and returns it
	// with the global color that its line plot names.
	createStand := func(ctx SpecContext) (project.Project, color.Named) {
		GinkgoHelper()
		var (
			p      = c.createProject(ctx, "Stand 3")
			alarms = c.createGroup(ctx, group.Group{
				Name: "Alarms", Scope: resource.TypeColor,
			})
			views = c.createGroup(ctx, group.Group{
				Name: "Feed System", Parent: new(p.ResourceID()),
			})
			red  = c.createColor(ctx, "Alarm red", &alarms.Key, nil)
			plot = createPlot(ctx, "Pressure", p.Key, &views.Key, red.Key)
			a    = arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name:    "interlock",
				Project: &p.Key,
				Source: arc.Source{Variant: arc.TextSource{
					Text: text.Text{Raw: "x := 1\n"},
				}},
			}}}
		)
		c.createColor(ctx, "Unused", &alarms.Key, nil)
		c.write(ctx, func(tx gorp.Tx) error {
			w := c.Arc.NewWriter(tx)
			if err := w.Create(ctx, &a); err != nil {
				return err
			}
			root := *a.Base().Folder
			d := folder.Folder{Name: "Feed", Project: &p.Key}
			if err := w.CreateFolder(ctx, &d, root); err != nil {
				return err
			}
			if err := w.Move(ctx, root, d.Key, a.ResourceID()); err != nil {
				return err
			}
			if _, err := w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{
				Rack: new(embeddedRack), AutoStart: new(true),
			}); err != nil {
				return err
			}
			return c.Panel.NewWriter(tx).Create(ctx, &panel.Panel{
				Name:    "Operations",
				Project: &p.Key,
				Root: panel.Node{Variant: panel.LeafNode{Tabs: []panel.Tab{{
					Variant: panel.ResourceTab{
						Key: uuid.New(), Resource: plot.ResourceID(),
					},
				}}}},
			})
		})
		return p, red
	}

	// createShown makes a project with one panel, which shows a global task that uses a
	// global ICD, and a global Arc.
	createShown := func(ctx SpecContext) project.Project {
		GinkgoHelper()
		p := c.createProject(ctx, "Stand 3")
		field := icd.JSONField{Variant: icd.FloatJSONField{}}
		field.SetBase(icd.JSONBaseField{
			Key: uuid.New(), Name: "value", Scale: 1, Pointer: "/value",
		})
		meter := icd.ICD{Name: "Flow meter", Messages: []icd.Message{{
			Key:  uuid.New(),
			Name: "Value",
			Payload: icd.Payload{Variant: icd.JSONPayload{
				Fields: []icd.JSONField{field},
			}},
		}}}
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name: "interlock",
			Source: arc.Source{Variant: arc.TextSource{
				Text: text.Text{Raw: "x := 1\n"},
			}},
		}}}
		c.write(ctx, func(tx gorp.Tx) error {
			if err := c.ICD.NewWriter(tx).Create(ctx, &meter); err != nil {
				return err
			}
			read := task.Task{
				Name: "Read flow",
				Type: "websocket_read",
				Config: msgpack.EncodedJSON{"entries": []any{map[string]any{
					"key": "entry-1",
					"icd": meter.Key,
					"messages": []any{map[string]any{
						"message": meter.Messages[0].Key, "bindings": []any{},
					}},
				}}},
			}
			if err := c.Task.NewWriter(tx).Create(ctx, &read); err != nil {
				return err
			}
			if err := c.Arc.NewWriter(tx).Create(ctx, &a); err != nil {
				return err
			}
			var tabs []panel.Tab
			for _, id := range []resource.ID{read.ResourceID(), a.ResourceID()} {
				tabs = append(tabs, panel.Tab{Variant: panel.ResourceTab{
					Key: uuid.New(), Resource: id,
				}})
			}
			return c.Panel.NewWriter(tx).Create(ctx, &panel.Panel{
				Name:    "Operations",
				Project: &p.Key,
				Root:    panel.Node{Variant: panel.LeafNode{Tabs: tabs}},
			})
		})
		return p
	}

	// createPanel makes a panel in owner with a tab for each of shown.
	createPanel := func(ctx SpecContext, owner project.Key, shown ...resource.ID) {
		GinkgoHelper()
		tabs := make([]panel.Tab, len(shown))
		for i, id := range shown {
			tabs[i].Variant = panel.ResourceTab{Key: uuid.New(), Resource: id}
		}
		c.write(ctx, func(tx gorp.Tx) error {
			return c.Panel.NewWriter(tx).Create(ctx, &panel.Panel{
				Name:    "Operations",
				Project: &owner,
				Root:    panel.Node{Variant: panel.LeafNode{Tabs: tabs}},
			})
		})
	}

	Describe("NewCopier", func() {
		It("Should name each missing service", func() {
			Expect(session.NewCopier()).Error().To(SatisfyAll(
				MatchError(ContainSubstring("imex")),
				MatchError(ContainSubstring("channel")),
				MatchError(ContainSubstring("calculation")),
				MatchError(ContainSubstring("resource")),
				MatchError(ContainSubstring("project")),
				MatchError(ContainSubstring("group")),
				MatchError(ContainSubstring("arc")),
				MatchError(ContainSubstring("task")),
			))
		})
	})

	Describe("Export", func() {
		It("Should hold the project and only the global records that it uses", func(
			ctx SpecContext,
		) {
			p, red := createStand(ctx)
			files, shown := MustSucceed2(copierOf(c).Export(ctx, c.db, p.Key, nil))
			Expect(paths(files)).To(Equal([]string{
				"colors/alarms/colors.json",
				"colors/alarms/folder.json",
				"projects/stand 3/arc/feed/folder.json",
				"projects/stand 3/arc/feed/interlock.arc",
				"projects/stand 3/arc/feed/interlock.json",
				"projects/stand 3/lineplots/feed system/folder.json",
				"projects/stand 3/lineplots/feed system/pressure.json",
				"projects/stand 3/panels/operations.json",
				"projects/stand 3/project.json",
				"synnax.json",
				"text-styles/heading.json",
				"text-styles/note.json",
			}))
			Expect(contents(files)["colors/alarms/colors.json"]).To(SatisfyAll(
				ContainSubstring("Alarm red"), Not(ContainSubstring("Unused")),
			))
			Expect(shown).To(ContainElements(
				p.ResourceID(), red.ResourceID(), group.ResourceID(*red.Group),
			))
		})

		It("Should hold the records that a carried record names", func(
			ctx SpecContext,
		) {
			var (
				p   = c.createProject(ctx, "Stand 3")
				red = c.createColor(ctx, "Alarm red", nil, nil)
				es  = []enumeration.Enumeration{{
					Name: "Valve state",
					Entries: []enumeration.Entry{{
						Key:   "open",
						Value: 1,
						Name:  "Open",
						Color: &color.Ref{Variant: color.NamedRef{Key: red.Key}},
					}},
				}}
			)
			c.write(ctx, func(tx gorp.Tx) error {
				if err := c.Enumeration.NewWriter(tx).CreateMany(ctx, es); err != nil {
					return err
				}
				sym := defaults.Fill(
					symbol.Symbol{Name: "Ball valve", Data: symbol.Spec{
						Drawing: symbol.Drawing{Variant: symbol.SVGDrawing{
							Markup: `<svg xmlns="http://www.w3.org/2000/svg"/>`,
						}},
						States: []symbol.State{{Variant: symbol.EnumerationState{
							Key:         "active",
							Name:        "Active",
							Enumeration: &es[0].Key,
							Match:       symbol.Matcher{Variant: symbol.ExactMatcher{}},
						}}},
					}},
				)
				if err := c.Schematic.Symbol.NewWriter(tx).Create(
					ctx, &sym,
				); err != nil {
					return err
				}
				return c.Schematic.NewWriter(tx).Create(ctx, &schematic.Schematic{
					Name:    "Overview",
					Project: &p.Key,
					Nodes: []schematic.Node{{
						Key: "valve",
						Config: defaults.Fill(schematic.NodeConfig{
							Variant: schematic.SymbolNodeConfig{Spec: symbol.Ref{
								Variant: symbol.CustomRef{Key: sym.Key},
							}},
						}),
					}},
				})
			})
			Expect(lo.Keys(export(ctx, c, p.Key))).To(ContainElements(
				"colors/colors.json",
				"enumerations/valve state.json",
				"symbols/ball valve.json",
			))
		})

		It(
			"Should hold a global task and Arc that a panel shows, and the ICD of the task",
			func(ctx SpecContext) {
				p := createShown(ctx)
				Expect(slices.Sorted(maps.Keys(export(ctx, c, p.Key)))).To(Equal(
					[]string{
						"arc/interlock.arc",
						"arc/interlock.json",
						"icds/flow meter.json",
						"projects/stand 3/panels/operations.json",
						"projects/stand 3/project.json",
						"synnax.json",
						"tasks/read flow.json",
					},
				))
			},
		)

		It("Should hold a global view that a panel shows, and each page that it opens",
			func(ctx SpecContext) {
				p := c.createProject(ctx, "Stand 3")
				overview := createPages(ctx, c, nil)
				shown := defaults.Fill(log.Log{Name: "Pressures"})
				c.write(ctx, func(tx gorp.Tx) error {
					w := c.Log.NewWriter(tx)
					if err := w.Create(ctx, &shown); err != nil {
						return err
					}
					return w.Create(ctx, new(defaults.Fill(log.Log{Name: "Unused"})))
				})
				createPanel(ctx, p.Key, overview.ResourceID(), shown.ResourceID())
				Expect(slices.Sorted(maps.Keys(export(ctx, c, p.Key)))).To(Equal(
					[]string{
						"logs/pressures.json",
						"projects/stand 3/panels/operations.json",
						"projects/stand 3/project.json",
						"schematics/detail.json",
						"schematics/overview.json",
						"synnax.json",
						"text-styles/label.json",
					},
				))
			},
		)

		It("Should return not found for a project that does not exist", func(
			ctx SpecContext,
		) {
			Expect(copierOf(c).Export(ctx, c.db, uuid.New(), nil)).Error().
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("CreateProject", func() {
		It("Should copy each scale of the project and no global one", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			line := curve.Curve{Variant: curve.LinearCurve{Slope: 125}}
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Scale.NewWriter(tx).CreateMany(ctx, []scale.Scale{
					{Name: "TC-12", Curve: line},
					{
						Name:       "PT-104",
						Curve:      line,
						Calibrated: new(telem.TimeStamp(20454 * telem.Day)),
						Project:    &p.Key,
					},
				})
			})
			files := export(ctx, c, p.Key)
			Expect(slices.Sorted(maps.Keys(files))).To(Equal([]string{
				"projects/stand 3/project.json",
				"projects/stand 3/scales/pt-104.json",
				"synnax.json",
			}))
			next := openCore(ctx)
			made := MustSucceed(create(ctx, next, files, session.CopyOptions{}))
			Expect(export(ctx, next, made.Project.Key)).To(Equal(files))
		})

		It("Should copy each text style of the project and no global one", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			own := []servicetext.Style{
				{Name: "Banner", Size: 24, Weight: 700, Project: &p.Key},
			}
			c.write(ctx, func(tx gorp.Tx) error {
				w := c.Text.NewWriter(tx)
				if err := w.CreateMany(ctx, []servicetext.Style{
					{Name: "Caption", Size: 10, Weight: 400},
				}); err != nil {
					return err
				}
				if err := w.CreateMany(ctx, own); err != nil {
					return err
				}
				return c.Log.NewWriter(tx).Create(ctx, new(defaults.Fill(log.Log{
					Name:    "Events",
					Project: &p.Key,
					TextStyle: servicetext.Ref{
						Variant: servicetext.NamedRef{Key: own[0].Key},
					},
				})))
			})
			files := export(ctx, c, p.Key)
			Expect(slices.Sorted(maps.Keys(files))).To(Equal([]string{
				"projects/stand 3/logs/events.json",
				"projects/stand 3/project.json",
				"projects/stand 3/text-styles/banner.json",
				"synnax.json",
			}))
			next := openCore(ctx)
			made := MustSucceed(create(ctx, next, files, session.CopyOptions{}))
			Expect(export(ctx, next, made.Project.Key)).To(Equal(files))
		})

		It("Should copy a global text style that the project uses, and keep a built-in",
			func(ctx SpecContext) {
				p := c.createProject(ctx, "Stand 3")
				caption := []servicetext.Style{{Name: "Caption", Size: 10, Weight: 400}}
				label := MustBeOK(lo.Find(
					servicetext.Builtins(),
					func(s servicetext.Style) bool { return s.Name == "Label" },
				))
				c.write(ctx, func(tx gorp.Tx) error {
					w := c.Text.NewWriter(tx)
					if err := w.CreateMany(ctx, caption); err != nil {
						return err
					}
					if err := w.Apply(ctx, label.Key, servicetext.NewSetAction(
						servicetext.SetPayload{Path: []string{"size"}, Value: 20},
					)); err != nil {
						return err
					}
					logs := c.Log.NewWriter(tx)
					for name, key := range map[string]servicetext.Key{
						"Events": caption[0].Key, "Alarms": label.Key,
					} {
						if err := logs.Create(ctx, new(defaults.Fill(log.Log{
							Name:    name,
							Project: &p.Key,
							TextStyle: servicetext.Ref{
								Variant: servicetext.NamedRef{Key: key},
							},
						}))); err != nil {
							return err
						}
					}
					return nil
				})
				next := openCore(ctx)
				made := MustSucceed(create(
					ctx, next, export(ctx, c, p.Key), session.CopyOptions{},
				))
				Expect(made.Kept).To(Equal([]session.Kept{{
					File: "text-styles/label.json",
					Type: resource.TypeTextStyle,
					Name: "Label",
				}}))
				var styles []servicetext.Style
				Expect(next.Text.NewRetrieve().
					Entries(&styles).
					Exec(ctx, next.db)).To(Succeed())
				Expect(styles).To(HaveLen(len(servicetext.Builtins()) + 1))
				Expect(styles).To(ContainElements(
					SatisfyAll(
						HaveField("Name", "Caption"),
						HaveField("Project", HaveValue(Equal(made.Project.Key))),
					),
					SatisfyAll(
						HaveField("Key", label.Key),
						HaveField("Size", label.Size),
					),
				))
			},
		)

		It("Should refuse a link to a text style that no file holds", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			banner := []servicetext.Style{
				{Name: "Banner", Size: 24, Weight: 700, Project: &p.Key},
			}
			c.write(ctx, func(tx gorp.Tx) error {
				if err := c.Text.NewWriter(tx).CreateMany(ctx, banner); err != nil {
					return err
				}
				return c.Log.NewWriter(tx).Create(ctx, new(defaults.Fill(log.Log{
					Name:    "Events",
					Project: &p.Key,
					TextStyle: servicetext.Ref{
						Variant: servicetext.NamedRef{Key: banner[0].Key},
					},
				})))
			})
			files := export(ctx, c, p.Key)
			const file = "projects/stand 3/text-styles/banner.json"
			Expect(files).To(HaveKey(file))
			delete(files, file)
			Expect(create(
				ctx, openCore(ctx), files, session.CopyOptions{},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("projects/stand 3/logs/events.json")),
				MatchError(ContainSubstring(`no text_style is at "Banner"`)),
			))
		})

		It("Should make each record on an empty Core, with every link", func(
			ctx SpecContext,
		) {
			p, _ := createStand(ctx)
			files := export(ctx, c, p.Key)
			next := openCore(ctx)
			made := MustSucceed(create(ctx, next, files, session.CopyOptions{}))
			Expect(made.Project.Name).To(Equal("Stand 3"))
			Expect(made.Records).To(HaveLen(4))
			Expect(made.Kept).To(BeEmpty())
			const program = "projects/stand 3/arc/feed/interlock.json"
			Expect(made.Unmatched).To(Equal([]session.Unmatched{{
				File: program, Path: []string{"task"}, Type: resource.TypeRack,
			}}))
			// No new Arc has a task.
			files[program] = regexp.MustCompile(`,"task":{[^}]*}`).
				ReplaceAllString(files[program], "")
			Expect(files[program]).ToNot(ContainSubstring("auto_start"))
			// The color is a record of the new project, so its file moves there.
			want := make(map[string]string, len(files))
			for at, content := range files {
				if strings.HasPrefix(at, "colors/") {
					at = "projects/stand 3/" + at
				}
				want[at] = content
			}
			Expect(export(ctx, next, made.Project.Key)).To(Equal(want))
		})

		It("Should send a client the file of a project whose name is taken", func(
			ctx SpecContext,
		) {
			p, _ := createStand(ctx)
			files := export(ctx, c, p.Key)
			Expect(create(ctx, c, files, session.CopyOptions{})).Error().To(
				WithTransform(overWire, MatchError(ContainSubstring(
					"projects/stand 3/project.json: name: ",
				))),
			)
		})

		It("Should use a global record that the Core has, and tell when it differs",
			func(ctx SpecContext) {
				p, _ := createStand(ctx)
				files := export(ctx, c, p.Key)
				Expect(
					MustSucceed(
						create(ctx, c, files, session.CopyOptions{RenameIfTaken: true}),
					).Kept,
				).To(BeEmpty())
				at := "colors/alarms/colors.json"
				changed := strings.Replace(files[at], "#ff0000", "#00ff00", 1)
				Expect(changed).ToNot(Equal(files[at]))
				files[at] = changed
				made := MustSucceed(
					create(ctx, c, files, session.CopyOptions{RenameIfTaken: true}),
				)
				Expect(made.Project.Name).To(Equal("Stand 3 (2)"))
				Expect(made.Kept).To(Equal([]session.Kept{{
					File: at, Type: resource.TypeColor, Name: "Alarms.Alarm red",
				}}))
				Expect(made.Records).To(HaveLen(3))
				var colors []color.Named
				Expect(c.Color.NewRetrieve().
					Where(color.MatchNames("Alarm red")).
					Entries(&colors).Exec(ctx, c.db)).To(Succeed())
				Expect(colors).To(ConsistOf(HaveField("Project", BeNil())))
			})

		DescribeTable("Should use the built-in color of this Core when it has another "+
			"name on one of the two Cores",
			func(ctx SpecContext, renameHere bool) {
				series := color.Builtins()[0]
				rename := func(on core) {
					GinkgoHelper()
					on.write(ctx, func(tx gorp.Tx) error {
						_, err := on.Color.NewWriter(tx).Apply(
							ctx, series.Key, color.NewSetAction(color.SetPayload{
								Path: []string{"name"}, Value: "LOX",
							}),
						)
						return err
					})
				}
				p := c.createProject(ctx, "Stand 3")
				createPlot(ctx, "Pressure", p.Key, nil, series.Key)
				next := openCore(ctx)
				name := "Series 1"
				if renameHere {
					rename(next)
				} else {
					rename(c)
					name = "LOX"
				}
				made := MustSucceed(create(
					ctx, next, export(ctx, c, p.Key), session.CopyOptions{},
				))
				Expect(made.Kept).To(Equal([]session.Kept{{
					File: "colors/series/colors.json",
					Type: resource.TypeColor,
					Name: "Series." + name,
				}}))
				Expect(made.Records).To(HaveLen(1))
				var plot lineplot.LinePlot
				Expect(next.LinePlot.NewRetrieve().
					Where(lineplot.MatchProjects(made.Project.Key)).
					Entry(&plot).Exec(ctx, next.db)).To(Succeed())
				Expect(plot.Rules[0].Color).To(HaveValue(Equal(
					color.Ref{Variant: color.NamedRef{Key: series.Key}},
				)))
			},
			Entry("this Core", true),
			Entry("the Core of the files", false),
		)

		It("Should make two schematics that open each other", func(ctx SpecContext) {
			p := c.createProject(ctx, "Stand 3")
			createPages(ctx, c, &p.Key)
			files := export(ctx, c, p.Key)
			next := openCore(ctx)
			made := MustSucceed(create(ctx, next, files, session.CopyOptions{}))
			Expect(made.Records).To(HaveLen(2))
			Expect(made.Unmatched).To(BeEmpty())
			Expect(export(ctx, next, made.Project.Key)).To(Equal(files))
		})

		It("Should link the schematics of a copy that get a free name", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			createPages(ctx, c, &p.Key)
			files := export(ctx, c, p.Key)
			next := openCore(ctx)
			createPages(ctx, next, nil)
			made := MustSucceed(create(ctx, next, files, session.CopyOptions{}))
			out := export(ctx, next, made.Project.Key)
			Expect(out["projects/stand 3/schematics/overview (1).json"]).
				To(ContainSubstring(`"key":"Detail (1)"`))
			Expect(out["projects/stand 3/schematics/detail (1).json"]).
				To(ContainSubstring(`"key":"Overview (1)"`))
		})

		It("Should make each global view a record of the new project", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			createPanel(ctx, p.Key, createPages(ctx, c, nil).ResourceID())
			next := openCore(ctx)
			made := MustSucceed(create(
				ctx, next, export(ctx, c, p.Key), session.CopyOptions{},
			))
			out := export(ctx, next, made.Project.Key)
			Expect(out).To(SatisfyAll(
				HaveKey("projects/stand 3/schematics/overview.json"),
				HaveKey("projects/stand 3/schematics/detail.json"),
				HaveKeyWithValue(
					"projects/stand 3/panels/operations.json",
					ContainSubstring(
						`"resource":{"type":"schematic","key":"Overview"}`,
					),
				),
			))
		})

		It("Should leave out the page of a global schematic that is in a project", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			overview := createPages(ctx, c, &p.Key)
			c.write(ctx, func(tx gorp.Tx) error {
				// A schematic keeps its pages when it leaves its project.
				_, err := c.Schematic.NewWriter(tx).Apply(ctx, overview.Key,
					schematic.NewRemoveAction(schematic.RemovePayload{Key: "project"}))
				return err
			})
			made := MustSucceed(create(
				ctx, openCore(ctx), export(ctx, c, p.Key), session.CopyOptions{},
			))
			Expect(made.Records).To(HaveLen(2))
			Expect(made.Unmatched).To(Equal([]session.Unmatched{{
				File: "schematics/overview.json",
				Path: []string{"nodes", "0", "config", "page"},
				Type: resource.TypeSchematic,
				Name: "Detail",
			}}))
		})

		It("Should list a link once for a schematic that also opens another", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			detail := schematic.Schematic{Name: "Detail", Project: &p.Key}
			site := schematic.Schematic{Name: "Site"}
			overview := schematic.Schematic{Name: "Overview", Project: &p.Key}
			c.write(ctx, func(tx gorp.Tx) error {
				w := c.Schematic.NewWriter(tx)
				for _, s := range []*schematic.Schematic{&detail, &site} {
					if err := w.Create(ctx, s); err != nil {
						return err
					}
					ref := defaults.Fill(schematic.OffPageReferenceNodeConfig{})
					ref.Page = schematic.Page{
						Type: schematic.PageTypeSchematic, Key: s.Key.String(),
					}
					overview.Nodes = append(overview.Nodes, schematic.Node{
						Key: s.Name, Config: schematic.NodeConfig{Variant: ref},
					})
				}
				if err := w.Create(ctx, &overview); err != nil {
					return err
				}
				_, err := w.Apply(ctx, overview.Key, schematic.NewRemoveAction(
					schematic.RemovePayload{Key: "project"},
				))
				return err
			})
			createPanel(ctx, p.Key, overview.ResourceID())
			next := openCore(ctx)
			made := MustSucceed(create(
				ctx, next, export(ctx, c, p.Key), session.CopyOptions{},
			))
			Expect(made.Unmatched).To(Equal([]session.Unmatched{{
				File: "schematics/overview.json",
				Path: []string{"nodes", "0", "config", "page"},
				Type: resource.TypeSchematic,
				Name: "Detail",
			}}))
			Expect(export(ctx, next, made.Project.Key)).To(HaveKeyWithValue(
				"projects/stand 3/schematics/overview.json",
				ContainSubstring(`"key":"Site"`),
			))
		})

		It("Should give a folder and a record a free name when a global one holds it, "+
			"and keep each link",
			func(ctx SpecContext) {
				p := c.createProject(ctx, "Stand 3")
				alarms := c.createGroup(ctx, group.Group{
					Name: "Alarms", Scope: resource.TypeColor,
				})
				red := c.createColor(ctx, "Alarm red", &alarms.Key, nil)
				ice := c.createColor(ctx, "Ice", nil, &p.Key)
				createPlot(ctx, "Pressure", p.Key, nil, red.Key)
				createPlot(ctx, "Flow", p.Key, nil, ice.Key)
				next := openCore(ctx)
				next.createGroup(ctx, group.Group{
					Name: "Alarms", Scope: resource.TypeColor,
				})
				next.createColor(ctx, "Ice", nil, nil)
				made := MustSucceed(create(
					ctx, next, export(ctx, c, p.Key), session.CopyOptions{},
				))
				Expect(made.Kept).To(BeEmpty())
				copied := export(ctx, next, made.Project.Key)
				Expect(copied).To(HaveKeyWithValue(
					"projects/stand 3/lineplots/pressure.json",
					ContainSubstring(`"Alarms (1).Alarm red"`),
				))
				Expect(copied).To(HaveKeyWithValue(
					"projects/stand 3/lineplots/flow.json",
					ContainSubstring(`"Ice (1)"`),
				))
			})

		It("Should copy a global record that the importer cannot retrieve", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			red := c.createColor(ctx, "Alarm red", nil, nil)
			series := color.Builtins()[0]
			createPlot(ctx, "Pressure", p.Key, nil, red.Key)
			createPlot(ctx, "Flow", p.Key, nil, series.Key)
			made := MustSucceed(create(
				ctx, c, export(ctx, c, p.Key), session.CopyOptions{
					RenameIfTaken: true,
					Retrievable: func(id resource.ID) bool {
						return id != red.ResourceID() && id != series.ResourceID()
					},
				},
			))
			Expect(made.Kept).To(BeEmpty())
			var colors []color.Named
			Expect(c.Color.NewRetrieve().
				Where(color.MatchProjects(made.Project.Key)).
				Entries(&colors).Exec(ctx, c.db)).To(Succeed())
			Expect(colors).To(ConsistOf(
				HaveField("Name", "Alarm red (1)"), HaveField("Name", "Series 1"),
			))
			var plots []lineplot.LinePlot
			Expect(c.LinePlot.NewRetrieve().
				Where(lineplot.MatchProjects(made.Project.Key)).
				Entries(&plots).Exec(ctx, c.db)).To(Succeed())
			used := lo.Map(plots, func(l lineplot.LinePlot, _ int) color.Ref {
				return *l.Rules[0].Color
			})
			Expect(used).To(ConsistOf(lo.Map(colors, func(n color.Named, _ int) any {
				return color.Ref{Variant: color.NamedRef{Key: n.Key}}
			})...))
		})

		It("Should refuse an Arc folder whose name a global Arc holds", func(
			ctx SpecContext,
		) {
			p, _ := createStand(ctx)
			next := openCore(ctx)
			next.write(ctx, func(tx gorp.Tx) error {
				return next.Arc.NewWriter(tx).Create(ctx, &arc.Arc{
					Variant: arc.AutomationArc{Base: arc.Base{
						Name:   "Feed",
						Source: arc.Source{Variant: arc.TextSource{}},
					}},
				})
			})
			Expect(create(
				ctx, next, export(ctx, c, p.Key), session.CopyOptions{},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("arc/feed/interlock.json")),
				MatchError(ContainSubstring(
					`name: an Arc named "Feed" already exists`,
				)),
			))
		})

		It(
			"Should make the task and the Arc that a panel shows only when the Core has "+
				"none",
			func(ctx SpecContext) {
				files := export(ctx, c, createShown(ctx).Key)
				opts := session.CopyOptions{RenameIfTaken: true}
				beside := MustSucceed(create(ctx, c, files, opts))
				Expect(beside.Kept).To(BeEmpty())
				Expect(beside.Unmatched).To(BeEmpty())
				Expect(beside.Records).To(ConsistOf(
					HaveField("Type", resource.TypePanel),
				))
				next := openCore(ctx)
				made := MustSucceed(create(ctx, next, files, opts))
				Expect(made.Unmatched).To(BeEmpty())
				copied := export(ctx, next, made.Project.Key)
				for at, content := range files {
					if !strings.HasPrefix(at, "projects/") && at != "synnax.json" {
						at = "projects/stand 3/" + at
					}
					Expect(copied).To(HaveKeyWithValue(at, content))
				}
			},
		)

		It("Should refuse a taken project name", func(ctx SpecContext) {
			p, _ := createStand(ctx)
			Expect(create(ctx, c, export(ctx, c, p.Key), session.CopyOptions{})).
				Error().To(MatchError(ContainSubstring(
				"projects/stand 3/project.json: name",
			)))
		})

		It("Should bring the global modules that the Arcs of the project import", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			write := func(owner *project.Key, name, raw string) {
				GinkgoHelper()
				base := arc.Base{Name: name, Project: owner, Source: arc.Source{
					Variant: arc.TextSource{Text: text.Text{Raw: raw}},
				}}
				a := arc.Arc{Variant: arc.ModuleArc{Base: base}}
				if owner != nil {
					a = arc.Arc{Variant: arc.AutomationArc{Base: base}}
				}
				c.write(ctx, func(tx gorp.Tx) error {
					return c.Arc.NewWriter(tx).Create(ctx, &a)
				})
			}
			write(nil, "units", "export func one() i64 { return 1 }")
			write(nil, "utils",
				"import units\n\nexport func f() i64 { return units.one() }",
			)
			write(nil, "other", "export func f() i64 { return 1 }")
			write(&p.Key, "interlock",
				"import utils\n\nfunc g() i64 { return utils.f() }",
			)
			files := export(ctx, c, p.Key)
			Expect(slices.Sorted(maps.Keys(files))).To(Equal([]string{
				"arc/units.arc",
				"arc/units.json",
				"arc/utils.arc",
				"arc/utils.json",
				"projects/stand 3/arc/interlock.arc",
				"projects/stand 3/arc/interlock.json",
				"projects/stand 3/project.json",
				"synnax.json",
			}))
			// Git can check a file out with the line breaks of Windows.
			windows := maps.Clone(files)
			for _, at := range []string{"arc/units.arc", "arc/utils.arc"} {
				windows[at] = strings.ReplaceAll(files[at], "\n", "\r\n")
			}
			Expect(windows).ToNot(Equal(files))
			Expect(MustSucceed(create(
				ctx, c, windows, session.CopyOptions{RenameIfTaken: true},
			)).Kept).To(BeEmpty())
			next := openCore(ctx)
			made := MustSucceed(create(ctx, next, files, session.CopyOptions{}))
			var copied arc.Arc
			Expect(next.Arc.NewRetrieve().
				Where(arc.And(
					arc.MatchProjects(made.Project.Key), arc.MatchNames("interlock"),
				)).
				Entry(&copied).Exec(ctx, next.db)).To(Succeed())
			MustSucceed(next.Arc.CompileProgram(ctx, copied.Base().Key))
			hidden, _ := MustSucceed2(copierOf(c).Export(
				ctx, c.db, p.Key, func(id resource.ID) bool {
					return id.Type != resource.TypeArc
				},
			))
			Expect(paths(hidden)).ToNot(ContainElement(HavePrefix("arc/")))
		})

		It("Should link a task to a device by name, or list the link", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			t := task.Task{
				Name:    "Read",
				Type:    "labjack_read",
				Project: &p.Key,
				Config: msgpack.EncodedJSON{
					"device":      createDevice(ctx, c).Key.String(),
					"sample_rate": 100,
					"stream_rate": 25,
				},
			}
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Task.NewWriter(tx).Create(ctx, &t)
			})
			files := export(ctx, c, p.Key)
			copyTo := func(next core) (session.Copy, any) {
				GinkgoHelper()
				made := MustSucceed(create(ctx, next, files, session.CopyOptions{}))
				var copied task.Task
				Expect(next.Task.NewRetrieve().
					Where(task.MatchProjects(made.Project.Key)).
					Entry(&copied).Exec(ctx, next.db)).To(Succeed())
				return made, copied.Config["device"]
			}

			made, linked := copyTo(openCore(ctx))
			Expect(made.Unmatched).To(Equal([]session.Unmatched{{
				File: "projects/stand 3/tasks/read.json",
				Path: []string{"device"},
				Type: resource.TypeLabjackDevice,
				Name: "T7",
			}}))
			Expect(linked).To(BeNil())

			next := openCore(ctx)
			dev := createDevice(ctx, next)
			made, linked = copyTo(next)
			Expect(made.Unmatched).To(BeEmpty())
			Expect(linked).To(Equal(dev.Key.String()))
		})

		Describe("auto start", func() {
			// createRead makes a task that reads dev, in the project p or in Global
			// when p is nil.
			createRead := func(
				ctx SpecContext,
				on core,
				p *project.Key,
				name string,
				dev device.Key,
				autoStart bool,
			) {
				GinkgoHelper()
				on.write(ctx, func(tx gorp.Tx) error {
					return on.Task.NewWriter(tx).Create(ctx, &task.Task{
						Name:    name,
						Type:    "labjack_read",
						Project: p,
						Config: msgpack.EncodedJSON{
							"device":      dev.String(),
							"sample_rate": 100,
							"stream_rate": 25,
							"auto_start":  autoStart,
						},
					})
				})
			}
			// startOf returns whether each task of the project p has auto start on, by
			// its name.
			startOf := func(ctx SpecContext, on core, p project.Key) map[string]any {
				GinkgoHelper()
				var tasks []task.Task
				Expect(on.Task.NewRetrieve().
					Where(task.MatchProjects(p)).
					Entries(&tasks).
					Exec(ctx, on.db)).To(Succeed())
				out := make(map[string]any, len(tasks))
				for _, t := range tasks {
					out[t.Name] = t.Config["auto_start"]
				}
				return out
			}
			// stand is a project whose tasks "Read" and "Watch" have auto start on, and
			// whose task "Check" does not, all on one device.
			var stand project.Project
			BeforeEach(func(ctx SpecContext) {
				stand = c.createProject(ctx, "Stand 3")
				dev := createDevice(ctx, c)
				createRead(ctx, c, &stand.Key, "Read", dev.Key, true)
				createRead(ctx, c, &stand.Key, "Watch", dev.Key, true)
				createRead(ctx, c, &stand.Key, "Check", dev.Key, false)
			})
			read, watch := session.Starting{File: "projects/stand 3/tasks/read.json"},
				session.Starting{File: "projects/stand 3/tasks/watch.json"}

			It("Should stay on for the tasks of a Core whose device has no other", func(
				ctx SpecContext,
			) {
				next := openCore(ctx)
				createRead(ctx, next, nil, "Idle", createDevice(ctx, next).Key, false)
				made := MustSucceed(create(
					ctx, next, export(ctx, c, stand.Key), session.CopyOptions{},
				))
				Expect(made.Starting).To(ConsistOf(read, watch))
				Expect(startOf(ctx, next, made.Project.Key)).To(Equal(map[string]any{
					"Read": true, "Watch": true, "Check": false,
				}))
			})

			It("Should stay on for a task with no device on this Core", func(
				ctx SpecContext,
			) {
				next := openCore(ctx)
				made := MustSucceed(create(
					ctx, next, export(ctx, c, stand.Key), session.CopyOptions{},
				))
				Expect(made.Starting).To(ConsistOf(read, watch))
			})

			It("Should turn off when a task of this Core starts on the device", func(
				ctx SpecContext,
			) {
				made := MustSucceed(create(
					ctx,
					c,
					export(ctx, c, stand.Key),
					session.CopyOptions{RenameIfTaken: true},
				))
				Expect(made.Starting).To(ConsistOf(
					SatisfyAll(
						HaveField("File", read.File),
						HaveField("Off", BeTrue()),
						HaveField("Device.Name", "T7"),
						HaveField("Device.ID.Type", resource.TypeLabjackDevice),
					),
					SatisfyAll(
						HaveField("File", watch.File),
						HaveField("Off", BeTrue()),
						HaveField("Device.Name", "T7"),
					),
				))
				Expect(startOf(ctx, c, made.Project.Key)).To(Equal(map[string]any{
					"Read": false, "Watch": false, "Check": false,
				}))
				Expect(startOf(ctx, c, stand.Key)).To(HaveKeyWithValue("Read", true))
			})
		})

		It("Should list no Arc whose file has a null task", func(ctx SpecContext) {
			p, _ := createStand(ctx)
			files := export(ctx, c, p.Key)
			at := "projects/stand 3/arc/feed/interlock.json"
			Expect(files[at]).To(MatchRegexp(`"task":\s*\{`))
			files[at] = regexp.MustCompile(`"task":\s*\{[^}]*\}`).
				ReplaceAllString(files[at], `"task":null`)
			Expect(MustSucceed(create(
				ctx, openCore(ctx), files, session.CopyOptions{},
			)).Unmatched).To(BeEmpty())
		})

		It("Should tell when the text beside a global Arc differs", func(
			ctx SpecContext,
		) {
			files := export(ctx, c, createShown(ctx).Key)
			Expect(files["arc/interlock.arc"]).To(Equal("x := 1\n"))
			files["arc/interlock.arc"] = "x := 2\n"
			Expect(MustSucceed(create(
				ctx, c, files, session.CopyOptions{RenameIfTaken: true},
			)).Kept).To(Equal([]session.Kept{{
				File: "arc/interlock.json", Type: resource.TypeArc, Name: "interlock",
			}}))
		})

		It("Should name the field of each path that names no channel", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			for _, name := range []string{"valve_1", "valve_2"} {
				t := task.Task{
					Name:    "Read " + name,
					Type:    "modbus_read",
					Project: &p.Key,
					Config: msgpack.EncodedJSON{"channels": []any{map[string]any{
						"key":     "valve",
						"type":    "coil",
						"address": 1,
						"channel": createChannel(ctx, c, name),
					}}},
				}
				c.write(ctx, func(tx gorp.Tx) error {
					return c.Task.NewWriter(tx).Create(ctx, &t)
				})
			}
			next := openCore(ctx)
			Expect(create(
				ctx, next, export(ctx, c, p.Key), session.CopyOptions{},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"projects/stand 3/tasks/read valve_1.json: channels.0.channel: "+
						`no channel is at "valve_1"`,
				)),
				MatchError(ContainSubstring(
					"projects/stand 3/tasks/read valve_2.json: channels.0.channel: "+
						`no channel is at "valve_2"`,
				)),
			))
			var projects []project.Project
			Expect(next.Project.NewRetrieve().Entries(&projects).Exec(ctx, next.db)).
				To(Succeed())
			Expect(projects).ToNot(ContainElement(HaveField("Name", "Stand 3")))
		})

		It("Should name each channel of a log and a line plot that is not there", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			key := createChannel(ctx, c, "valve_1")
			l := defaults.Fill(log.Log{
				Name:    "Events",
				Project: &p.Key,
				Channels: []log.ChannelEntry{
					defaults.Fill(log.ChannelEntry{Channel: key}),
				},
			})
			plot := defaults.Fill(lineplot.LinePlot{
				Name:     "Valves",
				Project:  &p.Key,
				Channels: lineplot.Channels{Y1: []channel.Key{key}},
			})
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Log.NewWriter(tx).Create(ctx, &l)
			})
			c.write(ctx, func(tx gorp.Tx) error {
				return c.LinePlot.NewWriter(tx).Create(ctx, &plot)
			})
			next := openCore(ctx)
			Expect(create(
				ctx, next, export(ctx, c, p.Key), session.CopyOptions{},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"projects/stand 3/logs/events.json: channels.0.channel: "+
						`no channel is at "valve_1"`,
				)),
				MatchError(ContainSubstring(
					"projects/stand 3/lineplots/valves.json: channels.y1.0: "+
						`no channel is at "valve_1"`,
				)),
				MatchError(ContainSubstring(
					"projects/stand 3/lineplots/valves.json: lines.0.y_channel: "+
						`no channel is at "valve_1"`,
				)),
			))
		})

		It("Should name each graph Arc that reads a channel that is not there", func(
			ctx SpecContext,
		) {
			p := c.createProject(ctx, "Stand 3")
			key := createChannel(ctx, c, "valve_1")
			for _, name := range []string{"interlock", "purge"} {
				a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name:    name,
					Project: &p.Key,
					Source: arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
						Nodes: graph.Nodes{{Key: "on"}},
						Inputs: map[string]msgpack.EncodedJSON{
							"on": {"type": "on", "channel": key},
						},
					}}},
				}}}
				c.write(ctx, func(tx gorp.Tx) error {
					return c.Arc.NewWriter(tx).Create(ctx, &a)
				})
			}
			next := openCore(ctx)
			Expect(create(
				ctx, next, export(ctx, c, p.Key), session.CopyOptions{},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					`projects/stand 3/arc/interlock.json: units.0.channel: `+
						`no channel is at "valve_1"`,
				)),
				MatchError(ContainSubstring(
					`projects/stand 3/arc/purge.json: units.0.channel: `+
						`no channel is at "valve_1"`,
				)),
			))
		})

		It("Should leave out a tab with a record of another project, which the export "+
			"lists",
			func(ctx SpecContext) {
				lab := c.createProject(ctx, "Lab")
				p := c.createProject(ctx, "Stand 3")
				red := c.createColor(ctx, "Alarm red", nil, nil)
				bench := createPlot(ctx, "Bench", lab.Key, nil, red.Key)
				key := uuid.New()
				view := panel.Panel{
					Name:    "Operations",
					Project: &lab.Key,
					Root: panel.Node{Variant: panel.LeafNode{Tabs: []panel.Tab{
						{Variant: panel.ResourceTab{
							Key: key, Resource: bench.ResourceID(),
						}},
						{Variant: panel.ViewTab{Key: uuid.New(), Type: "docs"}},
					}}},
				}
				c.write(ctx, func(tx gorp.Tx) error {
					w := c.Panel.NewWriter(tx)
					if err := w.Create(ctx, &view); err != nil {
						return err
					}
					// A panel keeps its tabs when it moves into another project.
					return w.Apply(ctx, view.Key, panel.NewSetAction(panel.SetPayload{
						Path: []string{"project"}, Value: p.Key,
					}))
				})
				files, _ := MustSucceed2(copierOf(c).Export(ctx, c.db, p.Key, nil))
				Expect(files).To(ContainElement(SatisfyAll(
					HaveField("Path", "projects/stand 3/panels/operations.json"),
					HaveField("Unnamed", ConsistOf(
						HaveField("Target", bench.ResourceID()),
					)),
				)))
				next := openCore(ctx)
				made := MustSucceed(create(
					ctx, next, contents(files), session.CopyOptions{},
				))
				Expect(made.Unmatched).To(BeEmpty())
				Expect(export(ctx, next, made.Project.Key)).To(HaveKeyWithValue(
					"projects/stand 3/panels/operations.json",
					SatisfyAll(
						ContainSubstring("docs"), Not(ContainSubstring(key.String())),
					),
				))
			})

		It("Should name each record that cannot be made", func(ctx SpecContext) {
			p, red := createStand(ctx)
			createPlot(ctx, "Flow", p.Key, nil, red.Key)
			files := export(ctx, c, p.Key)
			delete(files, "colors/alarms/colors.json")
			Expect(
				create(ctx, openCore(ctx), files, session.CopyOptions{}),
			).Error().
				To(SatisfyAll(
					MatchError(ContainSubstring("lineplots/flow.json")),
					MatchError(ContainSubstring("lineplots/feed system/pressure.json")),
					MatchError(ContainSubstring(`no color is at "Alarms.Alarm red"`)),
				))
		})
	})

	Describe("ReadProject", func() {
		var files map[string]string
		BeforeEach(func(ctx SpecContext) {
			p, _ := createStand(ctx)
			files = export(ctx, c, p.Key)
		})
		const (
			plot = "projects/stand 3/lineplots/feed system/pressure.json"
			root = "projects/stand 3/"
		)

		It("Should pass over a file that is no part of a tree", func(ctx SpecContext) {
			files["README.md"] = "# Stand 3"
			files["projects/stand 3/arc/NOTES.md"] = "Notes"
			files[".github/workflows/plan.json"] = "{"
			Expect(copierOf(c).ReadProject(ctx, files)).ToNot(BeZero())
		})

		DescribeTable("Should refuse",
			func(ctx SpecContext, change func(), message string) {
				change()
				Expect(copierOf(c).ReadProject(ctx, files)).Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(message)),
				))
			},
			Entry("files with no format", func() {
				delete(files, "synnax.json")
			}, "a tree needs a synnax.json file"),
			Entry("a newer format", func() {
				files["synnax.json"] = `{"format": 99}`
			}, "synnax.json: format: format 99 is newer than this Core"),
			Entry("no project", func() {
				maps.DeleteFunc(files, func(at, _ string) bool {
					return strings.HasPrefix(at, root)
				})
			}, "a copy holds one project, and the files hold 0"),
			Entry("two projects", func() {
				files["projects/lab/project.json"] = strings.ReplaceAll(
					files[root+"project.json"], "Stand 3", "Lab",
				)
			}, "a copy holds one project, and the files hold 2"),
			Entry("a project folder with no project file", func() {
				delete(files, root+"project.json")
			}, "folder projects/stand 3 has no project.json"),
			Entry("a project file of another type", func() {
				files[root+"project.json"] = `{"version":4,"type":"log","name":"A"}`
			}, `project.json: type: must be "project"`),
			Entry("a project file at a newer version", func() {
				files[root+"project.json"] = `{"version":99,"type":"project","name":"A"}`
			}, "and the file has version 99"),
			Entry("a project with no name", func() {
				files[root+"project.json"] = `{"version":4,"type":"project"}`
			}, "project.json: name: required"),
			Entry("a file that is not JSON", func() {
				files[plot] = "{"
			}, plot+": file: invalid file"),
			Entry("a record with no name", func() {
				files[plot] = strings.Replace(files[plot], `"name":"Pressure",`, "", 1)
			}, plot+": name: required"),
			Entry("a file in the folder of another type", func() {
				files[root+"logs/pressure.json"] = files[plot]
			}, "folder logs holds files of type log, and this file is a lineplot"),
			Entry("a folder that no tree has", func() {
				files[root+"plots/pressure.json"] = files[plot]
			}, "plots/pressure.json: a tree has no such file or folder"),
			Entry("the file of a device, which no copy reads", func() {
				files[root+"devices/mod1.json"] = `{"type":"ni_device","name":"Mod 1"}`
			}, "devices/mod1.json: a copy holds no device, and this file is a ni_device"),
			Entry("a name for the folder of a type", func() {
				files[root+"lineplots/folder.json"] = `{"name":"Plots"}`
			}, "only a folder of records can have a name"),
			Entry("a folder with an empty name", func() {
				files[root+"lineplots/feed system/folder.json"] = `{}`
			}, "folder.json: name: required"),
			Entry("the text of an Arc with no file beside it", func() {
				delete(files, root+"arc/feed/interlock.json")
			}, "interlock.arc: needs a .json file beside it"),
			Entry("two records with one name in a folder", func() {
				files[root+"lineplots/feed system/other.json"] = files[plot]
			}, `holds a lineplot with the name "Pressure" too`),
			Entry("a global record that no copy brings", func() {
				files["labels/hot.json"] = `{"version":2,"type":"label","name":"A"}`
			}, "labels/hot.json: a copy holds no label outside the project"),
			Entry("a record of a type that no project holds", func() {
				files[root+"labels/hot.json"] = `{"version":2,"type":"label","name":"A"}`
			}, "labels/hot.json: a project holds no label"),
		)

		It("Should name each wrong file", func(ctx SpecContext) {
			files[plot] = files[root+"project.json"]
			files[root+"panels/operations.json"] = "{"
			Expect(copierOf(c).ReadProject(ctx, files)).Error().To(
				WithTransform(overWire, SatisfyAll(
					MatchError(ContainSubstring(plot+": type: no importer registered")),
					MatchError(ContainSubstring(root+"panels/operations.json: ")),
				)),
			)
		})
	})
})
