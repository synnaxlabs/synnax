// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package project_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Dispatch", func() {
	type frame = actions.Scoped[project.Key, project.Action]
	var p project.Project
	write := func(ctx context.Context, fn func(project.Writer) error) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			return fn(svc.NewWriter(tx).WithDispatchKey("dk"))
		})
	}
	BeforeEach(func(ctx SpecContext) {
		p = project.Project{Name: uuid.New().String()}
		Expect(write(ctx, func(w project.Writer) error {
			return w.Create(ctx, &p)
		})).To(Succeed())
	})
	set := func(path string, value any) project.Action {
		return project.NewSetAction(
			project.SetPayload{Path: []string{path}, Value: value},
		)
	}
	apply := func(ctx context.Context, acts ...project.Action) error {
		return write(
			ctx,
			func(w project.Writer) error { return w.Apply(ctx, p.Key, acts...) },
		)
	}
	record := func() *Recorder[project.Key, project.Action] {
		rec := &Recorder[project.Key, project.Action]{}
		DeferCleanup(svc.Actions().OnChange(rec.Record))
		return rec
	}
	retrieve := func(ctx context.Context) project.Project {
		GinkgoHelper()
		var res project.Project
		Expect(svc.NewRetrieve().
			Where(project.MatchKeys(p.Key)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		return res
	}

	It("Should store the edited name", func(ctx SpecContext) {
		name := uuid.New().String()
		Expect(apply(ctx, set("name", name))).To(Succeed())
		Expect(retrieve(ctx)).To(Equal(project.Project{
			Key: p.Key, Handle: handle.From(name, ""), Name: name,
		}))
	})

	It("Should refuse a path outside the editable fields", func(ctx SpecContext) {
		err := apply(ctx, set("key", uuid.New()))
		Expect(err).To(MatchError(validate.ErrValidation))
		Expect(
			err,
		).To(MatchError(ContainSubstring(`[key]: the path names no editable field`)))
		Expect(retrieve(ctx)).To(Equal(p))
	})

	It("Should refuse a set of a group", func(ctx SpecContext) {
		err := apply(ctx, set("group", uuid.New()))
		Expect(err).To(MatchError(validate.ErrValidation))
		Expect(
			err,
		).To(MatchError(ContainSubstring(`[group]: the path names no editable field`)))
		Expect(retrieve(ctx)).To(Equal(p))
	})

	It("Should broadcast a create and an applied batch", func(ctx SpecContext) {
		rec := record()
		created := project.Project{Name: uuid.New().String()}
		name := uuid.New().String()
		Expect(write(ctx, func(w project.Writer) error {
			return w.Create(ctx, &created)
		})).To(Succeed())
		Expect(apply(ctx, set("name", name))).To(Succeed())
		frames := rec.Snapshot()
		Expect(frames).To(Equal([]frame{
			{
				Key:         created.Key,
				DispatchKey: "dk",
				Seq:         frames[0].Seq,
				ID:          frames[0].ID,
				Actions: []project.Action{
					project.NewCreateAction(project.CreatePayload{Project: created}),
				},
			},
			{
				Key:         p.Key,
				DispatchKey: "dk",
				Seq:         frames[1].Seq,
				ID:          frames[1].ID,
				Actions:     []project.Action{set("name", name)},
			},
			{
				Key:     p.Key,
				Seq:     frames[2].Seq,
				ID:      frames[2].ID,
				Actions: []project.Action{set("handle", handle.From(name, ""))},
			},
		}))
	})

	It("Should broadcast the set of a rename", func(ctx SpecContext) {
		rec := record()
		name := uuid.New().String()
		Expect(write(ctx, func(w project.Writer) error {
			return w.Rename(ctx, p.Key, name)
		})).To(Succeed())
		frames := rec.Snapshot()
		Expect(frames).To(HaveLen(2))
		Expect(frames[0].Actions).To(Equal([]project.Action{set("name", name)}))
		Expect(frames[1].Actions).
			To(Equal([]project.Action{set("handle", handle.From(name, ""))}))
	})
})
