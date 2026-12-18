// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metadata_test

import (
	"encoding/hex"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// legacyRows are two pairs that a v0.49.5 Core stored for one range, under the type
// name "KVPair".
var (
	legacyRange = uuid.MustParse("1e706952-94fe-48be-a8cd-fc8d2a61b7db")
	legacyRows  = map[string]string{
		"a64b5650616972d92a31653730363935322d393466652d343862652d613863642d666338" +
			"6432613631623764623c2d2d2d3e6b": "83a572616e6765c4101e70695294fe48bea8cd" +
			"fc8d2a61b7dba36b6579a16ba576616c7565a5616c706861",
		"a64b5650616972d92e31653730363935322d393466652d343862652d613863642d666338" +
			"6432613631623764623c2d2d2d3e656d707479": "83a572616e6765c4101e70695294fe" +
			"48bea8cdfc8d2a61b7dba36b6579a5656d707479a576616c7565a0",
	}
)

var _ = Describe("Stored pairs", func() {
	var (
		kvDB      kv.DB
		db        *gorp.DB
		rangerSvc *ranger.Service
	)
	BeforeEach(func(ctx SpecContext) {
		kvDB = memkv.New()
		db = DeferClose(gorp.Wrap(kvDB))
		StartRun(db.Run)
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
		rangerSvc = MustOpen(ranger.OpenService(ctx, ranger.ServiceConfig{
			DB:    db,
			Group: channeltestutil.OpenGroups(ctx, db),
		}))
	})
	countRows := func(prefix string) int {
		GinkgoHelper()
		itr := MustSucceed(kvDB.OpenIterator(kv.IterPrefix([]byte(prefix))))
		defer func() { Expect(itr.Close()).To(Succeed()) }()
		n := 0
		for itr.First(); itr.Valid(); itr.Next() {
			n++
		}
		return n
	}

	It(
		"Should keep the table and migrations of the KVPair type name",
		func(ctx SpecContext) {
			svc := MustOpen(metadata.OpenService(ctx, metadata.ServiceConfig{DB: db}))
			r := &ranger.Range{
				Name:      "Range",
				TimeRange: telem.SecondTS.SpanRange(telem.Second),
			}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := rangerSvc.NewWriter(tx).Create(ctx, r); err != nil {
					return err
				}
				return svc.NewWriter(tx).Create(
					ctx,
					metadata.Pair{Range: r.Key, Key: "operator", Value: "ada"},
				)
			})).To(Succeed())
			Expect(countRows("gorp.KVPair")).To(Equal(1))
			Expect(countRows("gorp.migration.KVPair")).To(Equal(1))
		},
	)

	It("Should read the pairs that an earlier Core stored", func(ctx SpecContext) {
		for k, v := range legacyRows {
			Expect(kvDB.Set(
				ctx,
				MustSucceed(hex.DecodeString(k)),
				MustSucceed(hex.DecodeString(v)),
			)).To(Succeed())
		}
		svc := MustOpen(metadata.OpenService(ctx, metadata.ServiceConfig{DB: db}))
		Expect(svc.NewReader(db).List(ctx, legacyRange)).To(ConsistOf(
			metadata.Pair{Range: legacyRange, Key: "k", Value: "alpha"},
			metadata.Pair{Range: legacyRange, Key: "empty", Value: ""},
		))
	})
})
