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
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Folders", func() {
	var (
		tx   gorp.Tx
		w    arc.Writer
		root folder.Key
	)
	parentsOf := func(ctx SpecContext, id resource.ID) []resource.ID {
		GinkgoHelper()
		key := MustSucceed(resource.ParseUUIDKey(id))
		var parent *folder.Key
		if id.Type == resource.TypeArc {
			var a arc.Arc
			Expect(svc.NewRetrieve().
				Where(arc.MatchKeys(key)).
				Entry(&a).
				Exec(ctx, tx)).To(Succeed())
			parent = a.Base().Folder
		} else {
			var d folder.Folder
			Expect(svc.NewFolderRetrieve().
				Where(folder.MatchKeys(key)).
				Entry(&d).
				Exec(ctx, tx)).To(Succeed())
			parent = d.Parent
		}
		if parent == nil {
			return nil
		}
		return []resource.ID{folder.ResourceID(*parent)}
	}
	createFolder := func(
		ctx SpecContext,
		name string,
		parent folder.Key,
	) folder.Folder {
		GinkgoHelper()
		d := folder.Folder{Name: name}
		Expect(w.CreateFolder(ctx, &d, parent)).To(Succeed())
		return d
	}
	createArc := func(ctx SpecContext, name string, t arc.Type) arc.Arc {
		GinkgoHelper()
		a := newArc(
			t,
			arc.Base{Name: name, Source: arc.Source{Variant: arc.TextSource{}}},
		)
		Expect(w.Create(ctx, &a)).To(Succeed())
		return a
	}
	BeforeEach(func(ctx SpecContext) {
		tx = DeferClose(db.OpenTx())
		w = svc.NewWriter(tx)
		r := rootFolder(ctx, tx)
		Expect(r.Name).To(Equal("Arcs"))
		root = r.Key
	})

	Describe("Root", func() {
		It("Should reject renaming the root", func(ctx SpecContext) {
			Expect(renameFolder(ctx, w, root, "Automations")).
				To(MatchError(ContainSubstring("root Arcs folder cannot be changed")))
		})
		It("Should reject moving the root", func(ctx SpecContext) {
			lib := createFolder(ctx, "lib", root)
			Expect(w.Move(ctx, root, lib.Key, folder.ResourceID(root))).
				To(MatchError(ContainSubstring("root Arcs folder cannot be moved")))
		})
		It("Should reject deleting the root", func(ctx SpecContext) {
			Expect(w.DeleteFolder(ctx, root)).
				To(MatchError(ContainSubstring("root Arcs folder cannot be deleted")))
		})
	})

	Describe("Create", func() {
		It("Should create a folder under its parent", func(ctx SpecContext) {
			lib := createFolder(ctx, "lib", root)
			sub := createFolder(ctx, "sub", lib.Key)
			Expect(parentsOf(ctx, sub.ResourceID())).To(ConsistOf(lib.ResourceID()))
		})
		It("Should reject a name used in the folder", func(ctx SpecContext) {
			createArc(ctx, "shared", arc.TypeModule)
			d := folder.Folder{Name: "shared"}
			Expect(w.CreateFolder(ctx, &d, root)).
				To(MatchError(HaveSuffix(
					"name: an Arc with this name already exists",
				)))
		})
		It("Should allow one name in two folders", func(ctx SpecContext) {
			a := createFolder(ctx, "a", root)
			b := createFolder(ctx, "b", root)
			createFolder(ctx, "same", a.Key)
			createFolder(ctx, "same", b.Key)
		})
		It(
			"Should reject the handle of a standard module directly under the root",
			func(ctx SpecContext) {
				d := folder.Folder{Name: "Time", Handle: "time"}
				Expect(w.CreateFolder(ctx, &d, root)).
					To(MatchError(ContainSubstring("is a standard module name")))
			},
		)
		It("Should allow the handle of a standard module in a folder", func(
			ctx SpecContext,
		) {
			lib := createFolder(ctx, "lib", root)
			Expect(createFolder(ctx, "time", lib.Key).Handle).To(Equal("time"))
		})
	})

	Describe("Rename", func() {
		It("Should rename a folder", func(ctx SpecContext) {
			lib := createFolder(ctx, "lib", root)
			Expect(renameFolder(ctx, w, lib.Key, "core")).To(Succeed())
			var res folder.Folder
			Expect(svc.NewFolderRetrieve().
				Where(folder.MatchKeys(lib.Key)).
				Entry(&res).
				Exec(ctx, tx)).To(Succeed())
			Expect(res.Name).To(Equal("core"))
		})
		It("Should reject a name used in the folder", func(ctx SpecContext) {
			createFolder(ctx, "taken", root)
			lib := createFolder(ctx, "lib", root)
			Expect(renameFolder(ctx, w, lib.Key, "taken")).
				To(MatchError(HaveSuffix(
					"name: a folder with this name already exists",
				)))
		})
	})

	Describe("Delete", func() {
		It("Should delete an empty folder", func(ctx SpecContext) {
			lib := createFolder(ctx, "lib", root)
			Expect(w.DeleteFolder(ctx, lib.Key)).To(Succeed())
			var res folder.Folder
			Expect(svc.NewFolderRetrieve().
				Where(folder.MatchKeys(lib.Key)).
				Entry(&res).
				Exec(ctx, tx)).To(MatchError(query.ErrNotFound))
		})
		It("Should reject deleting a folder that is not empty", func(
			ctx SpecContext,
		) {
			lib := createFolder(ctx, "lib", root)
			createFolder(ctx, "sub", lib.Key)
			Expect(w.DeleteFolder(ctx, lib.Key)).
				To(MatchError(ContainSubstring(`folder "lib" is not empty`)))
		})
		It("Should reject deleting a folder that holds an Arc", func(
			ctx SpecContext,
		) {
			lib := createFolder(ctx, "lib", root)
			m := createArc(ctx, "m", arc.TypeModule)
			Expect(w.Move(ctx, root, lib.Key, m.ResourceID())).To(Succeed())
			Expect(w.DeleteFolder(ctx, lib.Key)).
				To(MatchError(ContainSubstring(`folder "lib" is not empty`)))
		})
	})

	Describe("Move", func() {
		It(
			"Should move an Arc into a folder with one parent",
			func(ctx SpecContext) {
				lib := createFolder(ctx, "lib", root)
				m := createArc(ctx, "m", arc.TypeModule)
				Expect(w.Move(ctx, root, lib.Key, m.ResourceID())).To(Succeed())
				Expect(parentsOf(ctx, m.ResourceID())).To(ConsistOf(lib.ResourceID()))
			},
		)
		It("Should move a folder with its entries", func(ctx SpecContext) {
			a := createFolder(ctx, "a", root)
			b := createFolder(ctx, "b", root)
			m := createArc(ctx, "m", arc.TypeModule)
			Expect(w.Move(ctx, root, a.Key, m.ResourceID())).To(Succeed())
			Expect(w.Move(ctx, root, b.Key, a.ResourceID())).To(Succeed())
			Expect(parentsOf(ctx, a.ResourceID())).To(ConsistOf(b.ResourceID()))
			Expect(parentsOf(ctx, m.ResourceID())).To(ConsistOf(a.ResourceID()))
		})
		It("Should leave an entry moved into its own folder", func(
			ctx SpecContext,
		) {
			m := createArc(ctx, "m", arc.TypeModule)
			Expect(w.Move(ctx, root, root, m.ResourceID())).To(Succeed())
			Expect(parentsOf(ctx, m.ResourceID())).
				To(ConsistOf(folder.ResourceID(root)))
		})
		It("Should reject an entry that is not in the source", func(
			ctx SpecContext,
		) {
			a := createFolder(ctx, "a", root)
			b := createFolder(ctx, "b", root)
			m := createArc(ctx, "m", arc.TypeModule)
			Expect(w.Move(ctx, a.Key, b.Key, m.ResourceID())).
				To(MatchError(ContainSubstring(`"m" is not in the source folder`)))
			Expect(parentsOf(ctx, m.ResourceID())).
				To(ConsistOf(folder.ResourceID(root)))
		})
		It("Should reject a batch with one entry outside the source", func(
			ctx SpecContext,
		) {
			a := createFolder(ctx, "a", root)
			b := createFolder(ctx, "b", root)
			inRoot := createArc(ctx, "in_root", arc.TypeModule)
			inA := createArc(ctx, "in_a", arc.TypeModule)
			Expect(w.Move(ctx, root, a.Key, inA.ResourceID())).To(Succeed())
			Expect(w.Move(
				ctx, root, b.Key, inRoot.ResourceID(), inA.ResourceID(),
			)).To(MatchError(ContainSubstring(`"in_a" is not in the source folder`)))
			Expect(parentsOf(ctx, inRoot.ResourceID())).
				To(ConsistOf(folder.ResourceID(root)))
			Expect(parentsOf(ctx, inA.ResourceID())).To(ConsistOf(a.ResourceID()))
		})
		It("Should reject a move that duplicates a name", func(ctx SpecContext) {
			lib := createFolder(ctx, "lib", root)
			first := createArc(ctx, "m", arc.TypeModule)
			Expect(w.Move(ctx, root, lib.Key, first.ResourceID())).To(Succeed())
			second := createArc(ctx, "m", arc.TypeModule)
			Expect(w.Move(ctx, root, lib.Key, second.ResourceID())).
				To(MatchError(ContainSubstring(
					`name: an Arc named "m" already exists in the folder "lib"`,
				)))
		})
		It("Should name only the nested folder that holds the name", func(
			ctx SpecContext,
		) {
			outer := createFolder(ctx, "outer", root)
			inner := createFolder(ctx, "inner", outer.Key)
			first := createArc(ctx, "m", arc.TypeModule)
			Expect(w.Move(ctx, root, inner.Key, first.ResourceID())).To(Succeed())
			second := createArc(ctx, "m", arc.TypeModule)
			Expect(w.Move(ctx, root, inner.Key, second.ResourceID())).
				To(MatchError(
					`name: an Arc named "m" already exists in the folder "inner"`,
				))
			d := folder.Folder{Name: "m"}
			Expect(w.CreateFolder(ctx, &d, inner.Key)).
				To(MatchError(
					`name: an Arc with this name already exists in the folder "inner"`,
				))
		})
		It("Should reject two legacy entries of one name moved together", func(
			ctx SpecContext,
		) {
			lib := createFolder(ctx, "lib", root)
			// Stored without the name rules, as Arcs migrated from a release before
			// the rules are.
			first := newAutomation(
				arc.Base{Key: uuid.New(), Name: "dup", Folder: &root},
			)
			second := newAutomation(
				arc.Base{Key: uuid.New(), Name: "dup", Folder: &root},
			)
			first = defaults.Fill(first)
			second = defaults.Fill(second)
			Expect(gorp.NewCreate[arc.Key, *arc.Arc]().
				Entries(&[]*arc.Arc{&first, &second}).
				Exec(ctx, tx)).To(Succeed())
			Expect(w.Move(ctx, root, lib.Key, first.ResourceID(), second.ResourceID())).
				To(MatchError(ContainSubstring(`two of the moved entries are named "dup"`)))
		})
		It("Should reject moving a folder into itself", func(ctx SpecContext) {
			lib := createFolder(ctx, "lib", root)
			Expect(w.Move(ctx, root, lib.Key, lib.ResourceID())).
				To(MatchError(validate.ErrValidation))
		})
		It("Should reject moving a folder below itself", func(ctx SpecContext) {
			lib := createFolder(ctx, "lib", root)
			sub := createFolder(ctx, "sub", lib.Key)
			Expect(w.Move(ctx, root, sub.Key, lib.ResourceID())).
				To(MatchError(ContainSubstring("would form a cycle")))
		})
		It("Should reject moving a resource of another type", func(ctx SpecContext) {
			lib := createFolder(ctx, "lib", root)
			other := resource.ID{Type: resource.TypeChannel, Key: "1"}
			Expect(w.Move(ctx, root, lib.Key, other)).
				To(MatchError(ContainSubstring("cannot go in an Arc folder")))
		})
	})

	Describe("SetFolder", func() {
		setFolder := func(ctx SpecContext, a arc.Arc, d folder.Key) error {
			return w.Apply(
				ctx,
				a.Base().Key,
				arc.NewSetFolderAction(arc.SetFolderPayload{Folder: d}),
			)
		}
		It("Should move an Arc into a folder", func(ctx SpecContext) {
			lib := createFolder(ctx, "lib", root)
			m := createArc(ctx, "m", arc.TypeModule)
			Expect(setFolder(ctx, m, lib.Key)).To(Succeed())
			Expect(parentsOf(ctx, m.ResourceID())).To(ConsistOf(lib.ResourceID()))
		})
		It("Should move an Arc back to the root", func(ctx SpecContext) {
			lib := createFolder(ctx, "lib", root)
			m := createArc(ctx, "m", arc.TypeModule)
			Expect(setFolder(ctx, m, lib.Key)).To(Succeed())
			Expect(setFolder(ctx, m, root)).To(Succeed())
			Expect(parentsOf(ctx, m.ResourceID())).
				To(ConsistOf(folder.ResourceID(root)))
		})
		It("Should reject a name used in the folder", func(ctx SpecContext) {
			lib := createFolder(ctx, "lib", root)
			first := createArc(ctx, "m", arc.TypeModule)
			Expect(setFolder(ctx, first, lib.Key)).To(Succeed())
			second := createArc(ctx, "m", arc.TypeModule)
			Expect(setFolder(ctx, second, lib.Key)).
				To(MatchError(ContainSubstring(
					`name: an Arc named "m" already exists in the folder "lib"`,
				)))
			Expect(parentsOf(ctx, second.ResourceID())).
				To(ConsistOf(folder.ResourceID(root)))
		})
		It(
			"Should reject the handle of a standard module directly under the root",
			func(ctx SpecContext) {
				lib := createFolder(ctx, "lib", root)
				// A new Arc goes in the root, so the spec stores this one directly.
				m := newModule(arc.Base{
					Key: uuid.New(), Name: "Time", Handle: "time", Folder: &lib.Key,
				})
				m = defaults.Fill(m)
				Expect(gorp.NewCreate[arc.Key, *arc.Arc]().
					Entry(&m).
					Exec(ctx, tx)).To(Succeed())
				Expect(setFolder(ctx, m, root)).
					To(MatchError(ContainSubstring("is a standard module name")))
				Expect(parentsOf(ctx, m.ResourceID())).To(ConsistOf(lib.ResourceID()))
			},
		)
		It("Should reject a folder that does not exist", func(ctx SpecContext) {
			m := createArc(ctx, "m", arc.TypeModule)
			Expect(setFolder(ctx, m, uuid.New())).
				To(MatchError(ContainSubstring("does not exist")))
		})
	})

	Describe("Arc names", func() {
		DescribeTable("Should accept any name", func(ctx SpecContext, t arc.Type) {
			Expect(createArc(ctx, "My Arc (2)", t).Base().Name).To(Equal("My Arc (2)"))
		},
			Entry("of an automation", arc.TypeAutomation),
			Entry("of a module", arc.TypeModule),
		)
		It("Should reject a new Arc whose name is used in the root", func(
			ctx SpecContext,
		) {
			createFolder(ctx, "lib", root)
			a := newModule(
				arc.Base{Name: "lib", Source: arc.Source{Variant: arc.TextSource{}}},
			)
			Expect(w.Create(ctx, &a)).
				To(MatchError(HaveSuffix(
					"name: a folder with this name already exists",
				)))
		})
		It("Should reject a rename by upsert that duplicates a name", func(
			ctx SpecContext,
		) {
			createArc(ctx, "taken", arc.TypeModule)
			a := createArc(ctx, "free", arc.TypeModule)
			b := a.Base()
			b.Name = "taken"
			a.SetBase(b)
			Expect(w.Create(ctx, &a)).To(MatchError(HaveSuffix(
				"name: an Arc with this name already exists",
			)))
		})
		It("Should reject a rename to a name used in the folder", func(
			ctx SpecContext,
		) {
			createArc(ctx, "taken", arc.TypeAutomation)
			a := createArc(ctx, "free", arc.TypeAutomation)
			Expect(w.Apply(ctx, a.Base().Key, arc.NewSetAction(
				arc.SetPayload{Path: []string{"name"}, Value: "taken"},
			))).To(MatchError(HaveSuffix(
				"name: an Arc with this name already exists",
			)))
		})
	})

	Describe("WithNamesInErrors", func() {
		var taken, free arc.Arc
		var inner folder.Folder
		BeforeEach(func(ctx SpecContext) {
			taken = createArc(ctx, "taken", arc.TypeAutomation)
			free = createArc(ctx, "free", arc.TypeAutomation)
			inner = createFolder(ctx, "inner", root)
			d := folder.Folder{Name: "taken"}
			Expect(w.CreateFolder(ctx, &d, inner.Key)).To(Succeed())
		})
		const (
			short = "name: an Arc with this name already exists"
			named = `name: an Arc named "taken" already exists`
			moved = `name: a folder named "taken" already exists in the folder "inner"`
		)
		DescribeTable(
			"Should put a used name in the error of each edit",
			func(
				ctx SpecContext,
				edit func(context.Context, arc.Writer) error,
				without, with string,
			) {
				Expect(
					edit(ctx, w.WithNamesInErrors()),
				).To(MatchError(HaveSuffix(with)))
				Expect(edit(ctx, w)).To(MatchError(HaveSuffix(without)))
			},
			Entry("a create of an Arc", func(ctx context.Context, w arc.Writer) error {
				a := newModule(arc.Base{
					Name: "taken", Source: arc.Source{Variant: arc.TextSource{}},
				})
				return w.Create(ctx, &a)
			}, short, named),
			Entry(
				"a create of a folder",
				func(ctx context.Context, w arc.Writer) error {
					d := folder.Folder{Name: "taken"}
					return w.CreateFolder(ctx, &d, root)
				},
				short,
				named,
			),
			Entry("a rename", func(ctx context.Context, w arc.Writer) error {
				return w.Apply(ctx, free.Base().Key, arc.NewSetAction(
					arc.SetPayload{Path: []string{"name"}, Value: "taken"},
				))
			}, short, named),
			Entry("a move, which always names it", func(
				ctx context.Context, w arc.Writer,
			) error {
				return w.Move(ctx, root, inner.Key, taken.ResourceID())
			}, moved, moved),
		)
	})

	Describe("Ownership", func() {
		It("Should refuse a group created in a folder", func(ctx SpecContext) {
			Expect(groupSvc.NewWriter(tx).Create(ctx, &group.Group{
				Name:   "g",
				Parent: new(folder.ResourceID(root)),
			})).To(MatchError(ContainSubstring(
				`must be a group, project, or rack, got "arc_folder"`,
			)))
		})
	})
})

var _ = Describe("Dispatched Arc names", func() {
	It("Should reject a dispatched rename that duplicates a name", func(
		ctx SpecContext,
	) {
		taken := newAutomation(
			arc.Base{
				Name:   "dispatch_taken",
				Source: arc.Source{Variant: arc.TextSource{}},
			},
		)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &taken)
		})).To(Succeed())
		renamed := newAutomation(
			arc.Base{
				Name:   "dispatch_free",
				Source: arc.Source{Variant: arc.TextSource{}},
			},
		)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &renamed)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					Delete(ctx, taken.Base().Key, renamed.Base().Key)
			})).To(Succeed())
		})
		Expect(dispatch(ctx, renamed.Base().Key, "", []arc.Action{
			arc.NewSetAction(
				arc.SetPayload{Path: []string{"name"}, Value: "dispatch_taken"},
			),
		})).To(MatchError(HaveSuffix(
			"name: an Arc with this name already exists",
		)))
	})
})

var _ = Describe("Move broadcast", func() {
	It("Should attach a set of the folder to the transaction of the move", func(
		ctx SpecContext,
	) {
		root := rootFolder(ctx, db).Key
		lib := folder.Folder{Name: "moved_into"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).CreateFolder(ctx, &lib, root)
		})).To(Succeed())
		a := newArc(arc.TypeModule, arc.Base{
			Name:   "moved",
			Source: arc.Source{Variant: arc.TextSource{}},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, a.Base().Key)
			})).To(Succeed())
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).DeleteFolder(ctx, lib.Key)
			})).To(Succeed())
		})
		rec := &Recorder[arc.Key, arc.Action]{}
		DeferCleanup(svc.OnAction(rec.Record))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Move(ctx, root, lib.Key, a.ResourceID())
		})).To(Succeed())
		seen := rec.Snapshot()
		Expect(seen).To(HaveLen(1))
		Expect(seen[0].Key).To(Equal(a.Base().Key))
		Expect(seen[0].Actions).To(Equal([]arc.Action{
			arc.NewSetFolderAction(arc.SetFolderPayload{Folder: lib.Key}),
		}))
	})
})
