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
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Folder dispatch", func() {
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
			Handle: "lib",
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
		Entry("to a handle that is not an identifier", func(
			context.Context,
		) folder.Action {
			return set("handle", "my lib")
		}, "handle: Handle must hold only letters, digits, and underscores"),
		Entry("that clears the handle", func(context.Context) folder.Action {
			return set("handle", "")
		}, "handle: a handle can change, but it cannot be empty"),
		Entry("to a handle used in the parent in other letters", func(
			ctx context.Context,
		) folder.Action {
			createFolder(ctx, "taken", a.Key)
			return set("handle", "Taken")
		}, `handle "taken" is already used in this folder`),
		Entry("to a name used in the parent", func(
			ctx context.Context,
		) folder.Action {
			createFolder(ctx, "taken", a.Key)
			return set("name", "taken")
		}, `name: a folder with this name already exists in the folder "dispatch_a"`),
		Entry("to a parent that uses the name", func(
			ctx context.Context,
		) folder.Action {
			createFolder(ctx, "lib", b.Key)
			return set("parent", b.Key)
		}, `name: a folder named "lib" already exists in the folder "dispatch_b"`),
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
})
