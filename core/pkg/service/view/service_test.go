// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package view_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/view"
	"github.com/synnaxlabs/synnax/pkg/service/view/versions"
	v3 "github.com/synnaxlabs/synnax/pkg/service/view/versions/v3"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("OpenService", func() {
	It("Should sort a status view stored by 0.62 newest first", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		key := uuid.New()
		stored := v3.View{Variant: v3.StatusView{Base: v3.Base{Key: key, Name: "Old"}}}
		table := MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[v3.Key, *v3.View]{
			DB: db,
			// 0.62 shipped the first six migrations.
			Migrations: versions.Migrations[:6],
		}))
		Expect(gorp.NewCreate[v3.Key, *v3.View]().
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(table.Close()).To(Succeed())
		svc := MustOpen(view.OpenService(ctx, view.ServiceConfig{DB: db}))
		var res view.View
		Expect(svc.NewRetrieve().
			Where(view.MatchKeys(key)).
			Entry(&res).
			Exec(ctx, db)).To(Succeed())
		Expect(res).To(Equal(view.View{Variant: view.StatusView{
			Base: view.Base{Key: key, Name: "Old"},
			Sort: view.StatusSortSeverity,
		}}))
	})
})

var _ = Describe("Idempotency", func() {
	It("Should record the keys of a create in the index", func(ctx SpecContext) {
		svc := MustOpen(view.OpenService(ctx, view.ServiceConfig{DB: db}))
		tx := DeferClose(db.OpenTx())
		rec := gorp.IdempotencyRecord[view.Key]{
			Keys: []view.Key{uuid.New()},
			Hash: []byte{1},
		}
		Expect(svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
		Expect(svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
	})
})
