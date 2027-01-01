// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"context"
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Handles", func() {
	var (
		tx   gorp.Tx
		w    arc.Writer
		root folder.Key
	)
	BeforeEach(func(ctx SpecContext) {
		tx = DeferClose(db.OpenTx())
		w = svc.NewWriter(tx)
		root = rootFolder(ctx, tx).Key
	})
	refuse := func(message string) OmegaMatcher {
		return SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(message)),
		)
	}
	newNamed := func(t arc.Type, name, handle string) arc.Arc {
		return newArc(t, arc.Base{
			Name:   name,
			Handle: handle,
			Source: arc.Source{Variant: arc.TextSource{}},
		})
	}
	create := func(ctx SpecContext, name, handle string) arc.Arc {
		GinkgoHelper()
		a := newNamed(arc.TypeModule, name, handle)
		Expect(w.Create(ctx, &a)).To(Succeed())
		return a
	}
	createProject := func(ctx SpecContext, name string) *project.Key {
		GinkgoHelper()
		p := project.Project{Name: name}
		Expect(projectSvc.NewWriter(tx).Create(ctx, &p)).To(Succeed())
		return &p.Key
	}
	setHandle := func(ctx context.Context, a arc.Arc, handle string) error {
		return w.Apply(ctx, a.Base().Key, arc.NewSetAction(
			arc.SetPayload{Path: []string{"handle"}, Value: handle},
		))
	}
	rename := func(ctx context.Context, a arc.Arc, name string) error {
		return w.Apply(ctx, a.Base().Key, arc.NewSetAction(
			arc.SetPayload{Path: []string{"name"}, Value: name},
		))
	}
	storedArc := func(ctx SpecContext, key arc.Key) arc.Base {
		GinkgoHelper()
		var a arc.Arc
		Expect(svc.NewRetrieve().Where(arc.MatchKeys(key)).Entry(&a).Exec(ctx, tx)).
			To(Succeed())
		return a.Base()
	}
	storedFolder := func(ctx SpecContext, key folder.Key) folder.Folder {
		GinkgoHelper()
		var d folder.Folder
		Expect(svc.NewFolderRetrieve().
			Where(folder.MatchKeys(key)).
			Entry(&d).
			Exec(ctx, tx)).To(Succeed())
		return d
	}

	Describe("Create", func() {
		DescribeTable("Should make a handle from the name", func(
			ctx SpecContext, name, expected string,
		) {
			a := create(ctx, name, "")
			Expect(a.Base().Handle).To(Equal(expected))
			Expect(storedArc(ctx, a.Base().Key).Handle).To(Equal(expected))
		},
			Entry("that is a handle", "Pump_Start", "pump_start"),
			Entry("with a space", "Pump Start (2)", "pump_start_2"),
			Entry("with no letter of a handle", "\u538b\u529b", "arc"),
			Entry("that is a reserved word", "Con", "_con"),
			Entry("that is a standard module", "time", "time_2"),
		)

		It("Should number a made handle that another entry has in any case", func(
			ctx SpecContext,
		) {
			create(ctx, "Pump Start", "")
			Expect(create(ctx, "pump start", "").Base().Handle).
				To(Equal("pump_start_2"))
			d := folder.Folder{Name: "PUMP START"}
			Expect(w.CreateFolder(ctx, &d, root)).To(Succeed())
			Expect(d.Handle).To(Equal("pump_start_3"))
		})

		It("Should keep a given handle", func(ctx SpecContext) {
			Expect(create(ctx, "Pump Start", "Ignition").Base().Handle).
				To(Equal("Ignition"))
		})

		DescribeTable("Should refuse a handle", func(
			ctx SpecContext, handle, message string,
		) {
			create(ctx, "Pump Start", "pump_start")
			a := newNamed(arc.TypeAutomation, "Other", handle)
			Expect(w.Create(ctx, &a)).To(refuse(message))
			d := folder.Folder{Name: "Other", Handle: handle}
			Expect(w.CreateFolder(ctx, &d, root)).To(refuse(message))
		},
			Entry(
				"that an entry has",
				"pump_start",
				`handle "pump_start" is already used in this folder`,
			),
			Entry(
				"that an entry has in other letters",
				"Pump_Start",
				`handle "pump_start" is already used in this folder`,
			),
			Entry("of a standard module", "time", "is a standard module name"),
			Entry("that is the file of a folder", "Folder", "is a reserved word"),
			Entry("that is a device name of Windows", "COM1", "is a reserved word"),
			Entry("with a dash", "pump-start", "Handle must hold only letters"),
		)

		It("Should let two projects hold one handle that Global does not", func(
			ctx SpecContext,
		) {
			inProject := func(name string) arc.Arc {
				return newArc(arc.TypeModule, arc.Base{
					Name:    "Limits",
					Handle:  "limits",
					Project: createProject(ctx, name),
					Source:  arc.Source{Variant: arc.TextSource{}},
				})
			}
			a, b := inProject("handle_stand_3"), inProject("handle_stand_4")
			Expect(w.Create(ctx, &a)).To(Succeed())
			Expect(w.Create(ctx, &b)).To(Succeed())
			global := newNamed(arc.TypeModule, "Shared limits", "limits")
			Expect(w.Create(ctx, &global)).
				To(refuse(`handle "limits" is already used in a project`))
		})
	})

	Describe("Change", func() {
		It("Should take a free handle and keep the name", func(ctx SpecContext) {
			a := create(ctx, "Pump Start", "")
			Expect(setHandle(ctx, a, "ignition")).To(Succeed())
			stored := storedArc(ctx, a.Base().Key)
			Expect(stored.Handle).To(Equal("ignition"))
			Expect(stored.Name).To(Equal("Pump Start"))
		})

		It("Should follow the name until a person sets a handle", func(
			ctx SpecContext,
		) {
			a := create(ctx, "Pump Start", "")
			Expect(rename(ctx, a, "Ignition")).To(Succeed())
			Expect(storedArc(ctx, a.Base().Key).Handle).To(Equal("ignition"))
			Expect(setHandle(ctx, a, "start")).To(Succeed())
			Expect(rename(ctx, a, "Pump Start")).To(Succeed())
			stored := storedArc(ctx, a.Base().Key)
			Expect(stored.Handle).To(Equal("start"))
			Expect(stored.Name).To(Equal("Pump Start"))
		})

		It("Should follow the name to the first free number", func(ctx SpecContext) {
			create(ctx, "Ignition", "")
			a := create(ctx, "Pump Start", "")
			Expect(rename(ctx, a, "ignition")).To(Succeed())
			Expect(storedArc(ctx, a.Base().Key).Handle).To(Equal("ignition_2"))
		})

		It("Should keep a handle that the edit sets with the name", func(
			ctx SpecContext,
		) {
			a := create(ctx, "Pump Start", "")
			Expect(w.Apply(
				ctx,
				a.Base().Key,
				arc.NewSetAction(arc.SetPayload{
					Path: []string{"name"}, Value: "Ignition",
				}),
				arc.NewSetAction(arc.SetPayload{
					Path: []string{"handle"}, Value: "pump_start",
				}),
			)).To(Succeed())
			Expect(storedArc(ctx, a.Base().Key).Handle).To(Equal("pump_start"))
		})

		It("Should follow the name of a folder", func(ctx SpecContext) {
			lib := folder.Folder{Name: "Fuel side"}
			Expect(w.CreateFolder(ctx, &lib, root)).To(Succeed())
			Expect(w.ApplyFolder(ctx, lib.Key, folder.NewSetAction(
				folder.SetPayload{Path: []string{"name"}, Value: "Ox side"},
			))).To(Succeed())
			Expect(storedFolder(ctx, lib.Key).Handle).To(Equal("ox_side"))
		})

		It("Should change the case of its own handle", func(ctx SpecContext) {
			a := create(ctx, "Pump Start", "")
			Expect(setHandle(ctx, a, "Pump_Start")).To(Succeed())
			Expect(storedArc(ctx, a.Base().Key).Handle).To(Equal("Pump_Start"))
		})

		DescribeTable("Should refuse a handle", func(
			ctx SpecContext, handle, message string,
		) {
			create(ctx, "Pump Stop", "pump_stop")
			a := create(ctx, "Pump Start", "pump_start")
			Expect(setHandle(ctx, a, handle)).To(refuse(message))
		},
			Entry(
				"that an entry has in other letters",
				"PUMP_STOP",
				`handle "pump_stop" is already used in this folder`,
			),
			Entry("of a standard module", "time", "is a standard module name"),
			Entry("that is reserved", "folder", "is a reserved word"),
			Entry("that is empty", "", "it cannot be empty"),
		)
	})

	Describe("Move", func() {
		var lib folder.Folder
		BeforeEach(func(ctx SpecContext) {
			lib = folder.Folder{Name: "lib"}
			Expect(w.CreateFolder(ctx, &lib, root)).To(Succeed())
		})

		It("Should refuse a folder where the handle is taken", func(
			ctx SpecContext,
		) {
			first := create(ctx, "Limits", "limits")
			Expect(w.Move(ctx, root, lib.Key, first.ResourceID())).To(Succeed())
			second := create(ctx, "Other limits", "Limits")
			Expect(w.Move(ctx, root, lib.Key, second.ResourceID())).
				To(refuse(`handle "limits" is already used in this folder`))
		})

		It("Should refuse two stored entries that differ in case", func(
			ctx SpecContext,
		) {
			store := func(name string) arc.Arc {
				GinkgoHelper()
				a := defaults.Fill(newModule(arc.Base{
					Key: uuid.New(), Name: name, Handle: name, Folder: &root,
				}))
				Expect(gorp.NewCreate[arc.Key, *arc.Arc]().Entry(&a).Exec(ctx, tx)).
					To(Succeed())
				return a
			}
			a, b := store("limits"), store("Limits")
			Expect(w.Move(ctx, root, lib.Key, a.ResourceID(), b.ResourceID())).
				To(refuse("is already used in this folder"))
		})
	})

	Describe("Imports", func() {
		var lib folder.Folder
		BeforeEach(func(ctx SpecContext) {
			lib = folder.Folder{Name: "lib"}
			Expect(w.CreateFolder(ctx, &lib, root)).To(Succeed())
		})
		write := func(
			ctx SpecContext, t arc.Type, name, src string, b arc.Base,
		) arc.Arc {
			GinkgoHelper()
			b.Name = name
			b.Source = arc.Source{Variant: arc.TextSource{
				Text: text.Text{Doc: text.Create(src)},
			}}
			a := newArc(t, b)
			Expect(w.Create(ctx, &a)).To(Succeed())
			if b.Folder != nil {
				Expect(w.Move(ctx, root, *b.Folder, a.ResourceID())).To(Succeed())
			}
			return a
		}
		source := func(ctx SpecContext, a arc.Arc) string {
			GinkgoHelper()
			t, ok := MustSucceed2(svc.ReadText(ctx, tx, a.Base().Key))
			Expect(ok).To(BeTrue())
			return t.Source
		}
		module := func(ctx SpecContext, name string, b arc.Base) arc.Arc {
			GinkgoHelper()
			return write(ctx, arc.TypeModule, name, "", b)
		}
		program := func(ctx SpecContext, src string, b arc.Base) arc.Arc {
			GinkgoHelper()
			return write(ctx, arc.TypeAutomation, "Main "+uuid.New().String(), src, b)
		}

		It("Should follow a rename of the module", func(ctx SpecContext) {
			pump := module(ctx, "Pump", arc.Base{Folder: &lib.Key})
			user := program(ctx, "import lib.pump\npump.start()", arc.Base{})
			other := program(ctx, "import math\n", arc.Base{})
			Expect(rename(ctx, pump, "Main pump")).To(Succeed())
			Expect(source(ctx, user)).
				To(Equal("import lib.main_pump as pump\npump.start()"))
			Expect(source(ctx, other)).To(Equal("import math\n"))
		})

		It("Should follow a new handle, and keep an alias", func(ctx SpecContext) {
			pump := module(ctx, "Pump", arc.Base{})
			user := program(ctx, "import pump as p\n", arc.Base{})
			Expect(setHandle(ctx, pump, "main_pump")).To(Succeed())
			Expect(source(ctx, user)).To(Equal("import main_pump as p\n"))
		})

		It("Should follow a move of the module", func(ctx SpecContext) {
			pump := module(ctx, "Pump", arc.Base{})
			user := program(ctx, "import pump\n", arc.Base{})
			Expect(w.Move(ctx, root, lib.Key, pump.ResourceID())).To(Succeed())
			Expect(source(ctx, user)).To(Equal("import lib.pump\n"))
		})

		It("Should follow a folder, for each module below it", func(ctx SpecContext) {
			inner := folder.Folder{Name: "inner"}
			Expect(w.CreateFolder(ctx, &inner, lib.Key)).To(Succeed())
			module(ctx, "Valve", arc.Base{Folder: &inner.Key})
			pump := write(ctx, arc.TypeModule, "Pump",
				"import lib.inner.valve\n", arc.Base{Folder: &lib.Key})
			user := program(
				ctx,
				"import (\n    lib.pump\n    lib.inner.valve as v\n    library.pump as l\n)\n",
				arc.Base{},
			)
			Expect(w.ApplyFolder(ctx, lib.Key, folder.NewSetAction(
				folder.SetPayload{Path: []string{"name"}, Value: "Ox side"},
			))).To(Succeed())
			Expect(source(ctx, pump)).To(Equal("import ox_side.inner.valve\n"))
			Expect(source(ctx, user)).To(Equal(
				"import (\n    ox_side.pump\n    ox_side.inner.valve as v\n" +
					"    library.pump as l\n)\n",
			))
		})

		It("Should leave an import of another project's module", func(
			ctx SpecContext,
		) {
			three := createProject(ctx, "handle_stand_3")
			four := createProject(ctx, "handle_stand_4")
			pump := module(ctx, "Pump", arc.Base{Project: three})
			module(ctx, "Pump", arc.Base{Project: four})
			inThree := program(ctx, "import pump\n", arc.Base{Project: three})
			inFour := program(ctx, "import pump\n", arc.Base{Project: four})
			Expect(rename(ctx, pump, "Main pump")).To(Succeed())
			Expect(source(ctx, inThree)).To(Equal("import main_pump as pump\n"))
			Expect(source(ctx, inFour)).To(Equal("import pump\n"))
		})

		It("Should keep an import that no longer sees the module", func(
			ctx SpecContext,
		) {
			three := createProject(ctx, "handle_stand_3")
			own := folder.Folder{Name: "own", Project: three}
			Expect(w.CreateFolder(ctx, &own, root)).To(Succeed())
			pump := module(ctx, "Pump", arc.Base{})
			global := program(ctx, "import pump\n", arc.Base{})
			inThree := program(ctx, "import pump\n", arc.Base{Project: three})
			Expect(w.Move(ctx, root, own.Key, pump.ResourceID())).To(Succeed())
			Expect(source(ctx, global)).To(Equal("import pump\n"))
			Expect(source(ctx, inThree)).To(Equal("import own.pump\n"))
		})

		It("Should follow a folder that moves to another project with its importer",
			func(ctx SpecContext) {
				module(ctx, "Valve", arc.Base{Folder: &lib.Key})
				pump := write(ctx, arc.TypeModule, "Pump",
					"import lib.valve\n", arc.Base{Folder: &lib.Key})
				own := folder.Folder{
					Name: "own", Project: createProject(ctx, "handle_stand_3"),
				}
				Expect(w.CreateFolder(ctx, &own, root)).To(Succeed())
				Expect(w.Move(
					ctx, root, own.Key, folder.ResourceID(lib.Key),
				)).To(Succeed())
				Expect(source(ctx, pump)).To(Equal("import own.lib.valve\n"))
			},
		)

		DescribeTable("Should follow modules that move to a project with the importer",
			func(ctx SpecContext, importerFirst bool) {
				module(ctx, "Valve", arc.Base{Folder: &lib.Key})
				pump := module(ctx, "Pump", arc.Base{})
				user := program(
					ctx,
					"import (\n    pump\n    lib.valve\n)\n",
					arc.Base{},
				)
				own := folder.Folder{
					Name: "own", Project: createProject(ctx, "handle_stand_3"),
				}
				Expect(w.CreateFolder(ctx, &own, root)).To(Succeed())
				ids := []resource.ID{
					folder.ResourceID(lib.Key), pump.ResourceID(), user.ResourceID(),
				}
				if importerFirst {
					slices.Reverse(ids)
				}
				Expect(w.Move(ctx, root, own.Key, ids...)).To(Succeed())
				Expect(source(ctx, user)).
					To(Equal("import (\n    own.pump\n    own.lib.valve\n)\n"))
			},
			Entry("when the modules come first", false),
			Entry("when the importer comes first", true),
		)

		It("Should follow modules that leave a project with the importer", func(
			ctx SpecContext,
		) {
			three := createProject(ctx, "handle_stand_3")
			pump := module(ctx, "Pump", arc.Base{Project: three})
			user := program(ctx, "import pump\n", arc.Base{Project: three})
			Expect(w.Move(
				ctx, root, lib.Key, user.ResourceID(), pump.ResourceID(),
			)).To(Succeed())
			Expect(source(ctx, user)).To(Equal("import lib.pump\n"))
		})
	})

	DescribeTable("Should retrieve by handle", func(
		ctx SpecContext, where filter.String,
	) {
		a := create(ctx, "Pump Start", "ha_pump")
		create(ctx, "Pump Stop", "ha_other")
		var found []arc.Arc
		Expect(svc.NewRetrieve().
			Where(MustSucceed(arc.MatchWhere(arc.Where{Handle: &where}))).
			Entries(&found).
			Exec(ctx, tx)).To(Succeed())
		Expect(found).To(HaveLen(1))
		Expect(found[0].Base().Key).To(Equal(a.Base().Key))
	},
		Entry("that is equal", filter.String{Eq: new("ha_pump")}),
		Entry("in other letters", filter.String{
			Eq: new("HA_PUMP"), CaseInsensitive: true,
		}),
	)

	Describe("FillHandles", func() {
		// key returns keys whose order is the order of i.
		key := func(i byte) uuid.UUID { return uuid.UUID{0: i, 6: 0x40, 8: 0x80} }
		// store stores an Arc as a release before handles did.
		store := func(ctx SpecContext, t arc.Type, b arc.Base) arc.Key {
			GinkgoHelper()
			if b.Folder == nil {
				b.Folder = &root
			}
			a := defaults.Fill(newArc(t, b))
			Expect(gorp.NewCreate[arc.Key, *arc.Arc]().Entry(&a).Exec(ctx, tx)).
				To(Succeed())
			return b.Key
		}
		storeFolder := func(ctx SpecContext, d folder.Folder) folder.Key {
			GinkgoHelper()
			d.Parent = &root
			Expect(gorp.NewCreate[folder.Key, *folder.Folder]().
				Entry(&d).
				Exec(ctx, tx)).To(Succeed())
			return d.Key
		}
		source := func(src string) arc.Source {
			return arc.Source{Variant: arc.TextSource{
				Text: text.Text{Doc: text.Create(src)},
			}}
		}
		storedSource := func(ctx SpecContext, key arc.Key) string {
			GinkgoHelper()
			t, ok := MustSucceed2(svc.ReadText(ctx, tx, key))
			Expect(ok).To(BeTrue())
			return t.Source
		}
		fill := func(ctx SpecContext) {
			GinkgoHelper()
			Expect(svc.FillHandles(ctx, tx)).To(Succeed())
		}

		It("Should keep every path that an import can name", func(ctx SpecContext) {
			// The automation and the odd name have lower keys, and choose later.
			automation := store(ctx, arc.TypeAutomation, arc.Base{
				Key: key(1), Name: "fh_limits",
			})
			odd := store(ctx, arc.TypeModule, arc.Base{Key: key(2), Name: "fh limits"})
			module := store(ctx, arc.TypeModule, arc.Base{
				Key: key(3), Name: "fh_limits",
			})
			lib := storeFolder(ctx, folder.Folder{Key: key(4), Name: "fh_Lib"})
			inner := store(ctx, arc.TypeModule, arc.Base{
				Key: key(5), Name: "fh_limits", Folder: &lib,
			})
			fill(ctx)
			Expect(storedArc(ctx, module).Handle).To(Equal("fh_limits"))
			Expect(storedArc(ctx, inner).Handle).To(Equal("fh_limits"))
			Expect(storedFolder(ctx, lib).Handle).To(Equal("fh_Lib"))
			Expect(storedArc(ctx, odd).Handle).To(Equal("fh_limits_2"))
			Expect(storedArc(ctx, automation).Handle).To(Equal("fh_limits_3"))
		})

		It("Should number a name that differs in case, and its imports", func(
			ctx SpecContext,
		) {
			a := storeFolder(ctx, folder.Folder{Key: key(1), Name: "fh_lib"})
			b := storeFolder(ctx, folder.Folder{Key: key(2), Name: "fh_Lib"})
			lower := store(ctx, arc.TypeModule, arc.Base{
				Key: key(3), Name: "limits", Folder: &b,
			})
			upper := store(ctx, arc.TypeModule, arc.Base{
				Key: key(4), Name: "Limits", Folder: &b,
			})
			user := store(ctx, arc.TypeAutomation, arc.Base{
				Key:  key(5),
				Name: "fh_main",
				Source: source(
					"import (\n    fh_Lib.limits\n    fh_Lib.Limits\n    fh_lib.x\n)\n",
				),
			})
			fill(ctx)
			Expect(storedFolder(ctx, a).Handle).To(Equal("fh_lib"))
			Expect(storedFolder(ctx, b).Handle).To(Equal("fh_Lib_2"))
			Expect(storedArc(ctx, lower).Handle).To(Equal("limits"))
			Expect(storedArc(ctx, upper).Handle).To(Equal("Limits_2"))
			Expect(storedSource(ctx, user)).To(Equal(
				"import (\n    fh_Lib_2.limits\n    fh_Lib_2.Limits_2 as Limits\n" +
					"    fh_lib.x\n)\n",
			))
		})

		It("Should leave a name that is free to the entry that has it", func(
			ctx SpecContext,
		) {
			lower := store(ctx, arc.TypeModule, arc.Base{Key: key(1), Name: "fh_tank"})
			upper := store(ctx, arc.TypeModule, arc.Base{Key: key(2), Name: "fh_Tank"})
			second := store(ctx, arc.TypeModule, arc.Base{
				Key: key(3), Name: "fh_Tank_2",
			})
			user := store(ctx, arc.TypeAutomation, arc.Base{
				Key:    key(4),
				Name:   "fh_main",
				Source: source("import (\n    fh_Tank\n    fh_Tank_2\n)\n"),
			})
			fill(ctx)
			Expect(storedArc(ctx, lower).Handle).To(Equal("fh_tank"))
			Expect(storedArc(ctx, upper).Handle).To(Equal("fh_Tank_3"))
			Expect(storedArc(ctx, second).Handle).To(Equal("fh_Tank_2"))
			Expect(storedSource(ctx, user)).To(Equal(
				"import (\n    fh_Tank_3 as fh_Tank\n    fh_Tank_2\n)\n",
			))
		})

		It("Should follow a name that is a reserved word", func(ctx SpecContext) {
			lib := storeFolder(ctx, folder.Folder{Key: key(1), Name: "lambda"})
			valve := store(ctx, arc.TypeModule, arc.Base{
				Key: key(2), Name: "class", Folder: &lib,
			})
			user := store(ctx, arc.TypeAutomation, arc.Base{
				Key:    key(3),
				Name:   "fh_main",
				Source: source("import lambda.class\n"),
			})
			fill(ctx)
			Expect(storedFolder(ctx, lib).Handle).To(Equal("_lambda"))
			Expect(storedArc(ctx, valve).Handle).To(Equal("_class"))
			Expect(storedSource(ctx, user)).
				To(Equal("import _lambda._class as class\n"))
		})

		It("Should let a handle that it took from the name follow the next name", func(
			ctx SpecContext,
		) {
			lib := storeFolder(ctx, folder.Folder{Key: key(1), Name: "Sequence"})
			fill(ctx)
			Expect(storedFolder(ctx, lib).Handle).To(Equal("Sequence"))
			Expect(w.ApplyFolder(ctx, lib, folder.NewSetAction(
				folder.SetPayload{Path: []string{"name"}, Value: "Ignition"},
			))).To(Succeed())
			Expect(storedFolder(ctx, lib).Handle).To(Equal("ignition"))
		})

		It("Should let the global entries choose first", func(ctx SpecContext) {
			inProject := store(ctx, arc.TypeAutomation, arc.Base{
				Key:     key(1),
				Name:    "FH Start",
				Project: createProject(ctx, "handle_stand_3"),
			})
			global := store(ctx, arc.TypeAutomation, arc.Base{
				Key: key(2), Name: "FH Start",
			})
			fill(ctx)
			Expect(storedArc(ctx, global).Handle).To(Equal("fh_start"))
			Expect(storedArc(ctx, inProject).Handle).To(Equal("fh_start_2"))
		})

		It("Should leave the root and a stored handle alone", func(ctx SpecContext) {
			a := create(ctx, "Pump Start", "ignition")
			fill(ctx)
			Expect(storedArc(ctx, a.Base().Key).Handle).To(Equal("ignition"))
			Expect(storedFolder(ctx, root).Handle).To(BeEmpty())
		})
	})
})
