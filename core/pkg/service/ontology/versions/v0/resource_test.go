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

var _ = Describe("Resource", func() {
	It("Should keep the stored name", func() {
		Expect(types.Name[v0.Resource]()).To(Equal("Resource"))
		Expect(types.Name[*v0.Resource]()).To(Equal("Resource"))
	})

	Describe("GorpKey", func() {
		It("Should return the resource ID formatted as type:key", func() {
			r := v0.Resource{ID: resource.ID{Type: "channel", Key: "qux"}}
			Expect(r.GorpKey()).To(Equal("channel:qux"))
		})
	})
})

var _ = Describe("ResourceNormalizeKeys", func() {
	It(
		"Should lift a Resource row stored under the pre-v0.54 key format",
		func(ctx SpecContext) {
			kvDB := memkv.New()
			db := DeferClose(gorp.Wrap(kvDB, gorp.WithCodec(msgpack.Codec)))
			StartRun(db.Run)
			e := v0.Resource{
				ID:   resource.ID{Type: resource.TypeLabel, Key: "critical"},
				Name: "Critical",
			}
			legacy := gorptestutil.SetPreV54Row(
				ctx,
				kvDB,
				"Resource",
				e.GorpKey(),
				e,
			)
			table := MustOpen(gorp.OpenTable(
				ctx,
				gorp.TableConfig[string, *v0.Resource]{
					DB:         db,
					Migrations: []gorp.Migration{v0.ResourceNormalizeKeys},
				},
			))
			var res v0.Resource
			Expect(gorp.BindValue(table.NewRetrieve().
				Where(gorp.MatchKeys[string, *v0.Resource](e.GorpKey())),
				&res).Exec(ctx, db)).To(Succeed())
			Expect(res).To(Equal(e))
			Expect(db.Get(legacy)).Error().To(MatchError(query.ErrNotFound))
		},
	)
})
