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
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/defaults"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Changes", func() {
	It("Should return the project that a commit creates", func(ctx SpecContext) {
		var names []string
		DeferCleanup(
			db.Observe().OnChange(func(_ context.Context, c gorp.Commit) {
				for ch := range svc.Changes(c) {
					names = append(names, ch.Value.Name)
				}
			}),
		)
		p := project.Project{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &p)
		})).To(Succeed())
		Expect(names).To(Equal([]string{p.Name}))
	})
})

var _ = Describe("Idempotency", func() {
	It("Should record the keys of a create in the index", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		rec := gorp.IdempotencyRecord[project.Key]{
			Keys: []project.Key{uuid.New()},
			Hash: []byte{1},
		}
		Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
		Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
	})
})

var _ = Describe("PlanDelete", func() {
	It("Should list each record that the project holds as a cascade", func(
		ctx SpecContext,
	) {
		tx := DeferClose(db.OpenTx())
		p := project.Project{Name: uuid.New().String()}
		Expect(svc.NewWriter(tx).Create(ctx, &p)).To(Succeed())
		l := defaults.Fill(log.Log{Project: &p.Key, Name: "events"})
		Expect(logSvc.NewWriter(tx).Create(ctx, &l)).To(Succeed())
		effects := MustSucceed(svc.PlanDelete(ctx, tx, []project.Key{p.Key}))
		Expect(effects.Restricts).To(BeEmpty())
		Expect(effects.Cascades).To(HaveLen(1))
		Expect(effects.Cascades[0].Holder).
			To(Equal(gorp.NewTarget(string(resource.TypeLog), l.Key)))
		Expect(svc.NewRetrieve().
			Where(project.MatchKeys(p.Key)).
			Exists(ctx, tx)).To(BeTrue())
	})

	It("Should plan nothing for a project that does not exist", func(
		ctx SpecContext,
	) {
		Expect(svc.PlanDelete(ctx, db, []project.Key{uuid.New()})).
			To(Equal(gorp.DeleteEffects{}))
	})
})
