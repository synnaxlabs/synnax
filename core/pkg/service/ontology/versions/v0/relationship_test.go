// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	gorptestutil "github.com/synnaxlabs/gorp/testutil"
	v0 "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("Relationship", func() {
	It("Should keep the stored name", func() {
		Expect(types.Name[v0.Relationship]()).To(Equal("Relationship"))
		Expect(types.Name[*v0.Relationship]()).To(Equal("Relationship"))
	})

	Describe("GorpKey", func() {
		It("Should return the correct gorp key", func() {
			Expect(v0.Relationship{
				From: resource.ID{Type: "channel", Key: "qux"},
				To:   resource.ID{Type: "device", Key: "baz"},
				Type: v0.RelationshipTypeParentOf,
			}.GorpKey()).To(Equal("channel:qux->parent->device:baz"))
		})
	})
})

var _ = Describe("RelationshipNormalizeKeys", func() {
	It(
		"Should lift a Relationship row stored under the pre-v0.54 key format",
		func(ctx SpecContext) {
			kvDB := memkv.New()
			db := DeferClose(gorp.Wrap(kvDB, gorp.WithCodec(msgpack.Codec)))
			StartRun(db.Run)
			e := v0.Relationship{
				From: resource.ID{Type: resource.TypeGroup, Key: "devices"},
				Type: v0.RelationshipTypeParentOf,
				To:   resource.ID{Type: resource.TypeLabel, Key: "critical"},
			}
			legacy := gorptestutil.SetPreV54Row(
				ctx,
				kvDB,
				"Relationship",
				e.GorpKey(),
				e,
			)
			table := MustOpen(gorp.OpenTable(
				ctx,
				gorp.TableConfig[string, *v0.Relationship]{
					DB:         db,
					Migrations: []gorp.Migration{v0.RelationshipNormalizeKeys},
				},
			))
			var res v0.Relationship
			Expect(gorp.BindValue(table.NewRetrieve().
				Where(gorp.MatchKeys[string, *v0.Relationship](e.GorpKey())),
				&res).Exec(ctx, db)).To(Succeed())
			Expect(res).To(Equal(e))
			Expect(db.Get(legacy)).Error().To(MatchError(query.ErrNotFound))
		},
	)
})
