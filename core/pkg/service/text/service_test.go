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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/text"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	var (
		db  *gorp.DB
		svc *text.Service
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		svc = MustOpen(text.OpenService(ctx, text.ServiceConfig{DB: db}))
	})

	Describe("OpenService", func() {
		It("Should refuse a config with no DB", func(ctx SpecContext) {
			Expect(text.OpenService(ctx, text.ServiceConfig{})).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("db: must be non-nil")),
			))
		})
	})

	Describe("Changes", func() {
		It("Should return the text style that a commit creates", func(
			ctx SpecContext,
		) {
			var names []string
			DeferCleanup(
				db.Observe().OnChange(func(ctx context.Context, c gorp.Commit) {
					for ch := range svc.Changes(c) {
						names = append(names, ch.Value.Name)
					}
				}),
			)
			s := text.Style{Name: "Banner", Size: 33, Weight: 600}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return createOne(ctx, svc.NewWriter(tx), &s)
			})).To(Succeed())
			Expect(names).To(Equal([]string{"Banner"}))
		})
	})

	Describe("Idempotency", func() {
		It("Should record the keys of a create in the index", func(ctx SpecContext) {
			tx := DeferClose(db.OpenTx())
			rec := gorp.IdempotencyRecord[text.Key]{
				Keys: []text.Key{uuid.New()},
				Hash: []byte{1},
			}
			Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
			Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
		})
	})
})
