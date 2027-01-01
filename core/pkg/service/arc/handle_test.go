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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/project"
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
			Entry("that is a handle", "PumpStart", "PumpStart"),
			Entry("with a space", "Pump Start (2)", "Pump_Start_2"),
			Entry("with no letter of a handle", "\u538b\u529b", "arc"),
			Entry("that is a reserved word", "Con", "_Con"),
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
			Expect(d.Handle).To(Equal("PUMP_START_3"))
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

		It("Should keep the handle when the name changes", func(ctx SpecContext) {
			a := create(ctx, "Pump Start", "")
			Expect(w.Apply(ctx, a.Base().Key, arc.NewSetAction(
				arc.SetPayload{Path: []string{"name"}, Value: "Ignition"},
			))).To(Succeed())
			Expect(storedArc(ctx, a.Base().Key).Handle).To(Equal("Pump_Start"))
		})

		It("Should change the case of its own handle", func(ctx SpecContext) {
			a := create(ctx, "Pump Start", "")
			Expect(setHandle(ctx, a, "pump_start")).To(Succeed())
			Expect(storedArc(ctx, a.Base().Key).Handle).To(Equal("pump_start"))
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

		It("Should keep the module that StoredModules finds at a path", func(
			ctx SpecContext,
		) {
			base := func(i byte, in *folder.Key, raw string) arc.Base {
				b := textArc(raw)
				b.Key, b.Name, b.Folder = key(i), "fh_limits", in
				return b
			}
			lib := storeFolder(ctx, folder.Folder{Key: key(1), Name: "fh_lib"})
			store(ctx, arc.TypeAutomation, base(2, nil, "// automation"))
			store(ctx, arc.TypeModule, base(3, nil, "// module"))
			store(ctx, arc.TypeModule, base(4, &lib, "// in a folder"))
			check := func() {
				GinkgoHelper()
				read := svc.StoredModules(tx, nil)
				Expect(read(ctx, "fh_limits")).To(Equal("// module"))
				Expect(read(ctx, "fh_lib.fh_limits")).To(Equal("// in a folder"))
			}
			check()
			fill(ctx)
			check()
		})

		It("Should keep two module names that differ in case", func(ctx SpecContext) {
			a := store(ctx, arc.TypeModule, arc.Base{Key: key(1), Name: "fh_limits"})
			b := store(ctx, arc.TypeModule, arc.Base{Key: key(2), Name: "fh_Limits"})
			fill(ctx)
			Expect(storedArc(ctx, a).Handle).To(Equal("fh_limits"))
			Expect(storedArc(ctx, b).Handle).To(Equal("fh_Limits"))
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
			Expect(storedArc(ctx, global).Handle).To(Equal("FH_Start"))
			Expect(storedArc(ctx, inProject).Handle).To(Equal("FH_Start_2"))
		})

		It("Should leave the root and a stored handle alone", func(ctx SpecContext) {
			a := create(ctx, "Pump Start", "ignition")
			fill(ctx)
			Expect(storedArc(ctx, a.Base().Key).Handle).To(Equal("ignition"))
			Expect(storedFolder(ctx, root).Handle).To(BeEmpty())
		})
	})
})
