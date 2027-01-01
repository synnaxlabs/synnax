// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package text_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Broadcasts", func() {
	type frame = actions.Scoped[text.Key, text.Action]
	var (
		db  *gorp.DB
		svc *text.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
	})
	record := func() *Recorder[text.Key, text.Action] {
		rec := &Recorder[text.Key, text.Action]{}
		DeferCleanup(svc.Actions().OnChange(rec.Record))
		return rec
	}
	rename := func(name string) text.Action {
		return text.NewSetAction(
			text.SetPayload{Path: []string{"name"}, Value: name},
		)
	}

	It("Should broadcast a create with the dispatch key after the commit", func(
		ctx SpecContext,
	) {
		rec := record()
		s := text.Style{Name: "Banner", Size: 16, Weight: 600}
		tx := DeferClose(db.OpenTx())
		Expect(
			createOne(ctx, svc.NewWriter(tx).WithDispatchKey("dk"), &s),
		).To(Succeed())
		Expect(rec.Snapshot()).To(BeEmpty())
		Expect(tx.Commit(ctx)).To(Succeed())
		frames := rec.Snapshot()
		Expect(frames).To(ConsistOf(frame{
			Key:         s.Key,
			DispatchKey: "dk",
			Seq:         frames[0].Seq,
			ID:          frames[0].ID,
			Actions: []text.Action{
				text.NewCreateAction(text.CreatePayload{Style: s}),
			},
		}))
	})

	It("Should not broadcast a create that never commits", func(ctx SpecContext) {
		rec := record()
		tx := db.OpenTx()
		s := text.Style{Name: "Banner", Size: 16, Weight: 600}
		Expect(createOne(ctx, svc.NewWriter(tx), &s)).To(Succeed())
		Expect(tx.Close()).To(Succeed())
		Expect(rec.Snapshot()).To(BeEmpty())
	})

	Describe("Apply", func() {
		var s text.Style
		BeforeEach(func(ctx SpecContext) {
			s = text.Style{Name: "Banner", Size: 16, Weight: 600}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return createOne(ctx, svc.NewWriter(tx), &s)
			})).To(Succeed())
		})
		apply := func(ctx context.Context, acts ...text.Action) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					WithDispatchKey("dk").
					Apply(ctx, s.Key, acts...)
			})
		}

		It("Should broadcast the actions with the dispatch key", func(ctx SpecContext) {
			rec := record()
			acts := []text.Action{rename("Caption")}
			Expect(apply(ctx, acts...)).To(Succeed())
			frames := rec.Snapshot()
			Expect(frames).To(HaveExactElements(frame{
				Key:         s.Key,
				DispatchKey: "dk",
				Seq:         frames[0].Seq,
				ID:          frames[0].ID,
				Actions:     acts,
			}, frame{
				Key: s.Key,
				Seq: frames[1].Seq,
				ID:  frames[1].ID,
				Actions: []text.Action{
					text.NewSetAction(
						text.SetPayload{Path: []string{"handle"}, Value: "caption"},
					),
				},
			}))
		})

		It("Should broadcast nothing when an action fails", func(ctx SpecContext) {
			rec := record()
			Expect(apply(ctx, rename("Caption"), rename(""))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("name: required")),
			))
			Expect(rec.Snapshot()).To(BeEmpty())
		})
	})
})
