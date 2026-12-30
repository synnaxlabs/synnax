// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Folder dispatch", func() {
	type frame = actions.Scoped[folder.Key, folder.Action]
	var (
		root    folder.Key
		a, b    folder.Folder
		lib     folder.Folder
		created []folder.Key
	)
	write := func(ctx context.Context, fn func(arc.Writer) error) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return fn(svc.NewWriter(tx).WithDispatchKey("dk"))
		})
	}
	createFolder := func(
		ctx context.Context,
		name string,
		parent folder.Key,
	) folder.Folder {
		GinkgoHelper()
		d := folder.Folder{Name: name}
		Expect(write(ctx, func(w arc.Writer) error {
			return w.CreateFolder(ctx, &d, parent)
		})).To(Succeed())
		created = append(created, d.Key)
		return d
	}
	BeforeEach(func(ctx SpecContext) {
		created = nil
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			root = rootFolder(ctx, tx).Key
			return nil
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			for _, key := range slices.Backward(created) {
				Expect(write(ctx, func(w arc.Writer) error {
					return w.DeleteFolder(ctx, key)
				})).To(Succeed())
			}
		})
		a = createFolder(ctx, "dispatch_a", root)
		b = createFolder(ctx, "dispatch_b", root)
		lib = createFolder(ctx, "lib", a.Key)
	})
	set := func(path string, value any) folder.Action {
		return folder.NewSetAction(
			folder.SetPayload{Path: []string{path}, Value: value},
		)
	}
	apply := func(
		ctx context.Context,
		key folder.Key,
		acts ...folder.Action,
	) error {
		return write(ctx, func(w arc.Writer) error {
			return w.ApplyFolder(ctx, key, acts...)
		})
	}
	record := func() *Recorder[folder.Key, folder.Action] {
		rec := &Recorder[folder.Key, folder.Action]{}
		DeferCleanup(svc.OnFolderAction(rec.Record))
		return rec
	}
	retrieve := func(ctx context.Context) folder.Folder {
		GinkgoHelper()
		var res folder.Folder
		Expect(svc.NewFolderRetrieve().
			Where(folder.MatchKeys(lib.Key)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		return res
	}

	It("Should store the edited name and parent", func(ctx SpecContext) {
		Expect(apply(ctx, lib.Key, set("name", "core"), set("parent", b.Key))).
			To(Succeed())
		Expect(retrieve(ctx)).To(Equal(folder.Folder{
			Key:    lib.Key,
			Name:   "core",
			Parent: &b.Key,
		}))
	})

	DescribeTable("Should refuse an edit", func(
		ctx SpecContext,
		act func(context.Context) folder.Action,
		msg string,
	) {
		err := apply(ctx, lib.Key, act(ctx))
		Expect(err).To(MatchError(validate.ErrValidation))
		Expect(err).To(MatchError(ContainSubstring(msg)))
		Expect(retrieve(ctx)).To(Equal(lib))
	},
		Entry("of the key", func(context.Context) folder.Action {
			return set("key", uuid.New())
		}, `[key]: the path names no editable field`),
		Entry("that clears the parent", func(context.Context) folder.Action {
			return set("parent", nil)
		}, "parent: required"),
		Entry("to a name that is not an identifier", func(
			context.Context,
		) folder.Action {
			return set("name", "my lib")
		}, "must contain only letters, digits, and underscores"),
		Entry("to a name used in the parent", func(
			ctx context.Context,
		) folder.Action {
			createFolder(ctx, "taken", a.Key)
			return set("name", "taken")
		}, `name "taken" is already used`),
		Entry("to a parent that uses the name", func(
			ctx context.Context,
		) folder.Action {
			createFolder(ctx, "lib", b.Key)
			return set("parent", b.Key)
		}, `name "lib" is already used`),
		Entry("to a parent below the folder", func(
			ctx context.Context,
		) folder.Action {
			return set("parent", createFolder(ctx, "sub", lib.Key).Key)
		}, "would form a cycle"),
		Entry("to a parent that does not exist", func(
			context.Context,
		) folder.Action {
			return set("parent", uuid.New())
		}, "does not exist"),
	)

	It("Should refuse a change to the root", func(ctx SpecContext) {
		err := apply(ctx, root, set("name", "Automations"))
		Expect(err).To(MatchError(validate.ErrValidation))
		Expect(err).
			To(MatchError(ContainSubstring("root Arcs folder cannot be changed")))
	})

	It("Should broadcast a create and an applied batch", func(ctx SpecContext) {
		rec := record()
		d := createFolder(ctx, "created", b.Key)
		Expect(apply(ctx, lib.Key, set("name", "core"))).To(Succeed())
		frames := rec.Snapshot()
		Expect(frames).To(Equal([]frame{
			{
				Key:         d.Key,
				DispatchKey: "dk",
				Seq:         frames[0].Seq,
				ID:          frames[0].ID,
				Actions: []folder.Action{
					folder.NewCreateAction(folder.CreatePayload{Folder: d}),
				},
			},
			{
				Key:         lib.Key,
				DispatchKey: "dk",
				Seq:         frames[1].Seq,
				ID:          frames[1].ID,
				Actions:     []folder.Action{set("name", "core")},
			},
		}))
	})

	DescribeTable("Should broadcast the set that an edit route applies", func(
		ctx SpecContext,
		edit func(context.Context, arc.Writer) error,
		path string,
		value func() any,
	) {
		rec := record()
		Expect(write(ctx, func(w arc.Writer) error {
			return edit(ctx, w)
		})).To(Succeed())
		frames := rec.Snapshot()
		Expect(frames).To(HaveLen(1))
		Expect(frames[0].Key).To(Equal(lib.Key))
		Expect(frames[0].Actions).
			To(Equal([]folder.Action{set(path, value())}))
	},
		Entry("for a rename", func(ctx context.Context, w arc.Writer) error {
			return w.RenameFolder(ctx, lib.Key, "core")
		}, "name", func() any { return "core" }),
		Entry("for a move", func(ctx context.Context, w arc.Writer) error {
			return w.Move(ctx, a.Key, b.Key, lib.ResourceID())
		}, "parent", func() any { return b.Key }),
	)
})
