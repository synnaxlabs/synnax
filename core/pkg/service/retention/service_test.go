// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retention_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Service", func() {
	It("Should refuse a config with no database", func(ctx SpecContext) {
		Expect(retention.OpenService(ctx)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("db")),
		))
	})

	It("Should return the rule that a commit creates", func(ctx SpecContext) {
		var keys []retention.Key
		DeferCleanup(
			db.Observe().OnChange(func(ctx context.Context, c gorp.Commit) {
				for ch := range svc.Changes(c) {
					keys = append(keys, ch.Key)
				}
			}),
		)
		var r retention.Rule
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			r.Target = new(group.ResourceID(createFolder(ctx, tx, "Rig").Key))
			return svc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		// The other specs count the rules that the database holds.
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, r.Key)
			})).To(Succeed())
		})
		Expect(keys).To(Equal([]retention.Key{r.Key}))
	})

	It("Should record the keys of a create in the index", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		rec := gorp.IdempotencyRecord[retention.Key]{
			Keys: []retention.Key{uuid.New()},
			Hash: []byte{1},
		}
		Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
		Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
	})
})
