// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ranger_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Changes", func() {
	It("Should return the range that a commit deletes", func(ctx SpecContext) {
		r := ranger.Range{Name: "Hot fire", TimeRange: telem.NewRangeSeconds(1, 9)}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
		var deleted []ranger.Key
		DeferCleanup(db.Observe().OnChange(func(_ context.Context, c gorp.Commit) {
			for ch := range svc.Changes(c) {
				if ch.Kind == gorp.ChangeDelete {
					deleted = append(deleted, ch.Key)
				}
			}
		}))
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, r.Key)
		})).To(Succeed())
		Expect(deleted).To(Equal([]ranger.Key{r.Key}))
	})
})

var _ = Describe("Idempotency", func() {
	It("Should record the keys of a create in the index", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		rec := gorp.IdempotencyRecord[ranger.Key]{
			Keys: []ranger.Key{uuid.New()},
			Hash: []byte{1},
		}
		Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
		Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
	})
})
