// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package gorp_test

import (
	"context"
	"math"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	. "github.com/synnaxlabs/gorp/testutil"
	"github.com/synnaxlabs/x/content"
	. "github.com/synnaxlabs/x/testutil"
)

type serverEntry struct {
	ID      int32
	Name    string
	Timeout float64
	Ports   map[string]int
}

func (e serverEntry) GorpKey() int32 { return e.ID }

var _ = Describe("HashEntry", func() {
	var (
		db    *gorp.DB
		table *gorp.Table[int32, *serverEntry]
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(OpenGorpMsgpackDB())
		table = MustOpen(gorp.OpenTable(
			ctx,
			gorp.TableConfig[int32, *serverEntry]{DB: db},
		))
	})

	store := func(ctx context.Context, snap gorp.Tx, e serverEntry) {
		GinkgoHelper()
		Expect(table.NewCreate().Entry(&e).Exec(ctx, snap)).To(Succeed())
	}

	stripName := func(e *serverEntry) { e.Name = "" }

	hash := func(ctx context.Context, snap gorp.Snapshot, key *int32) string {
		GinkgoHelper()
		h := content.NewHash()
		MustSucceed(table.HashEntry(ctx, snap, &h, key, stripName))
		return h.Sum()
	}

	It("Should change with a field that strip keeps", func(ctx SpecContext) {
		store(ctx, db, serverEntry{ID: 1, Name: "PLC", Timeout: 1})
		before := hash(ctx, db, new(int32(1)))
		store(ctx, db, serverEntry{ID: 1, Name: "PLC", Timeout: 2})
		Expect(hash(ctx, db, new(int32(1)))).ToNot(Equal(before))
	})

	It("Should not change with a field that strip clears", func(ctx SpecContext) {
		store(ctx, db, serverEntry{ID: 1, Name: "PLC", Timeout: 1})
		before := hash(ctx, db, new(int32(1)))
		store(ctx, db, serverEntry{ID: 1, Name: "Renamed", Timeout: 1})
		Expect(hash(ctx, db, new(int32(1)))).To(Equal(before))
	})

	It("Should return the stripped entry and leave the stored one", func(
		ctx SpecContext,
	) {
		store(ctx, db, serverEntry{ID: 1, Name: "PLC", Timeout: 1})
		h := content.NewHash()
		Expect(table.HashEntry(ctx, db, &h, new(int32(1)), stripName)).
			To(Equal(&serverEntry{ID: 1, Timeout: 1}))
		var stored *serverEntry
		Expect(table.NewRetrieve().
			Where(gorp.MatchKeys[int32, *serverEntry](1)).
			Entry(&stored).
			Exec(ctx, db)).To(Succeed())
		Expect(stored.Name).To(Equal("PLC"))
	})

	It("Should hash the same entry alike each time", func(ctx SpecContext) {
		store(ctx, db, serverEntry{
			ID:    1,
			Ports: map[string]int{"a": 1, "b": 2, "c": 3, "d": 4, "e": 5},
		})
		first := hash(ctx, db, new(int32(1)))
		for range 20 {
			Expect(hash(ctx, db, new(int32(1)))).To(Equal(first))
		}
	})

	It("Should hash no key and a missing entry alike", func(ctx SpecContext) {
		store(ctx, db, serverEntry{ID: 1})
		missing := hash(ctx, db, new(int32(2)))
		Expect(missing).To(Equal(hash(ctx, db, nil)))
		Expect(missing).ToNot(Equal(hash(ctx, db, new(int32(1)))))
		h := content.NewHash()
		Expect(table.HashEntry(ctx, db, &h, new(int32(2)), stripName)).To(BeNil())
	})

	It("Should read the entry through the snapshot", func(ctx SpecContext) {
		store(ctx, db, serverEntry{ID: 1, Timeout: 1})
		before := hash(ctx, db, new(int32(1)))
		tx := DeferClose(db.OpenTx())
		store(ctx, tx, serverEntry{ID: 1, Timeout: 2})
		Expect(hash(ctx, tx, new(int32(1)))).ToNot(Equal(before))
		Expect(hash(ctx, db, new(int32(1)))).To(Equal(before))
	})

	It("Should fail for an entry that has no JSON", func(ctx SpecContext) {
		store(ctx, db, serverEntry{ID: 1, Timeout: math.NaN()})
		h := content.NewHash()
		Expect(table.HashEntry(ctx, db, &h, new(int32(1)), stripName)).Error().
			To(MatchError(ContainSubstring("unsupported value: NaN")))
	})
})
