// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package scale_test

import (
	"context"
	"encoding/json/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	. "github.com/synnaxlabs/synnax/pkg/service/actions/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/scale"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Broadcasts", func() {
	type frame = actions.Scoped[scale.Key, scale.Action]
	var (
		db  *gorp.DB
		svc *scale.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(scale.OpenService(ctx, scale.ServiceConfig{DB: db}))
	})
	record := func() *Recorder[scale.Key, scale.Action] {
		rec := &Recorder[scale.Key, scale.Action]{}
		DeferCleanup(svc.Actions().OnChange(rec.Record))
		return rec
	}
	rename := func(name string) scale.Action {
		return scale.NewSetAction(
			scale.SetPayload{Path: []string{"name"}, Value: name},
		)
	}

	It("Should broadcast a create with the dispatch key after the commit", func(
		ctx SpecContext,
	) {
		rec := record()
		s := scale.Scale{Name: "PT-104", Curve: line}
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
			Actions: []scale.Action{
				scale.NewCreateAction(scale.CreatePayload{Scale: s}),
			},
		}))
	})

	It("Should not broadcast a create that never commits", func(ctx SpecContext) {
		rec := record()
		tx := db.OpenTx()
		s := scale.Scale{Name: "PT-104", Curve: line}
		Expect(createOne(ctx, svc.NewWriter(tx), &s)).To(Succeed())
		Expect(tx.Close()).To(Succeed())
		Expect(rec.Snapshot()).To(BeEmpty())
	})

	It("Should broadcast the scale of a file that replaces a stored one", func(
		ctx SpecContext,
	) {
		s := scale.Scale{Name: "PT-104", Curve: line}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return createOne(ctx, svc.NewWriter(tx), &s)
		})).To(Succeed())
		var env imex.Envelope
		Expect(json.Unmarshal([]byte(
			`{"version":0,"type":"scale","name":"PT-104","raw_unit":"V",
				"curve":{"type":"linear","slope":1}}`,
		), &env)).To(Succeed())
		write := MustSucceed(svc.Decode(ctx, env))
		rec := record()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := write(ctx, tx, imex.ImportOptions{
				Record: new(scale.ResourceID(s.Key)),
			})
			return err
		})).To(Succeed())
		s.RawUnit = "V"
		frames := rec.Snapshot()
		Expect(frames).To(ConsistOf(frame{
			Key: s.Key,
			Seq: frames[0].Seq,
			ID:  frames[0].ID,
			Actions: []scale.Action{
				scale.NewCreateAction(scale.CreatePayload{Scale: s}),
			},
		}))
	})

	Describe("Apply", func() {
		var s scale.Scale
		BeforeEach(func(ctx SpecContext) {
			s = scale.Scale{Name: "PT-104", Curve: line}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return createOne(ctx, svc.NewWriter(tx), &s)
			})).To(Succeed())
		})
		apply := func(ctx context.Context, acts ...scale.Action) error {
			return db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).
					WithDispatchKey("dk").
					Apply(ctx, s.Key, acts...)
			})
		}

		It("Should broadcast the actions with the dispatch key", func(ctx SpecContext) {
			rec := record()
			acts := []scale.Action{rename("PT-105")}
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
				Actions: []scale.Action{
					scale.NewSetAction(
						scale.SetPayload{Path: []string{"handle"}, Value: "pt_105"},
					),
				},
			}))
		})

		It("Should broadcast nothing when an action fails", func(ctx SpecContext) {
			rec := record()
			Expect(apply(ctx, rename("PT-105"), rename(""))).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("name: required")),
			))
			Expect(rec.Snapshot()).To(BeEmpty())
		})
	})
})
