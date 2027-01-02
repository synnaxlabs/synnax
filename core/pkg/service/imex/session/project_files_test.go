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
	"fmt"
	"path"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/lineplot"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/table"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/service/video"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// contents returns the content of each of files by its path.
func contents(files []session.TreeFile) map[string]string {
	GinkgoHelper()
	out := texts(lo.Filter(files, func(f session.TreeFile, _ int) bool {
		return f.Text == nil
	}))
	for _, f := range files {
		if f.Text != nil {
			out[f.Path] = *f.Text
		}
	}
	return out
}

// directory returns the Arc folder of owner with name directly below the root. It
// makes one when there is none.
func (c core) directory(
	ctx SpecContext,
	tx gorp.Tx,
	name string,
	owner resource.ID,
) resource.ID {
	GinkgoHelper()
	var all []folder.Folder
	Expect(c.Arc.NewFolderRetrieve().Entries(&all).Exec(ctx, tx)).To(Succeed())
	root, _ := lo.Find(all, func(d folder.Folder) bool { return d.Parent == nil })
	d, ok := lo.Find(all, func(d folder.Folder) bool { return d.Name == name })
	if !ok {
		d = folder.Folder{
			Name: name, Project: new(MustSucceed(project.KeyFromResourceID(owner))),
		}
		Expect(c.Arc.NewWriter(tx).CreateFolder(ctx, &d, root.Key)).To(Succeed())
	}
	return d.ResourceID()
}

var _ = Describe("Project files", func() {
	var (
		c    core
		proj project.Project
	)
	BeforeEach(func(ctx SpecContext) {
		c = openCore(ctx)
		proj = c.createProject(ctx, "Stand 3")
	})
	createChannel := func(
		ctx SpecContext,
		to core,
		name string,
		owner *project.Key,
	) channel.Key {
		GinkgoHelper()
		ch := channel.Channel{
			Name: name, DataType: telem.Uint8T, Virtual: true, Project: owner,
		}
		to.write(ctx, func(tx gorp.Tx) error {
			return to.Channel.NewWriter(tx).Create(ctx, &ch)
		})
		return ch.Key()
	}

	Describe("Header", func() {
		header := func(ctx SpecContext, owner resource.ID) session.TreeFile {
			GinkgoHelper()
			return MustSucceed(session.NewTree(
				ctx, c.ImEx, c.Channel, c.Resource, c.db, nil, owner,
			).Header())
		}

		It("Should hold the format of the tree for the global records", func(
			ctx SpecContext,
		) {
			file := header(ctx, resource.ID{})
			Expect(texts([]session.TreeFile{file})).
				To(Equal(map[string]string{"synnax.json": `{"format":1}`}))
			Expect(file.Records).To(BeEmpty())
		})

		It("Should hold the true name of a project", func(ctx SpecContext) {
			file := header(ctx, proj.ResourceID())
			Expect(texts([]session.TreeFile{file})).To(Equal(map[string]string{
				"projects/stand 3/project.json": `{"version":4,"type":"project",` +
					`"name":"Stand 3"}`,
			}))
			Expect(file.Records).To(Equal([]resource.ID{proj.ResourceID()}))
		})

		It("Should return not found for a project that does not exist", func(
			ctx SpecContext,
		) {
			tree := session.NewTree(
				ctx, c.ImEx, c.Channel, c.Resource, c.db, nil,
				project.ResourceID(uuid.New()),
			)
			Expect(tree.Header()).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Tasks", func() {
		createRead := func(
			ctx SpecContext,
			name string,
			ch channel.Key,
			owner *project.Key,
		) {
			GinkgoHelper()
			t := task.Task{
				Name:    name,
				Type:    "modbus_read",
				Project: owner,
				Config: msgpack.EncodedJSON{"channels": []any{map[string]any{
					"key": "valve", "type": "coil", "address": 1, "channel": ch,
				}}},
			}
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Task.NewWriter(tx).Create(ctx, &t)
			})
		}

		It("Should make each task of a file in the project of its folder", func(
			ctx SpecContext,
		) {
			createRead(ctx, "DAQ Read",
				createChannel(ctx, c, "valve_1", &proj.Key), &proj.Key)
			createRead(ctx, "Site Read", createChannel(ctx, c, "valve_2", nil), nil)
			inProject := c.files(ctx, proj.ResourceID(), nil, resource.TypeTask)
			global := c.files(ctx, resource.ID{}, nil, resource.TypeTask)
			Expect(paths(inProject)).To(HaveLen(1))
			Expect(paths(inProject)[0]).To(HaveSuffix("/tasks/daq read.json"))
			Expect(paths(global)).To(Equal([]string{"tasks/site read.json"}))

			next := openCore(ctx)
			nextProj := next.createProject(ctx, "Stand 3")
			createChannel(ctx, next, "valve_1", &nextProj.Key)
			createChannel(ctx, next, "valve_2", nil)
			next.apply(ctx, inProject, nextProj.ResourceID(), resource.TypeTask)
			next.apply(ctx, global, resource.ID{}, resource.TypeTask)
			Expect(texts(next.files(
				ctx, nextProj.ResourceID(), nil, resource.TypeTask,
			))).To(Equal(texts(inProject)))
			Expect(texts(next.files(ctx, resource.ID{}, nil, resource.TypeTask))).
				To(Equal(texts(global)))
		})

		DescribeTable("Should keep the channel for the raw readings of an input", func(
			ctx SpecContext, name, inFile string,
		) {
			rawChannel := func(to core) channel.Key {
				GinkgoHelper()
				if name == "" {
					return 0
				}
				return createChannel(ctx, to, name, nil)
			}
			t := task.Task{
				Name: "Site Read",
				Type: "modbus_read",
				Config: msgpack.EncodedJSON{"channels": []any{map[string]any{
					"key": "flow", "type": "holding_register", "address": 5,
					"raw": map[string]any{"channel": rawChannel(c)},
				}}},
			}
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Task.NewWriter(tx).Create(ctx, &t)
			})
			files := c.files(ctx, resource.ID{}, nil, resource.TypeTask)
			Expect(texts(files)).To(HaveKeyWithValue(
				"tasks/site read.json", ContainSubstring(inFile),
			))

			next := openCore(ctx)
			// The channel gets another key on this Core.
			createChannel(ctx, next, "valve_1", nil)
			raw := rawChannel(next)
			next.apply(ctx, files, resource.ID{}, resource.TypeTask)
			var got task.Task
			Expect(next.Task.NewRetrieve().
				Where(task.MatchNames("Site Read")).
				Entry(&got).
				Exec(ctx, next.db)).To(Succeed())
			Expect(got.Config["channels"]).To(ConsistOf(HaveKeyWithValue(
				"raw", HaveKeyWithValue("channel", BeNumerically("==", raw)),
			)))
		},
			Entry("by its path", "flow_raw", `"raw":{"channel":"flow_raw"}`),
			Entry("when it does not exist yet", "", `"raw":{"channel":0}`),
		)

		Describe("Alerts", func() {
			setStatus := func(ctx SpecContext, to core) {
				GinkgoHelper()
				to.write(ctx, func(tx gorp.Tx) error {
					return to.Status.NewWriter(tx).Set(ctx, &status.Status[any]{
						Key:     "fridge",
						Name:    "Fridge pump",
						Variant: status.VariantSuccess,
						Time:    telem.Now(),
					})
				})
			}
			var files []session.TreeFile
			BeforeEach(func(ctx SpecContext) {
				setStatus(ctx, c)
				t := task.Task{
					Name: "Alerts",
					Type: pagerduty.AlertTaskType,
					Config: msgpack.EncodedJSON{"alerts": []any{map[string]any{
						"key": "a1", "status": "fridge",
					}}},
				}
				c.write(ctx, func(tx gorp.Tx) error {
					return c.Task.NewWriter(tx).Create(ctx, &t)
				})
				files = c.files(ctx, resource.ID{}, nil, resource.TypeTask)
			})

			It("Should keep the key of the status that an alert watches", func(
				ctx SpecContext,
			) {
				Expect(texts(files)).To(HaveKeyWithValue(
					"tasks/alerts.json", ContainSubstring(`"status":"fridge"`),
				))
				Expect(files[0].Unnamed).To(BeEmpty())

				next := openCore(ctx)
				setStatus(ctx, next)
				next.apply(ctx, files, resource.ID{}, resource.TypeTask)
				Expect(texts(next.files(ctx, resource.ID{}, nil, resource.TypeTask))).
					To(Equal(texts(files)))
			})

			It("Should clear a status that the Core does not have", func(
				ctx SpecContext,
			) {
				next := openCore(ctx)
				next.apply(ctx, files, resource.ID{}, resource.TypeTask)
				Expect(texts(next.files(ctx, resource.ID{}, nil, resource.TypeTask))).
					To(HaveKeyWithValue(
						"tasks/alerts.json", ContainSubstring(`"status":""`),
					))
			})
		})

		It("Should have no file for the task of an Arc", func(ctx SpecContext) {
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name: "interlock", Source: arc.Source{Variant: arc.TextSource{}},
			}}}
			c.write(ctx, func(tx gorp.Tx) error {
				if err := c.Arc.NewWriter(tx).Create(ctx, &a); err != nil {
					return err
				}
				return c.Task.NewWriter(tx).Create(ctx, &task.Task{
					Name:   "interlock",
					Type:   arctask.Type,
					Config: msgpack.EncodedJSON{"arc_key": a.Base().Key.String()},
				})
			})
			Expect(c.files(ctx, resource.ID{}, nil, resource.TypeTask)).To(BeEmpty())
		})
	})

	Describe("Arcs", func() {
		create := func(ctx SpecContext, a arc.Arc, in ...string) arc.Key {
			GinkgoHelper()
			b := a.Base()
			c.write(ctx, func(tx gorp.Tx) error {
				w := c.Arc.NewWriter(tx)
				if err := w.Create(ctx, &a); err != nil {
					return err
				}
				if len(in) == 0 {
					return nil
				}
				d := folder.Folder{Name: in[0], Project: b.Project}
				if err := w.CreateFolder(ctx, &d, *a.Base().Folder); err != nil {
					return err
				}
				return w.Move(ctx, *a.Base().Folder, d.Key, a.ResourceID())
			})
			return a.Base().Key
		}
		// applyArcs writes files, the files of the Arcs of owner, to to. It makes the
		// directory that holds a file when to has none with its name.
		applyArcs := func(
			ctx SpecContext, to core, files []session.TreeFile, owner resource.ID,
		) {
			GinkgoHelper()
			sources, names := make(map[string]*string), make(map[string]string)
			for _, f := range files {
				if f.Text != nil {
					sources[strings.TrimSuffix(f.Path, ".arc")+".json"] = f.Text
				}
				if path.Base(f.Path) == imex.FolderFilename {
					names[path.Dir(f.Path)] = f.Envelope.Name
				}
			}
			for _, f := range files {
				if len(f.Records) == 0 || f.Text != nil {
					continue
				}
				opts := imex.ImportOptions{
					Filename: path.Base(f.Path),
					Parent:   owner,
					Rack:     embeddedRack.ResourceID(),
				}
				to.write(ctx, func(tx gorp.Tx) error {
					if at := path.Dir(f.Path); path.Base(at) != "arc" {
						name, ok := names[at]
						if !ok {
							name = path.Base(at)
						}
						opts.Folder = to.directory(ctx, tx, name, owner)
					}
					_, err := session.ApplyImport(
						ctx,
						to.ImEx,
						to.Channel,
						to.Resource,
						to.Status,
						alamos.Instrumentation{},
						tx,
						session.File{
							Text:    texts([]session.TreeFile{f})[f.Path],
							Beside:  sources[f.Path],
							Tree:    true,
							Options: opts,
						},
						impact.ApplyOptions{},
					)
					return err
				})
			}
		}
		automation := func(name, src string, owner *project.Key) arc.Arc {
			return arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name:    name,
				Project: owner,
				Source: arc.Source{Variant: arc.TextSource{
					Text: text.Text{Raw: src},
				}},
			}}}
		}
		const source = "// Keep the feed valve shut.\nx := 1\n"

		It("Should give the same files after an import into another Core", func(
			ctx SpecContext,
		) {
			key := create(ctx, automation("Interlock", source, &proj.Key), "Feed")
			create(ctx, arc.Arc{Variant: arc.ModuleArc{Base: arc.Base{
				Name:    "limits",
				Project: &proj.Key,
				Source:  arc.Source{Variant: arc.TextSource{}},
			}}})
			create(ctx, arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name:   "Purge",
				Source: arc.Source{Variant: arc.GraphSource{}},
			}}})
			c.write(ctx, func(tx gorp.Tx) error {
				_, err := c.Arc.NewWriter(tx).UpdateTask(ctx, key, arc.TaskUpdate{
					Rack: new(embeddedRack), AutoStart: new(true),
				})
				return err
			})
			inProject := c.files(ctx, proj.ResourceID(), nil, resource.TypeArc)
			global := c.files(ctx, resource.ID{}, nil, resource.TypeArc)
			Expect(paths(inProject)).To(Equal([]string{
				"projects/stand 3/arc/feed/folder.json",
				"projects/stand 3/arc/feed/interlock.arc",
				"projects/stand 3/arc/feed/interlock.json",
				"projects/stand 3/arc/limits.arc",
				"projects/stand 3/arc/limits.json",
			}))
			Expect(paths(global)).To(Equal([]string{"arc/purge.json"}))
			Expect(inProject[1].Text).To(HaveValue(Equal(source)))
			Expect(inProject[1].Records).To(Equal(inProject[2].Records))
			Expect(texts(inProject[2:3])).To(HaveKeyWithValue(
				"projects/stand 3/arc/feed/interlock.json",
				`{"version":5,"type":"arc-automation","name":"Interlock",`+
					`"source":{"mode":"text"},`+
					`"task":{"auto_start":true,"performance":"auto"}}`,
			))

			next := openCore(ctx)
			nextProj := next.createProject(ctx, "Stand 3")
			// The second import finds each Arc that the first one made.
			for range 2 {
				applyArcs(ctx, next, inProject, nextProj.ResourceID())
				applyArcs(ctx, next, global, resource.ID{})
				Expect(contents(next.files(
					ctx, nextProj.ResourceID(), nil, resource.TypeArc,
				))).To(Equal(contents(inProject)))
				Expect(contents(next.files(
					ctx, resource.ID{}, nil, resource.TypeArc,
				))).To(Equal(contents(global)))
			}
		})

		It("Should give another plan token for another text, rack, or directory", func(
			ctx SpecContext,
		) {
			create(ctx, automation("Interlock", source, &proj.Key))
			files := c.files(ctx, proj.ResourceID(), nil, resource.TypeArc)
			var feed resource.ID
			c.write(ctx, func(tx gorp.Tx) error {
				feed = c.directory(ctx, tx, "feed", proj.ResourceID())
				return nil
			})
			token := func(beside string, opts imex.ImportOptions) string {
				GinkgoHelper()
				opts.Parent = proj.ResourceID()
				return MustSucceed(session.PlanImport(
					ctx, c.ImEx, c.Channel, c.Resource, c.db,
					session.File{
						Text:    texts(files[1:])[files[1].Path],
						Beside:  &beside,
						Tree:    true,
						Options: opts,
					},
					impact.PlanOptions{},
				)).Token
			}
			tokens := []string{
				token(source, imex.ImportOptions{}),
				token("x := 2\n", imex.ImportOptions{}),
				token(source, imex.ImportOptions{Rack: embeddedRack.ResourceID()}),
				token(source, imex.ImportOptions{Folder: feed}),
			}
			Expect(token(source, imex.ImportOptions{})).To(Equal(tokens[0]))
			Expect(lo.Uniq(tokens)).To(Equal(tokens))
		})

		It("Should refuse a text file with no source beside it", func(
			ctx SpecContext,
		) {
			create(ctx, automation("Interlock", source, &proj.Key))
			files := c.files(ctx, proj.ResourceID(), nil, resource.TypeArc)
			Expect(session.PlanImport(
				ctx, c.ImEx, c.Channel, c.Resource, c.db,
				session.File{
					Text:    texts(files[1:])[files[1].Path],
					Tree:    true,
					Options: imex.ImportOptions{Parent: proj.ResourceID()},
				},
				impact.PlanOptions{},
			)).Error().To(MatchError(ContainSubstring(
				"source.mode: needs a .arc file beside this file",
			)))
		})
	})

	Describe("Panels", func() {
		// plotIn stores a line plot in owner.
		plotIn := func(
			ctx SpecContext, to core, name string, owner *project.Key,
		) resource.ID {
			GinkgoHelper()
			p := defaults.Fill(lineplot.LinePlot{Name: name, Project: owner})
			to.write(ctx, func(tx gorp.Tx) error {
				return to.LinePlot.NewWriter(tx).Create(ctx, &p)
			})
			return p.ResourceID()
		}
		// pumpIn stores a global ICD with the name Pump.
		pumpIn := func(ctx SpecContext, to core) resource.ID {
			GinkgoHelper()
			i := defaults.Fill(icd.ICD{Name: "Pump"})
			to.write(ctx, func(tx gorp.Tx) error {
				return to.ICD.NewWriter(tx).Create(ctx, &i)
			})
			return icd.ResourceID(i.Key)
		}
		tab := func(key uuid.UUID, id resource.ID) panel.Tab {
			return panel.Tab{Variant: panel.ResourceTab{Key: key, Resource: id}}
		}
		create := func(ctx SpecContext, p panel.Panel) panel.Panel {
			GinkgoHelper()
			p.Project = &proj.Key
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Panel.NewWriter(tx).Create(ctx, &p)
			})
			return p
		}
		stored := func(ctx SpecContext, key panel.Key) panel.Panel {
			GinkgoHelper()
			var p panel.Panel
			Expect(c.Panel.NewRetrieve().Where(panel.MatchKeys(key)).Entry(&p).
				Exec(ctx, c.db)).To(Succeed())
			return p
		}
		keys := make([]uuid.UUID, 5)
		for i := range keys {
			keys[i] = uuid.MustParse(fmt.Sprintf(
				"0a7f5a3c-7e0a-4c53-9a0c-00000000000%d", i,
			))
		}
		// layout returns a panel with a pane of three tabs beside a pane of two.
		layout := func(rng, plot, other, icd resource.ID) panel.Panel {
			return panel.Panel{Name: "Operations", Root: panel.Node{
				Variant: panel.SplitNode{
					Direction: spatial.DirectionX,
					Size:      0.25,
					First: panel.Node{Variant: panel.LeafNode{Tabs: []panel.Tab{
						tab(keys[0], rng),
						tab(keys[1], plot),
						{Variant: panel.ViewTab{Key: keys[2], Type: "docs"}},
					}}},
					Last: panel.Node{Variant: panel.LeafNode{Tabs: []panel.Tab{
						tab(keys[3], other), tab(keys[4], icd),
					}}},
				},
			}}
		}
		var rng resource.ID
		BeforeEach(func(ctx SpecContext) {
			r := ranger.Range{
				Name: "Fill 1", TimeRange: telem.NewRangeSeconds(1, 2),
			}
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Ranger.NewWriter(tx).Create(ctx, &r)
			})
			rng = r.ResourceID()
		})

		It("Should name its color and the record of each tab by the path", func(
			ctx SpecContext,
		) {
			red := c.createColor(ctx, "Alarm red", nil, nil)
			view := layout(
				rng,
				plotIn(ctx, c, "Pressure", &proj.Key),
				plotIn(ctx, c, "Flow", &proj.Key),
				pumpIn(ctx, c),
			)
			view.Color = &color.Ref{Variant: color.NamedRef{Key: red.Key}}
			p := create(ctx, view)
			files := c.files(ctx, proj.ResourceID(), nil, resource.TypePanel)
			Expect(paths(files)).
				To(Equal([]string{"projects/stand 3/panels/operations.json"}))
			Expect(texts(files)[files[0].Path]).To(MatchJSON(fmt.Sprintf(`{
				"version": 6, "type": "panel", "name": "Operations",
				"color": {"type": "named", "key": "Alarm red"},
				"root": {
					"variant": "split", "direction": "x", "size": 0.25,
					"first": {"variant": "leaf", "tabs": [
						{"key": %q, "variant": "resource",
						 "resource": {"type": "lineplot", "key": "Pressure"}},
						{"key": %q, "variant": "view", "type": "docs"}
					]},
					"last": {"variant": "leaf", "tabs": [
						{"key": %q, "variant": "resource",
						 "resource": {"type": "lineplot", "key": "Flow"}},
						{"key": %q, "variant": "resource",
						 "resource": {"type": "icd", "key": "Pump"}}
					]}
				}
			}`, keys[1], keys[2], keys[3], keys[4])))
			Expect(files[0].Unnamed).To(Equal([]session.Unnamed{{
				Record: panel.ResourceID(p.Key),
				Path:   []string{"root", "first", "tabs", "0", "resource"},
				Target: rng,
				Name:   "Fill 1",
			}}))
		})

		It("Should leave out and keep a tab of another project", func(
			ctx SpecContext,
		) {
			lab := c.createProject(ctx, "Lab")
			bench := plotIn(ctx, c, "Bench", &lab.Key)
			// The path of this plot names a plot of the project too.
			pressure := plotIn(ctx, c, "Pressure", &lab.Key)
			plotIn(ctx, c, "Pressure", &proj.Key)
			p := layout(bench, plotIn(ctx, c, "Vent", nil), pressure, pumpIn(ctx, c))
			p.Project = &lab.Key
			c.write(ctx, func(tx gorp.Tx) error {
				w := c.Panel.NewWriter(tx)
				if err := w.Create(ctx, &p); err != nil {
					return err
				}
				// A panel keeps its tabs when it moves into another project.
				return w.Apply(ctx, p.Key, panel.NewSetAction(panel.SetPayload{
					Path: []string{"project"}, Value: proj.Key,
				}))
			})
			p.Project = &proj.Key
			files := c.files(ctx, proj.ResourceID(), nil, resource.TypePanel)
			Expect(files[0].Unnamed).To(ConsistOf(
				SatisfyAll(HaveField("Target", bench), HaveField("Name", "Bench")),
				SatisfyAll(
					HaveField("Target", pressure),
					HaveField("Name", "Pressure"),
				),
			))
			c.apply(ctx, files, proj.ResourceID(), resource.TypePanel)
			Expect(stored(ctx, p.Key)).To(Equal(p))
		})

		It("Should leave out and keep a tab whose path names two records", func(
			ctx SpecContext,
		) {
			feed := c.createGroup(ctx, group.Group{
				Name:   "Feed",
				Scope:  resource.TypeProject,
				Parent: new(proj.ResourceID()),
			})
			inFolder := defaults.Fill(lineplot.LinePlot{
				Name: "Pump", Project: &proj.Key, Group: &feed.Key,
			})
			c.write(ctx, func(tx gorp.Tx) error {
				return c.LinePlot.NewWriter(tx).Create(ctx, &inFolder)
			})
			top := plotIn(ctx, c, "Feed.Pump", &proj.Key)
			p := create(ctx, layout(
				inFolder.ResourceID(),
				plotIn(ctx, c, "Pressure", &proj.Key),
				top,
				pumpIn(ctx, c),
			))
			files := c.files(ctx, proj.ResourceID(), nil, resource.TypePanel)
			Expect(files[0].Unnamed).To(ConsistOf(
				HaveField("Target", inFolder.ResourceID()), HaveField("Target", top),
			))
			c.apply(ctx, files, proj.ResourceID(), resource.TypePanel)
			Expect(stored(ctx, p.Key)).To(Equal(p))
		})

		It("Should refuse a tab that names a project", func(ctx SpecContext) {
			plotIn(ctx, c, "Pressure", &proj.Key)
			Expect(session.PlanImport(
				ctx, c.ImEx, c.Channel, c.Resource, c.db,
				session.File{
					Text: `{"version": 6, "type": "panel", "name": "Operations",
						"root": {"variant": "leaf", "tabs": [{
							"key": "0a7f5a3c-7e0a-4c53-9a0c-000000000001",
							"variant": "resource",
							"resource": {
								"type": "lineplot",
								"project": "Stand 3",
								"key": "Pressure"
							}
						}]}}`,
					Tree:    true,
					Options: imex.ImportOptions{Parent: proj.ResourceID()},
				},
				impact.PlanOptions{},
			)).Error().To(MatchError(ContainSubstring(
				"root.tabs.0.resource: a file of a project cannot name the project of " +
					"a record",
			)))
		})

		It("Should give the same file after an import into another Core", func(
			ctx SpecContext,
		) {
			create(ctx, layout(
				rng,
				plotIn(ctx, c, "Pressure", &proj.Key),
				plotIn(ctx, c, "Flow", &proj.Key),
				pumpIn(ctx, c),
			))
			files := c.files(ctx, proj.ResourceID(), nil, resource.TypePanel)
			next := openCore(ctx)
			nextProj := next.createProject(ctx, "Stand 3")
			plotIn(ctx, next, "Pressure", &nextProj.Key)
			plotIn(ctx, next, "Flow", &nextProj.Key)
			pumpIn(ctx, next)
			next.apply(ctx, files, nextProj.ResourceID(), resource.TypePanel)
			Expect(texts(next.files(
				ctx, nextProj.ResourceID(), nil, resource.TypePanel,
			))).To(Equal(texts(files)))
		})

		It("Should keep each tab that no path can name, in its place", func(
			ctx SpecContext,
		) {
			p := create(ctx, layout(
				plotIn(ctx, c, "Pressure", &proj.Key),
				rng,
				plotIn(ctx, c, "Flow", &proj.Key),
				pumpIn(ctx, c),
			))
			files := c.files(ctx, proj.ResourceID(), nil, resource.TypePanel)
			c.apply(ctx, files, proj.ResourceID(), resource.TypePanel)
			Expect(stored(ctx, p.Key)).To(Equal(p))
		})

		It("Should drop a tab that the file no longer holds", func(ctx SpecContext) {
			p := create(ctx, layout(
				rng,
				plotIn(ctx, c, "Pressure", &proj.Key),
				plotIn(ctx, c, "Flow", &proj.Key),
				pumpIn(ctx, c),
			))
			before := c.files(ctx, proj.ResourceID(), nil, resource.TypePanel)
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Panel.NewWriter(tx).Apply(
					ctx, p.Key, panel.NewRemoveTabAction(panel.RemoveTabPayload{
						Key: keys[1],
					}),
				)
			})
			after := c.files(ctx, proj.ResourceID(), nil, resource.TypePanel)
			without := stored(ctx, p.Key)
			c.apply(ctx, before, proj.ResourceID(), resource.TypePanel)
			Expect(stored(ctx, p.Key)).To(Equal(p))
			c.apply(ctx, after, proj.ResourceID(), resource.TypePanel)
			Expect(stored(ctx, p.Key)).To(Equal(without))
		})

		It("Should give a global panel the same file on another Core", func(
			ctx SpecContext,
		) {
			c.write(ctx, func(tx gorp.Tx) error {
				return c.Panel.NewWriter(tx).
					Create(ctx, &panel.Panel{Name: "Site overview"})
			})
			files := c.files(ctx, resource.ID{}, nil, resource.TypePanel)
			Expect(paths(files)).To(HaveExactElements("panels/site overview.json"))
			next := openCore(ctx)
			next.apply(ctx, files, resource.ID{}, resource.TypePanel)
			Expect(texts(next.files(ctx, resource.ID{}, nil, resource.TypePanel))).
				To(Equal(texts(files)))
		})

		It("Should have no file for a draft", func(ctx SpecContext) {
			u := MustSucceed(rbactestutil.CreateUser(
				ctx, c.db, c.RBAC, c.User, user.User{Name: "operator"},
			))
			create(ctx, panel.Panel{Name: "Operations", Owner: &u.Key})
			shared := create(ctx, panel.Panel{Name: "Operations"})
			files := c.files(ctx, proj.ResourceID(), nil, resource.TypePanel)
			Expect(files).To(HaveExactElements(HaveField("Records", Equal(
				[]resource.ID{panel.ResourceID(shared.Key)},
			))))
			c.apply(ctx, files, proj.ResourceID(), resource.TypePanel)
			Expect(stored(ctx, shared.Key)).To(Equal(shared))
		})
	})

	Describe("Off-page references", func() {
		schematicIn := func(
			ctx SpecContext,
			to core,
			name string,
			owner *project.Key,
			pages ...schematic.Page,
		) schematic.Schematic {
			GinkgoHelper()
			s := defaults.Fill(schematic.Schematic{Name: name, Project: owner})
			for i, page := range pages {
				ref := defaults.Fill(schematic.OffPageReferenceNodeConfig{})
				ref.Page = page
				s.Nodes = append(s.Nodes, schematic.Node{
					Key:    fmt.Sprintf("page-%d", i),
					Config: schematic.NodeConfig{Variant: ref},
				})
			}
			to.write(ctx, func(tx gorp.Tx) error {
				return to.Schematic.NewWriter(tx).Create(ctx, &s)
			})
			return s
		}
		pageOf := func(s schematic.Schematic) schematic.Page {
			return schematic.Page{
				Type: schematic.PageTypeSchematic, Key: s.Key.String(),
			}
		}
		pages := func(ctx SpecContext, on core, name string) []schematic.Page {
			GinkgoHelper()
			var all []schematic.Schematic
			Expect(on.Schematic.NewRetrieve().Entries(&all).Exec(ctx, on.db)).
				To(Succeed())
			s := MustBeOK(lo.Find(all, func(s schematic.Schematic) bool {
				return s.Name == name
			}))
			return lo.FilterMap(s.Nodes, func(
				n schematic.Node, _ int,
			) (schematic.Page, bool) {
				ref, ok := n.Config.Variant.(schematic.OffPageReferenceNodeConfig)
				return ref.Page, ok
			})
		}

		It("Should name each page by its path", func(ctx SpecContext) {
			detail := schematicIn(ctx, c, "Detail", &proj.Key)
			none := schematic.Page{Type: schematic.PageTypeSchematic}
			schematicIn(ctx, c, "Overview", &proj.Key, pageOf(detail), none)
			files := c.files(ctx, proj.ResourceID(), nil, resource.TypeSchematic)
			const at = "projects/stand 3/schematics/overview.json"
			Expect(texts(files)[at]).To(SatisfyAll(
				ContainSubstring(`"page":{"type":"schematic","key":"Detail"}`),
				ContainSubstring(`"page":{"type":"schematic","key":""}`),
				Not(ContainSubstring(detail.Key.String())),
			))

			next := openCore(ctx)
			nextProj := next.createProject(ctx, "Stand 3")
			nextDetail := schematicIn(ctx, next, "Detail", &nextProj.Key)
			next.apply(ctx, files, nextProj.ResourceID(), resource.TypeSchematic)
			Expect(pages(ctx, next, "Overview")).
				To(Equal([]schematic.Page{pageOf(nextDetail), none}))
			Expect(texts(next.files(
				ctx, nextProj.ResourceID(), nil, resource.TypeSchematic,
			))).To(Equal(texts(files)))
		})

		It("Should leave out and keep a page of another project", func(
			ctx SpecContext,
		) {
			lab := c.createProject(ctx, "Lab")
			// A move of the overview keeps the link to its page in the other project.
			bench := schematicIn(ctx, c, "Bench", &lab.Key)
			moved := schematicIn(ctx, c, "Overview", &lab.Key, pageOf(bench))
			c.write(ctx, func(tx gorp.Tx) error {
				_, err := c.Schematic.NewWriter(tx).Apply(
					ctx, moved.Key, schematic.NewSetAction(schematic.SetPayload{
						Path: []string{"project"}, Value: proj.Key,
					}),
				)
				return err
			})
			files := c.files(ctx, proj.ResourceID(), nil, resource.TypeSchematic)
			Expect(files).To(HaveLen(1))
			Expect(files[0].Unnamed).To(Equal([]session.Unnamed{{
				Record: moved.ResourceID(),
				Path:   []string{"nodes", "0", "config", "page"},
				Target: bench.ResourceID(),
				Name:   "Bench",
			}}))
			c.apply(ctx, files, proj.ResourceID(), resource.TypeSchematic)
			Expect(pages(ctx, c, "Overview")).
				To(Equal([]schematic.Page{pageOf(bench)}))
		})

		It("Should refuse a page that no record is at", func(ctx SpecContext) {
			detail := schematicIn(ctx, c, "Detail", &proj.Key)
			schematicIn(ctx, c, "Overview", &proj.Key, pageOf(detail))
			files := c.files(ctx, proj.ResourceID(), nil, resource.TypeSchematic)
			text := texts(files)["projects/stand 3/schematics/overview.json"]
			next := openCore(ctx)
			nextProj := next.createProject(ctx, "Stand 3")
			Expect(session.PlanImport(
				ctx, next.ImEx, next.Channel, next.Resource, next.db,
				session.File{
					Text: text,
					Tree: true,
					Options: imex.ImportOptions{
						Filename: "overview.json", Parent: nextProj.ResourceID(),
					},
				},
				impact.PlanOptions{},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					`nodes.0.config.page: no schematic is at "Detail"`,
				)),
			))
		})
	})

	// Each view shows the channel ch and has the named color ref.
	DescribeTable("Views", func(
		ctx SpecContext,
		typ resource.Type,
		folder string,
		create func(
			ctx SpecContext,
			tx gorp.Tx,
			owner *project.Key,
			in *group.Key,
			ch channel.Key,
			ref *color.Ref,
		) error,
	) {
		feed := c.createGroup(ctx, group.Group{
			Name:   "Feed",
			Scope:  resource.TypeProject,
			Parent: new(proj.ResourceID()),
		})
		ch := createChannel(ctx, c, "pressure", &proj.Key)
		red := c.createColor(ctx, "Alarm red", nil, nil)
		ref := &color.Ref{Variant: color.NamedRef{Key: red.Key}}
		c.write(ctx, func(tx gorp.Tx) error {
			return create(ctx, tx, &proj.Key, &feed.Key, ch, ref)
		})
		files := c.files(ctx, proj.ResourceID(), nil, typ)
		Expect(paths(files)).To(ConsistOf(
			HaveSuffix("/"+folder+"/feed/folder.json"),
			HaveSuffix("/"+folder+"/feed/overview.json"),
		))
		view := texts(files)[files[1].Path]
		Expect(view).To(ContainSubstring(`"pressure"`))
		Expect(view).ToNot(ContainSubstring(ch.String()))
		if typ != resource.TypeVideo {
			Expect(view).To(ContainSubstring(`{"type":"named","key":"Alarm red"}`))
		}

		next := openCore(ctx)
		nextProj := next.createProject(ctx, "Stand 3")
		// The channel gets another key than on the first Core.
		createChannel(ctx, next, "flow", &nextProj.Key)
		createChannel(ctx, next, "pressure", &nextProj.Key)
		next.createColor(ctx, "Alarm red", nil, nil)
		// The second import finds the view that the first one made.
		for range 2 {
			next.apply(ctx, files, nextProj.ResourceID(), typ)
			Expect(texts(next.files(ctx, nextProj.ResourceID(), nil, typ))).
				To(Equal(texts(files)))
		}

		ambient := createChannel(ctx, c, "ambient", nil)
		weather := c.createGroup(ctx, group.Group{
			Name: "Weather", Scope: resource.TypeProject,
		})
		c.write(ctx, func(tx gorp.Tx) error {
			if err := create(ctx, tx, nil, nil, ambient, ref); err != nil {
				return err
			}
			return create(ctx, tx, nil, &weather.Key, ambient, ref)
		})
		global := c.files(ctx, resource.ID{}, nil, typ)
		Expect(paths(global)).To(ConsistOf(
			folder+"/overview.json",
			folder+"/weather/folder.json",
			folder+"/weather/overview.json",
		))
		createChannel(ctx, next, "ambient", nil)
		next.apply(ctx, global, resource.ID{}, typ)
		Expect(texts(next.files(ctx, resource.ID{}, nil, typ))).
			To(Equal(texts(global)))
	},
		Entry("line plot", resource.TypeLineplot, "lineplots", func(
			ctx SpecContext,
			tx gorp.Tx,
			owner *project.Key,
			in *group.Key,
			ch channel.Key,
			ref *color.Ref,
		) error {
			return c.LinePlot.NewWriter(tx).Create(ctx, new(
				defaults.Fill(lineplot.LinePlot{
					Name: "Overview", Group: in, Project: owner,
					Channels: lineplot.Channels{Y1: []channel.Key{ch}},
					Lines: []lineplot.Line{defaults.Fill(lineplot.Line{
						Key:      "pressure",
						YAxis:    lineplot.YAxisKeyY1,
						YChannel: ch,
						Color:    ref,
					})},
				}),
			))
		}),
		Entry("log", resource.TypeLog, "logs", func(
			ctx SpecContext,
			tx gorp.Tx,
			owner *project.Key,
			in *group.Key,
			ch channel.Key,
			ref *color.Ref,
		) error {
			return c.Log.NewWriter(tx).Create(ctx, new(defaults.Fill(log.Log{
				Name: "Overview", Group: in, Project: owner,
				Channels: []log.ChannelEntry{defaults.Fill(log.ChannelEntry{
					Channel: ch, Color: ref, Alias: "Tank",
				})},
			})))
		}),
		Entry("schematic", resource.TypeSchematic, "schematics", func(
			ctx SpecContext,
			tx gorp.Tx,
			owner *project.Key,
			in *group.Key,
			ch channel.Key,
			ref *color.Ref,
		) error {
			readout := defaults.Fill(schematic.ReadoutNodeConfig{})
			readout.Channel, readout.FillColor = ch, ref
			return c.Schematic.NewWriter(tx).Create(ctx, new(
				defaults.Fill(schematic.Schematic{
					Name: "Overview", Group: in, Project: owner,
					Nodes: []schematic.Node{{
						Key: "readout", Config: schematic.NodeConfig{Variant: readout},
					}},
				}),
			))
		}),
		Entry("table", resource.TypeTable, "tables", func(
			ctx SpecContext,
			tx gorp.Tx,
			owner *project.Key,
			in *group.Key,
			ch channel.Key,
			ref *color.Ref,
		) error {
			readout := defaults.Fill(table.ReadoutCellConfig{})
			readout.Channel = ch
			return c.Table.NewWriter(tx).Create(ctx, new(defaults.Fill(table.Table{
				Name: "Overview", Group: in, Project: owner,
				Columns: []table.Column{{Key: "a", Size: 80}},
				Rows: []table.Row{{Key: "1", Size: 30, Cells: []table.Cell{{
					Key:       "a1",
					Config:    table.CellConfig{Variant: readout},
					FillColor: ref,
				}}}},
			})))
		}),
		// A video has no color.
		Entry("video", resource.TypeVideo, "videos", func(
			ctx SpecContext,
			tx gorp.Tx,
			owner *project.Key,
			in *group.Key,
			ch channel.Key,
			_ *color.Ref,
		) error {
			return c.Video.NewWriter(tx).Create(ctx, new(defaults.Fill(video.Video{
				Name: "Overview", Group: in, Project: owner, Channel: &ch,
			})))
		}),
	)
})
