// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bundle_test

import (
	"context"
	"encoding/json/v2"
	"maps"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	text "github.com/synnaxlabs/arc/text/versions/v1"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	xcolor "github.com/synnaxlabs/x/color"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/zip"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func decode(b []byte) map[string]any {
	GinkgoHelper()
	var m map[string]any
	Expect(json.Unmarshal(b, &m)).To(Succeed())
	return m
}

// An export and Decode read committed data, so every fixture below is created outside
// the per-spec tx and deleted afterwards to keep the shared DB's counts intact.
func createProject(ctx SpecContext, name string) project.Project {
	GinkgoHelper()
	p := project.Project{Name: name}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return projectSvc.NewWriter(tx).Create(ctx, &p)
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return projectSvc.NewWriter(tx).Delete(ctx, p.Key)
		})).To(Succeed())
	})
	return p
}

func createLog(ctx SpecContext, proj project.Key, name string) log.Log {
	GinkgoHelper()
	l := defaults.Fill(log.Log{Project: &proj, Name: name})
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return logSvc.NewWriter(tx).Create(ctx, &l)
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return logSvc.NewWriter(tx).Delete(ctx, l.Key)
		})).To(Succeed())
	})
	return l
}

func createGroup(ctx SpecContext, name string, parent resource.ID) group.Group {
	GinkgoHelper()
	g := group.Group{Name: name, Parent: &parent}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return groupSvc.NewWriter(tx).Create(ctx, &g)
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return groupSvc.NewWriter(tx).Delete(ctx, g.Key)
		})).To(Succeed())
	})
	return g
}

func createTask(ctx SpecContext, name string) task.Task {
	GinkgoHelper()
	t := task.Task{
		Rack: new(testRack.Key),
		Name: name,
		Type: pagerduty.AlertTaskType,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return taskSvc.NewWriter(tx).Create(ctx, &t)
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return taskSvc.NewWriter(tx).Delete(ctx, t.Key, false)
		})).To(Succeed())
	})
	return t
}

func createArc(ctx SpecContext, name, source string) arc.Arc {
	GinkgoHelper()
	a := arc.Arc{Variant: arc.AutomationArc{
		Base: arc.Base{
			Name:   name,
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{Raw: source}}},
		},
	}}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return arcSvc.NewWriter(tx).Create(ctx, &a)
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return arcSvc.NewWriter(tx).Delete(ctx, a.Base().Key)
		})).To(Succeed())
	})
	return a
}

func moveToGroup(ctx SpecContext, l log.Log, g group.Group) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := logSvc.NewWriter(tx).Apply(ctx, l.Key, log.NewSetAction(
			log.SetPayload{Path: []string{"group"}, Value: g.Key},
		))
		return err
	})).To(Succeed())
}

// childrenOf returns what the project tree shows under id: the groups and ungrouped
// members of a project, or the groups and members of a group.
func childrenOf(ctx SpecContext, id resource.ID) []resource.Resource {
	GinkgoHelper()
	var children []resource.Resource
	for _, t := range []resource.Type{
		resource.TypeGroup,
		resource.TypeLineplot,
		resource.TypeLog,
		resource.TypePanel,
		resource.TypeTask,
		resource.TypeArc,
	} {
		for _, p := range MustSucceed(resourceSvc.Placed(ctx, tx, t)) {
			grouped := slices.ContainsFunc(p.Places, func(at resource.ID) bool {
				return at.Type == resource.TypeGroup
			})
			if slices.Contains(p.Places, id) &&
				(id.Type == resource.TypeGroup || !grouped) {
				children = append(children, p.Resource)
			}
		}
	}
	return children
}

func bundleManifest(name string) []byte {
	GinkgoHelper()
	return MustSucceed(json.Marshal(map[string]any{
		"version": 1, "type": "project", "name": name,
	}))
}

// exportBundle returns the files of a version 1 bundle as a Core that wrote them did:
// the manifest with name, and at each path of members the file of the record there. The
// caller adds the panels.
func exportBundle(
	ctx SpecContext,
	name string,
	members map[string]resource.ID,
) zip.Files {
	GinkgoHelper()
	files := zip.Files{"manifest.json": bundleManifest(name)}
	exp := session.NewExport(ctx, imexSvc, channelSvc, db, readAll)
	for path, id := range members {
		files[path] = MustSucceed(json.Marshal(MustSucceed(exp.Export(id))))
	}
	return files
}

func bundleLog(name string) []byte {
	GinkgoHelper()
	return MustSucceed(json.Marshal(map[string]any{
		"version": 2, "type": "log", "name": name, "channels": []any{},
	}))
}

// bundlePanel returns the file of a panel named Controls with one tab for each path.
func bundlePanel(paths ...string) []byte {
	GinkgoHelper()
	tabs := make([]any, len(paths))
	for i, p := range paths {
		tabs[i] = map[string]any{
			"key": uuid.New().String(), "variant": "resource", "resource": p,
		}
	}
	return MustSucceed(json.Marshal(map[string]any{
		"version": 0,
		"type":    "panel",
		"name":    "Controls",
		"root":    map[string]any{"variant": "leaf", "tabs": tabs},
	}))
}

func retrievePanel(ctx SpecContext, id resource.ID) panel.Panel {
	GinkgoHelper()
	key := MustSucceed(resource.ParseUUIDKey(id))
	var p panel.Panel
	Expect(panelSvc.NewRetrieve().
		Where(panel.MatchKeys(key)).
		Entry(&p).
		Exec(ctx, tx)).To(Succeed())
	return p
}

func firstTabResource(p panel.Panel) resource.ID {
	GinkgoHelper()
	l, ok := p.Root.Variant.(panel.LeafNode)
	Expect(ok).To(BeTrue())
	Expect(l.Tabs).ToNot(BeEmpty())
	r, ok := l.Tabs[0].Variant.(panel.ResourceTab)
	Expect(ok).To(BeTrue())
	return r.Resource
}

// tabResources returns the resource ID behind every resource tab in the leaf, in tab
// order.
func tabResources(l panel.LeafNode) []resource.ID {
	GinkgoHelper()
	ids := make([]resource.ID, 0, len(l.Tabs))
	for _, t := range l.Tabs {
		if r, ok := t.Variant.(panel.ResourceTab); ok {
			ids = append(ids, r.Resource)
		}
	}
	return ids
}

func childOfType(
	children []resource.Resource, t resource.Type,
) resource.Resource {
	GinkgoHelper()
	for _, c := range children {
		if c.ID.Type == t {
			return c
		}
	}
	Fail(string("no child of type " + t))
	return resource.Resource{}
}

// importFiles decodes files, then opens the per-spec tx and imports them on it, so
// created rows roll back and the shared DB's counts stay intact for the other specs. A
// project whose name is taken gets a free one. Decode reads a snapshot of the DB, which
// waits for each open transaction.
func importFiles(
	ctx SpecContext,
	files zip.Files,
	filename string,
) (project.Project, error) {
	b, err := svc.Decode(ctx, files, filename, readAll, nil)
	if err != nil {
		return project.Project{}, err
	}
	b.RenameIfTaken = true
	tx = DeferClose(db.OpenTx())
	return svc.Import(ctx, tx, b)
}

var _ = Describe("Import", func() {
	importProject := func(ctx SpecContext, files zip.Files) project.Project {
		GinkgoHelper()
		return MustSucceed(importFiles(ctx, files, "Fallback.zip"))
	}

	Describe("A whole bundle directory", func() {
		// The fixture is a bundle as the Console writes one to disk: nested group
		// directories, panels referencing members across them, an Arc and a task that
		// only a panel tab pulls in, suffixed name collisions, and a stray file.
		bundle := func() zip.Files {
			GinkgoHelper()
			return LoadBundle("testdata/test-stand-alpha")
		}

		named := func(
			children []resource.Resource, name string,
		) resource.Resource {
			GinkgoHelper()
			for _, c := range children {
				if c.Name == name {
					return c
				}
			}
			Fail("no child named " + name)
			return resource.Resource{}
		}

		It("Should name the project after the manifest", func(ctx SpecContext) {
			Expect(importProject(ctx, bundle()).Name).To(Equal("Test Stand Alpha"))
		})

		It("Should replace a lone surrogate in the manifest with U+FFFD", func(
			ctx SpecContext,
		) {
			Expect(importProject(ctx, zip.Files{
				"manifest.json": []byte(
					`{"version":1,"type":"project","name":"Tank \ud83d"}`,
				),
			}).Name).To(Equal("Tank \uFFFD"))
		})

		It("Should recreate the root members, the panels, and the group directories",
			func(ctx SpecContext) {
				proj := importProject(ctx, bundle())
				children := childrenOf(ctx, project.ResourceID(proj.Key))
				Expect(children).To(ConsistOf(
					HaveField("Name", "Event Log"),
					HaveField("Name", "Duplicate"),
					HaveField("Name", "manifest"),
					HaveField("Name", "Overview"),
					HaveField("Name", "Propulsion View"),
					HaveField("Name", "Subsystems"),
				))
				Expect(named(children, "Subsystems").ID.Type).
					To(Equal(resource.TypeGroup))
			},
		)

		It("Should recreate every nested directory as a group", func(
			ctx SpecContext,
		) {
			proj := importProject(ctx, bundle())
			subsystems := named(
				childrenOf(ctx, project.ResourceID(proj.Key)), "Subsystems",
			)
			inner := childrenOf(ctx, subsystems.ID)
			Expect(inner).To(ConsistOf(
				HaveField("Name", "Propulsion"),
				HaveField("Name", "Avionics"),
			))
			Expect(childrenOf(ctx, named(inner, "Propulsion").ID)).To(ConsistOf(
				HaveField("Name", "Chamber Log"),
				HaveField("Name", "Duplicate"),
			))
			Expect(childrenOf(ctx, named(inner, "Avionics").ID)).To(ConsistOf(
				HaveField("Name", "Telemetry Log"),
			))
		})

		It("Should resolve a panel tab that crosses a directory", func(
			ctx SpecContext,
		) {
			proj := importProject(ctx, bundle())
			children := childrenOf(ctx, project.ResourceID(proj.Key))
			overview := retrievePanel(ctx, named(children, "Overview").ID)
			first, ok := overview.Root.Variant.(panel.SplitNode)
			Expect(ok).To(BeTrue())
			leafNode, ok := first.First.Variant.(panel.LeafNode)
			Expect(ok).To(BeTrue())
			Expect(leafNode.Tabs).To(HaveLen(3))
			chamber := childrenOf(ctx, named(childrenOf(
				ctx, named(children, "Subsystems").ID,
			), "Propulsion").ID)
			Expect(tabResources(leafNode)).To(ContainElements(
				named(children, "Event Log").ID,
				named(chamber, "Chamber Log").ID,
			))
		})

		It("Should keep a view tab's type", func(ctx SpecContext) {
			proj := importProject(ctx, bundle())
			overview := retrievePanel(ctx, named(
				childrenOf(ctx, project.ResourceID(proj.Key)), "Overview",
			).ID)
			split, ok := overview.Root.Variant.(panel.SplitNode)
			Expect(ok).To(BeTrue())
			leafNode, ok := split.First.Variant.(panel.LeafNode)
			Expect(ok).To(BeTrue())
			v, ok := leafNode.Tabs[2].Variant.(panel.ViewTab)
			Expect(ok).To(BeTrue())
			Expect(v.Type).To(Equal("docs"))
		})

		It("Should create the Arc a panel tab pulls in, unparented", func(
			ctx SpecContext,
		) {
			proj := importProject(ctx, bundle())
			overview := retrievePanel(ctx, named(
				childrenOf(ctx, project.ResourceID(proj.Key)), "Overview",
			).ID)
			split, ok := overview.Root.Variant.(panel.SplitNode)
			Expect(ok).To(BeTrue())
			last, ok := split.Last.Variant.(panel.LeafNode)
			Expect(ok).To(BeTrue())
			refs := tabResources(last)
			Expect(refs).To(HaveLen(2))
			arcID := refs[0]
			Expect(arcID.Type).To(Equal(resource.TypeArc))
			var a arc.Arc
			Expect(arcSvc.NewRetrieve().
				Where(arc.MatchKeys(MustSucceed(uuid.Parse(arcID.Key)))).
				Entry(&a).
				Exec(ctx, tx)).To(Succeed())
			Expect(a.Base().Name).To(Equal("Startup Sequence"))
			Expect(textOf(a.Base()).Materialize().Raw).
				To(Equal("stage chamber_pressure -> ok\n"))
			Expect(refs[1].Type).To(Equal(resource.TypeTask))
		})

		It("Should ignore the stray non-member file", func(ctx SpecContext) {
			files := bundle()
			Expect(files).To(HaveKey("README.md"))
			proj := importProject(ctx, files)
			Expect(childrenOf(ctx, project.ResourceID(proj.Key))).To(HaveLen(6))
		})
	})

	It("Should import a bundle beside the project that it came from", func(
		ctx SpecContext,
	) {
		src := createProject(ctx, "Test Stand 12")
		g := createGroup(ctx, "Propulsion", src.ResourceID())
		grouped := createLog(ctx, src.Key, "Pressure")
		moveToGroup(ctx, grouped, g)
		files := exportBundle(ctx, src.Name, map[string]resource.ID{
			"Propulsion/pressure.json": grouped.ResourceID(),
			"metrics.json":             createLog(ctx, src.Key, "Metrics").ResourceID(),
		})
		files["controls.json"] = bundlePanel("Propulsion/pressure.json")
		proj := importProject(ctx, files)
		Expect(proj.Key).ToNot(Equal(src.Key))
		Expect(proj.Name).To(Equal("Test Stand 12 (1)"))
		children := childrenOf(ctx, project.ResourceID(proj.Key))
		Expect(children).To(HaveLen(3))
		newGroup := childOfType(children, resource.TypeGroup)
		Expect(newGroup.Name).To(Equal("Propulsion"))
		Expect(newGroup.ID).ToNot(Equal(g.ResourceID()))
		rootLog := childOfType(children, resource.TypeLog)
		Expect(rootLog.Name).To(Equal("Metrics"))
		groupChildren := childrenOf(ctx, newGroup.ID)
		Expect(groupChildren).To(HaveLen(1))
		Expect(groupChildren[0].Name).To(Equal("Pressure"))
		Expect(groupChildren[0].ID).ToNot(Equal(grouped.ResourceID()))
		p := retrievePanel(ctx, childOfType(children, resource.TypePanel).ID)
		Expect(p.Name).To(Equal("Controls"))
		Expect(firstTabResource(p)).To(Equal(groupChildren[0].ID))
	})

	It("Should name the project from the manifest", func(ctx SpecContext) {
		proj := importProject(ctx, zip.Files{"manifest.json": bundleManifest("Named")})
		Expect(proj.Name).To(Equal("Named"))
		Expect(childrenOf(ctx, project.ResourceID(proj.Key))).To(BeEmpty())
	})

	It("Should fall back to the filename when the manifest is nameless", func(
		ctx SpecContext,
	) {
		proj := MustSucceed(importFiles(
			ctx,
			zip.Files{"manifest.json": bundleManifest("")},
			"My Project.zip",
		))
		Expect(proj.Name).To(Equal("My Project"))
	})

	It("Should remove the whitespace at the ends of each name", func(ctx SpecContext) {
		log := " A / /Tank .json"
		proj := MustSucceed(importFiles(ctx, zip.Files{
			"manifest.json": bundleManifest(" Padded "),
			log:             bundleLog(""),
		}, "x.zip"))
		Expect(proj.Name).To(Equal("Padded"))
		outer := childrenOf(ctx, project.ResourceID(proj.Key))
		Expect(outer).To(ConsistOf(HaveField("Name", "A")))
		inner := childrenOf(ctx, outer[0].ID)
		Expect(inner).To(ConsistOf(HaveField("Name", "Unnamed group")))
		Expect(childrenOf(ctx, inner[0].ID)).To(ConsistOf(HaveField("Name", "Tank")))
	})

	It("Should recreate nested directories as nested groups", func(ctx SpecContext) {
		proj := importProject(ctx, zip.Files{
			"manifest.json":     bundleManifest("Grouped"),
			"A/B/Pressure.json": bundleLog("Pressure"),
		})
		children := childrenOf(ctx, project.ResourceID(proj.Key))
		Expect(children).To(HaveLen(1))
		outer := children[0]
		Expect(outer.ID.Type).To(Equal(resource.TypeGroup))
		Expect(outer.Name).To(Equal("A"))
		inners := childrenOf(ctx, outer.ID)
		Expect(inners).To(HaveLen(1))
		Expect(inners[0].Name).To(Equal("B"))
		logs := childrenOf(ctx, inners[0].ID)
		Expect(logs).To(HaveLen(1))
		Expect(logs[0].Name).To(Equal("Pressure"))
		Expect(logs[0].ID.Type).To(Equal(resource.TypeLog))
	})

	It("Should place a panel from a directory at the project top", func(
		ctx SpecContext,
	) {
		proj := importProject(ctx, zip.Files{
			"manifest.json":      bundleManifest("Paneled"),
			"Deck/Pressure.json": bundleLog("Pressure"),
			"Deck/Controls.json": bundlePanel("Deck/Pressure.json"),
		})
		children := childrenOf(ctx, project.ResourceID(proj.Key))
		Expect(children).To(HaveLen(2))
		deck := childrenOf(ctx, childOfType(children, resource.TypeGroup).ID)
		Expect(deck).To(HaveLen(1))
		p := retrievePanel(ctx, childOfType(children, resource.TypePanel).ID)
		Expect(firstTabResource(p)).
			To(Equal(childOfType(deck, resource.TypeLog).ID))
	})

	It("Should make no group for a directory that holds only panels", func(
		ctx SpecContext,
	) {
		proj := importProject(ctx, zip.Files{
			"manifest.json":        bundleManifest("Paneled"),
			"Pressure.json":        bundleLog("Pressure"),
			"Panels/Controls.json": bundlePanel("Pressure.json"),
		})
		children := childrenOf(ctx, project.ResourceID(proj.Key))
		Expect(children).To(HaveLen(2))
		Expect(childOfType(children, resource.TypePanel).Name).To(Equal("Controls"))
		Expect(childOfType(children, resource.TypeLog).Name).To(Equal("Pressure"))
	})

	DescribeTable("Should keep a panel's named color only when the Core holds it",
		func(ctx SpecContext, held bool) {
			c := color.Named{Name: "Fault", Light: xcolor.Color{R: 255, A: 255}}
			if held {
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					return colorSvc.NewWriter(tx).Create(ctx, &c)
				})).To(Succeed())
			} else {
				c.Key = uuid.New()
			}
			named := &color.Ref{Variant: color.NamedRef{Key: c.Key}}
			member := MustSucceed(json.Marshal(map[string]any{
				"version": 6,
				"type":    "panel",
				"name":    "Controls",
				"root":    map[string]any{"variant": "leaf", "tabs": []any{}},
				"color":   named,
			}))
			proj := importProject(ctx, zip.Files{
				"manifest.json": bundleManifest("Colored"),
				"Controls.json": member,
			})
			children := childrenOf(ctx, project.ResourceID(proj.Key))
			p := retrievePanel(ctx, childOfType(children, resource.TypePanel).ID)
			if held {
				Expect(p.Color).To(Equal(named))
			} else {
				Expect(p.Color).To(BeNil())
			}
		},
		Entry("a named color the Core holds", true),
		Entry("a named color of another Core", false),
	)

	It("Should refuse a taken project name unless the bundle asks for a rename", func(
		ctx SpecContext,
	) {
		createProject(ctx, "Test Stand 13")
		files := exportBundle(ctx, "Test Stand 13", nil)
		b := MustSucceed(svc.Decode(ctx, files, "Fallback.zip", readAll, nil))
		tx = DeferClose(db.OpenTx())
		Expect(svc.Import(ctx, tx, b)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(
				ContainSubstring("a project named Test Stand 13 already exists"),
			),
		))
		b.RenameIfTaken = true
		Expect(svc.Import(ctx, tx, b)).
			To(HaveField("Name", Equal("Test Stand 13 (1)")))
	})

	It("Should leave imported tasks under the rack", func(ctx SpecContext) {
		t := createTask(ctx, "Sequence")
		files := exportBundle(ctx, "Panel Tasks", map[string]resource.ID{
			"sequence.json": t.ResourceID(),
		})
		files["controls.json"] = bundlePanel("sequence.json")
		proj := importProject(ctx, files)
		children := childrenOf(ctx, project.ResourceID(proj.Key))
		Expect(children).To(HaveLen(1))
		Expect(children[0].ID.Type).To(Equal(resource.TypePanel))
		newTaskID := firstTabResource(retrievePanel(ctx, children[0].ID))
		Expect(newTaskID.Type).To(Equal(resource.TypeTask))
		Expect(newTaskID).ToNot(Equal(t.ResourceID()))
		Expect(
			resourceSvc.Retrieve(
				ctx,
				tx,
				func(resource.ID) bool { return true },
				newTaskID,
			),
		).To(ConsistOf(
			resource.Resource{ID: newTaskID, Name: "Sequence (1)"},
		))
	})

	It("Should parent imported Arcs under Arcs", func(ctx SpecContext) {
		a := createArc(ctx, "Startup", "x := 1")
		files := exportBundle(ctx, "Panel Arcs", map[string]resource.ID{
			"startup.json": a.ResourceID(),
		})
		files["controls.json"] = bundlePanel("startup.json")
		// The import lands beside the original, where the name is taken.
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return arcSvc.NewWriter(tx).Apply(
				ctx,
				a.Base().Key,
				arc.NewSetAction(
					arc.SetPayload{Path: []string{"name"}, Value: "Startup Source"},
				),
			)
		})).To(Succeed())
		proj := importProject(ctx, files)
		children := childrenOf(ctx, project.ResourceID(proj.Key))
		Expect(children).To(HaveLen(1))
		Expect(children[0].ID.Type).To(Equal(resource.TypePanel))
		newArcID := firstTabResource(retrievePanel(ctx, children[0].ID))
		Expect(newArcID.Type).To(Equal(resource.TypeArc))
		Expect(newArcID).ToNot(Equal(a.ResourceID()))
		key := MustSucceed(uuid.Parse(newArcID.Key))
		var res arc.Arc
		Expect(arcSvc.NewRetrieve().
			Where(arc.MatchKeys(key)).
			Entry(&res).
			Exec(ctx, tx)).To(Succeed())
		Expect(res.Base().Name).To(Equal("Startup"))
		Expect(textOf(res.Base()).Materialize().Raw).To(Equal("x := 1"))
		var root folder.Folder
		Expect(arcSvc.NewFolderRetrieve().
			Where(folder.MatchNested(false)).
			Entry(&root).
			Exec(ctx, tx)).To(Succeed())
		Expect(root.Name).To(Equal("Arcs"))
		Expect(res.Base().Folder).To(HaveValue(Equal(root.Key)))
	})

	It("Should reject a bundle whose Arc name is taken", func(ctx SpecContext) {
		files := exportBundle(ctx, "Taken Arcs", map[string]resource.ID{
			"startup.json": createArc(ctx, "Startup", "x := 1").ResourceID(),
		})
		codec := errors.NewCodec(validate.ErrorProvider())
		Expect(importFiles(ctx, files, "Fallback.zip")).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			WithTransform(func(err error) error {
				return codec.Decode(codec.Encode(err, false))
			}, MatchError(
				`"startup.json": name: an Arc named "Startup" already exists`,
			)),
		))
	})

	It("Should ignore files that are not members", func(ctx SpecContext) {
		proj := importProject(ctx, zip.Files{
			"manifest.json": bundleManifest("Tidy"),
			"Metrics.json":  bundleLog("Metrics"),
			"README.md":     []byte("# Tidy"),
			".gitignore":    []byte("*.tmp"),
		})
		Expect(childrenOf(ctx, project.ResourceID(proj.Key))).To(HaveLen(1))
	})

	It("Should read a file synnax.json beside a manifest as a member", func(
		ctx SpecContext,
	) {
		proj := importProject(ctx, zip.Files{
			"manifest.json": bundleManifest("Stand 3"),
			"synnax.json":   bundleLog("synnax"),
		})
		Expect(proj.Name).To(Equal("Stand 3"))
		Expect(childrenOf(ctx, project.ResourceID(proj.Key))).To(ConsistOf(
			HaveField("Name", "synnax"),
		))
	})

	It("Should allow equal member names in different directories", func(
		ctx SpecContext,
	) {
		proj := importProject(ctx, zip.Files{
			"manifest.json":   bundleManifest("Shadowed"),
			"Pressure.json":   bundleLog("Pressure"),
			"A/Pressure.json": bundleLog("Pressure"),
		})
		Expect(childrenOf(ctx, project.ResourceID(proj.Key))).To(HaveLen(2))
	})

	It("Should reject a member with no registered importer", func(ctx SpecContext) {
		files := zip.Files{
			"manifest.json": bundleManifest("Plots"),
			"Plot.json":     []byte(`{"version":1,"type":"lineplot","name":"Plot"}`),
		}
		// PathedError breaks the errors.Is chain, so the assertion matches on text.
		Expect(importFiles(ctx, files, "Fallback.zip")).Error().To(SatisfyAll(
			MatchError(ContainSubstring("Plot.json")),
			MatchError(ContainSubstring("no importer registered")),
		))
	})

	It("Should reject a panel that shows one file twice", func(ctx SpecContext) {
		files := zip.Files{
			"manifest.json": bundleManifest("Twice"),
			"Metrics.json":  bundleLog("Metrics"),
			"Controls.json": bundlePanel("Metrics.json", "Metrics.json"),
		}
		Expect(importFiles(ctx, files, "Fallback.zip")).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(
				`"Controls.json": duplicate resource in panel tree`,
			)),
		))
	})

	It("Should reject a panel referencing a file outside the bundle", func(
		ctx SpecContext,
	) {
		files := zip.Files{
			"manifest.json": bundleManifest("Dangling"),
			"Controls.json": bundlePanel("Missing.json"),
		}
		Expect(importFiles(ctx, files, "Fallback.zip")).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("Controls.json")),
			MatchError(ContainSubstring(`"Missing.json"`)),
		))
	})
})

var _ = Describe("Decode", func() {
	DescribeTable("Should reject an invalid bundle",
		func(ctx SpecContext, files zip.Files, reason string) {
			Expect(
				svc.Decode(ctx, files, "Fallback.zip", readAll, nil),
			).Error().
				To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(reason)),
				))
		},
		Entry("a file of no known format",
			zip.Files{"Metrics.json": []byte("{}")}, "bundle holds no synnax.json"),
		Entry("another bundle kind",
			zip.Files{"manifest.json": []byte(
				`{"version":2,"type":"symbol_group","name":"Valves"}`,
			)}, `bundle is a "symbol_group"`),
		Entry("a manifest at version zero",
			zip.Files{"manifest.json": []byte(
				`{"version":0,"type":"project","name":"Old"}`,
			)}, "unsupported manifest version 0"),
		Entry("a member of no known type",
			zip.Files{
				"manifest.json": []byte(
					`{"version":1,"type":"project","name":"Unknown"}`,
				),
				"Notes.json": []byte(`{"notes":"none"}`),
			}, `"Notes.json": type: file does not match any known resource format`),
		Entry("two members whose names compare equal case-folded",
			zip.Files{
				"manifest.json": []byte(
					`{"version":1,"type":"project","name":"Colliding"}`,
				),
				"Pressure.json": []byte(`{"version":2,"type":"log","name":"A"}`),
				"pressure.json": []byte(`{"version":2,"type":"log","name":"B"}`),
			}, "have the same filename"),
		Entry("a file and a directory sharing a name",
			zip.Files{
				"manifest.json": []byte(
					`{"version":1,"type":"project","name":"Colliding"}`,
				),
				"A.json":        []byte(`{"version":2,"type":"log","name":"A"}`),
				"a.json/B.json": []byte(`{"version":2,"type":"log","name":"B"}`),
			}, "have the same filename"),
	)

	It("Should reject a manifest version newer than supported", func(ctx SpecContext) {
		files := zip.Files{"manifest.json": []byte(
			`{"version":2,"type":"project","name":"Future"}`,
		)}
		Expect(
			svc.Decode(ctx, files, "Fallback.zip", readAll, nil),
		).Error().
			To(SatisfyAll(
				MatchError(
					ContainSubstring(`this Core supports "project" up to version`),
				),
				MatchError(ContainSubstring("the file has version 2")),
			))
	})

	It("Should stop the decode of its members once the context ends", func(
		ctx SpecContext,
	) {
		files := zip.Files{
			"manifest.json": bundleManifest("Ended"),
			"A.json":        []byte(`{"version":2,"type":"log","name":"A"}`),
		}
		ended, cancel := context.WithCancel(ctx)
		cancel()
		Expect(svc.Decode(ended, files, "Fallback.zip", readAll, nil)).Error().
			To(MatchError(context.Canceled))
		Expect(db.WithTx(ctx, func(gorp.Tx) error { return nil })).To(Succeed())
	})

	It("Should name the manifest that does not decode", func(ctx SpecContext) {
		files := zip.Files{"manifest.json": []byte("not json")}
		Expect(svc.Decode(ctx, files, "Fallback.zip", readAll, nil)).Error().
			To(MatchError(HavePrefix(`"manifest.json": `)))
	})

	It("Should reject a member that does not decode to an envelope", func(
		ctx SpecContext,
	) {
		files := zip.Files{
			"manifest.json": bundleManifest("Broken"),
			"Bad.json":      []byte("not json"),
		}
		Expect(svc.Decode(ctx, files, "Fallback.zip", readAll, nil)).Error().
			To(MatchError(ContainSubstring("Bad.json")))
	})

	It("Should reject a layout whose component file is missing", func(
		ctx SpecContext,
	) {
		files := zip.Files{"LAYOUT.json": legacyLayoutFile(map[string]map[string]any{
			"k1": {"key": "k1", "type": "log", "name": "Metrics"},
		})}
		Expect(
			svc.Decode(ctx, files, "Legacy.zip", readAll, nil),
		).Error().
			To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(`data for layout "k1" not found`)),
			))
	})

	It("Should reject a member at a version newer than supported", func(
		ctx SpecContext,
	) {
		files := zip.Files{
			"manifest.json": bundleManifest("Future"),
			"Metrics.json": []byte(
				`{"version":99,"type":"log","name":"Metrics","channels":[]}`,
			),
		}
		Expect(
			svc.Decode(ctx, files, "Fallback.zip", readAll, nil),
		).Error().
			To(SatisfyAll(
				MatchError(ContainSubstring("Metrics.json")),
				MatchError(ContainSubstring("and the file has version")),
			))
	})

	It("Should send a client the file and the field of a refused member", func(
		ctx SpecContext,
	) {
		_, err := svc.Decode(ctx, zip.Files{
			"manifest.json": bundleManifest("Future"),
			"Metrics.json": []byte(
				`{"version":99,"type":"log","name":"Metrics","channels":[]}`,
			),
		}, "Fallback.zip", readAll, nil)
		codec := errors.NewCodec(validate.ErrorProvider())
		sent := codec.Decode(codec.Encode(err, false))
		Expect(sent).To(MatchError(HavePrefix(`"Metrics.json": version: `)))
		Expect(MustBeOK(errors.AsType[validate.PathError](sent)).Path).
			To(Equal([]string{"version"}))
	})

	It("Should reject a legacy member at a version newer than supported", func(
		ctx SpecContext,
	) {
		files := zip.Files{
			"LAYOUT.json": legacyLayoutFile(map[string]map[string]any{
				"k1": {"key": "k1", "type": "log", "name": "Metrics"},
			}),
			"Metrics.json": legacyLogState(map[string]any{"version": 99}),
		}
		Expect(
			svc.Decode(ctx, files, "Legacy.zip", readAll, nil),
		).Error().
			To(SatisfyAll(
				MatchError(ContainSubstring("Metrics.json")),
				MatchError(ContainSubstring("and the file has version")),
			))
	})
})

func legacyLayoutFile(layouts map[string]map[string]any) []byte {
	GinkgoHelper()
	return MustSucceed(json.Marshal(map[string]any{"layouts": layouts}))
}

// legacyLogState is typeless, recognized as a log by its channels array.
func legacyLogState(extra map[string]any) []byte {
	GinkgoHelper()
	body := map[string]any{
		"version":       "0.0.0",
		"channels":      []any{4, 5},
		"remoteCreated": false,
	}
	maps.Copy(body, extra)
	return MustSucceed(json.Marshal(body))
}

var _ = Describe("Legacy import", func() {
	importLegacy := func(ctx SpecContext, files zip.Files) project.Project {
		GinkgoHelper()
		return MustSucceed(importFiles(ctx, files, "Legacy Project.zip"))
	}
	logLayout := map[string]map[string]any{
		"k1": {"key": "k1", "type": "log", "name": "Metrics"},
	}

	It("Should name the project after the filename", func(ctx SpecContext) {
		proj := importLegacy(ctx, zip.Files{
			"LAYOUT.json": legacyLayoutFile(nil),
		})
		Expect(proj.Name).To(Equal("Legacy Project"))
		Expect(childrenOf(ctx, project.ResourceID(proj.Key))).To(BeEmpty())
	})

	DescribeTable("Should name a layout's component file after the layout",
		func(ctx SpecContext, filename string, extra map[string]any) {
			proj := importLegacy(ctx, zip.Files{
				"LAYOUT.json": legacyLayoutFile(logLayout),
				filename:      legacyLogState(extra),
			})
			children := childrenOf(ctx, project.ResourceID(proj.Key))
			Expect(children).To(HaveLen(1))
			Expect(children[0].ID.Type).To(Equal(resource.TypeLog))
			Expect(children[0].Name).To(Equal("Metrics"))
		},
		Entry("named after the layout", "Metrics.json", nil),
		Entry("named after the layout key", "k1.json", nil),
		Entry("matched by its body key", "State.json", map[string]any{"key": "k1"}),
		Entry("matched by its body name", "State.json",
			map[string]any{"name": "Metrics"}),
	)

	DescribeTable("Should import a lone surrogate escape as U+FFFD",
		func(ctx SpecContext, layout, member []byte, name string) {
			proj := importLegacy(
				ctx,
				zip.Files{"LAYOUT.json": layout, "k1.json": member},
			)
			children := childrenOf(ctx, project.ResourceID(proj.Key))
			Expect(children).To(HaveLen(1))
			Expect(children[0].ID.Type).To(Equal(resource.TypeLog))
			Expect(children[0].Name).To(Equal(name))
		},
		Entry("in the layout file",
			[]byte(`{"layouts":{"k1":{"key":"k1","type":"log","name":"Tank \ud83d"}}}`),
			legacyLogState(nil),
			"Tank \uFFFD",
		),
		Entry("in a member file",
			legacyLayoutFile(logLayout),
			[]byte(`{"version":"0.0.0","channels":[4],"name":"Tank \ud83d"}`),
			"Tank \uFFFD",
		),
	)

	It("Should skip layouts whose type is not a frozen legacy type", func(
		ctx SpecContext,
	) {
		proj := importLegacy(ctx, zip.Files{
			"LAYOUT.json": legacyLayoutFile(map[string]map[string]any{
				"m1": {"key": "m1", "type": "mosaic", "name": "Main"},
			}),
		})
		Expect(childrenOf(ctx, project.ResourceID(proj.Key))).To(BeEmpty())
	})

	It("Should import legacy task files through the leaf machinery", func(
		ctx SpecContext,
	) {
		t := createTask(ctx, "Sequence")
		env := MustSucceed(imexSvc.Export(ctx, db, task.ResourceID(t.Key)))
		proj := importLegacy(ctx, zip.Files{
			"LAYOUT.json": legacyLayoutFile(map[string]map[string]any{
				"t1": {"key": "t1", "type": "pagerduty_alert", "name": "Sequence"},
			}),
			"Sequence.json": MustSucceed(json.Marshal(env)),
		})
		// The recreated task parents under the rack, so the project stays empty.
		Expect(childrenOf(ctx, project.ResourceID(proj.Key))).To(BeEmpty())
		var tasks []task.Task
		Expect(taskSvc.NewRetrieve().
			Where(task.MatchNames("Sequence (1)")).
			Entries(&tasks).
			Exec(ctx, tx)).To(Succeed())
		Expect(tasks).To(HaveLen(1))
	})
})

func legacyTilingFile(
	layouts map[string]map[string]any,
	mosaics map[string]any,
) []byte {
	GinkgoHelper()
	return MustSucceed(json.Marshal(map[string]any{
		"layouts": layouts, "mosaics": mosaics,
	}))
}

func legacyLeaf(keys ...string) map[string]any {
	tabs := make([]any, len(keys))
	for i, k := range keys {
		tabs[i] = map[string]any{"tabKey": k}
	}
	return map[string]any{"key": 1, "tabs": tabs}
}

var _ = Describe("Legacy tiling", func() {
	importTiling := func(ctx SpecContext, files zip.Files) project.Project {
		GinkgoHelper()
		return MustSucceed(importFiles(ctx, files, "Legacy Project.zip"))
	}
	tiledLayouts := map[string]map[string]any{
		"main": {"key": "main", "type": "main", "name": "Main"},
		"k1":   {"key": "k1", "type": "log", "name": "Metrics"},
		"k2":   {"key": "k2", "type": "log", "name": "Pressure"},
	}
	twoLogFiles := func(extra zip.Files) zip.Files {
		GinkgoHelper()
		files := zip.Files{
			"Metrics.json":  legacyLogState(nil),
			"Pressure.json": legacyLogState(nil),
		}
		maps.Copy(files, extra)
		return files
	}

	It("Should recreate the main window's mosaic as a panel", func(ctx SpecContext) {
		proj := importTiling(ctx, twoLogFiles(zip.Files{
			"LAYOUT.json": legacyTilingFile(tiledLayouts, map[string]any{
				"main": map[string]any{"root": legacyLeaf("k1", "k2")},
			}),
		}))
		children := childrenOf(ctx, project.ResourceID(proj.Key))
		Expect(children).To(HaveLen(3))
		p := retrievePanel(ctx, childOfType(children, resource.TypePanel).ID)
		Expect(p.Name).To(Equal("Main"))
		l, ok := p.Root.Variant.(panel.LeafNode)
		Expect(ok).To(BeTrue())
		Expect(l.Tabs).To(HaveLen(2))
		for _, t := range l.Tabs {
			r, ok := t.Variant.(panel.ResourceTab)
			Expect(ok).To(BeTrue())
			Expect(children).To(ContainElement(HaveField("ID", r.Resource)))
		}
	})

	It("Should read a file synnax.json beside the layout as a member", func(
		ctx SpecContext,
	) {
		proj := importTiling(ctx, zip.Files{
			"synnax.json": legacyLogState(nil),
			"LAYOUT.json": legacyTilingFile(map[string]map[string]any{
				"main": {"key": "main", "type": "main", "name": "Main"},
				"k1":   {"key": "k1", "type": "log", "name": "synnax"},
			}, map[string]any{"main": map[string]any{"root": legacyLeaf("k1")}}),
		})
		Expect(proj.Name).To(Equal("Legacy Project"))
		Expect(childrenOf(ctx, project.ResourceID(proj.Key))).To(ConsistOf(
			HaveField("Name", "synnax"), HaveField("Name", "Main"),
		))
	})

	It("Should preserve split direction and fractional size", func(ctx SpecContext) {
		proj := importTiling(ctx, twoLogFiles(zip.Files{
			"LAYOUT.json": legacyTilingFile(tiledLayouts, map[string]any{
				"main": map[string]any{"root": map[string]any{
					"key":       1,
					"direction": "y",
					"size":      0.3,
					"first":     legacyLeaf("k1"),
					"last":      legacyLeaf("k2"),
				}},
			}),
		}))
		children := childrenOf(ctx, project.ResourceID(proj.Key))
		p := retrievePanel(ctx, childOfType(children, resource.TypePanel).ID)
		split, ok := p.Root.Variant.(panel.SplitNode)
		Expect(ok).To(BeTrue())
		Expect(split.Direction).To(Equal(spatial.DirectionY))
		Expect(float64(split.Size)).To(BeNumerically("~", 0.3, 1e-9))
	})

	It("Should fall back to an even split for a non-fractional size", func(
		ctx SpecContext,
	) {
		proj := importTiling(ctx, twoLogFiles(zip.Files{
			"LAYOUT.json": legacyTilingFile(tiledLayouts, map[string]any{
				"main": map[string]any{"root": map[string]any{
					"key":   1,
					"size":  250,
					"first": legacyLeaf("k1"),
					"last":  legacyLeaf("k2"),
				}},
			}),
		}))
		children := childrenOf(ctx, project.ResourceID(proj.Key))
		p := retrievePanel(ctx, childOfType(children, resource.TypePanel).ID)
		split, ok := p.Root.Variant.(panel.SplitNode)
		Expect(ok).To(BeTrue())
		Expect(split.Direction).To(Equal(spatial.DirectionX))
		Expect(float64(split.Size)).To(BeNumerically("~", 0.5, 1e-9))
	})

	It("Should drop unresolvable tabs and collapse emptied splits", func(
		ctx SpecContext,
	) {
		proj := importTiling(ctx, zip.Files{
			"LAYOUT.json": legacyTilingFile(tiledLayouts, map[string]any{
				"main": map[string]any{"root": map[string]any{
					"key":   1,
					"first": legacyLeaf("k1", "docs"),
					"last":  legacyLeaf("missing"),
				}},
			}),
			"Metrics.json":  legacyLogState(nil),
			"Pressure.json": legacyLogState(nil),
		})
		children := childrenOf(ctx, project.ResourceID(proj.Key))
		p := retrievePanel(ctx, childOfType(children, resource.TypePanel).ID)
		l, ok := p.Root.Variant.(panel.LeafNode)
		Expect(ok).To(BeTrue())
		Expect(l.Tabs).To(HaveLen(1))
	})

	It("Should create one panel per window named after its layout entry", func(
		ctx SpecContext,
	) {
		layouts := map[string]map[string]any{
			"main": {"key": "main", "type": "main", "name": "Main"},
			"w1":   {"key": "w1", "type": "mosaicWindow", "name": "Aux"},
			"k1":   {"key": "k1", "type": "log", "name": "Metrics"},
			"k2":   {"key": "k2", "type": "log", "name": "Pressure"},
		}
		proj := importTiling(ctx, twoLogFiles(zip.Files{
			"LAYOUT.json": legacyTilingFile(layouts, map[string]any{
				"main": map[string]any{"root": legacyLeaf("k1")},
				"w1":   map[string]any{"root": legacyLeaf("k2")},
			}),
		}))
		children := childrenOf(ctx, project.ResourceID(proj.Key))
		names := make([]string, 0, 2)
		for _, c := range children {
			if c.ID.Type == resource.TypePanel {
				names = append(names, c.Name)
			}
		}
		Expect(names).To(ConsistOf("Main", "Aux"))
	})

	It("Should import the documents alone when the tiling does not parse", func(
		ctx SpecContext,
	) {
		proj := importTiling(ctx, zip.Files{
			"LAYOUT.json": legacyTilingFile(map[string]map[string]any{
				"k1": {"key": "k1", "type": "log", "name": "Metrics"},
			}, map[string]any{"main": "garbage"}),
			"Metrics.json": legacyLogState(nil),
		})
		children := childrenOf(ctx, project.ResourceID(proj.Key))
		Expect(children).To(HaveLen(1))
		Expect(children[0].ID.Type).To(Equal(resource.TypeLog))
	})
})
