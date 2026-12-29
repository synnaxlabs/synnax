// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v1_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	gorptestutil "github.com/synnaxlabs/gorp/testutil"
	v1 "github.com/synnaxlabs/synnax/pkg/service/access/rbac/role/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Role", func() {
	Describe("GorpKey", func() {
		It("Should return the role's key", func() {
			k := uuid.New()
			Expect(v1.Role{Key: k}.GorpKey()).To(Equal(k))
		})
	})

	Describe("ResourceID", func() {
		It("Should return the role resource identifier", func() {
			k := uuid.New()
			Expect(v1.Role{Key: k}.ResourceID()).To(Equal(resource.ID{
				Type: resource.TypeRole, Key: k.String(),
			}))
		})
	})
})

var _ = Describe("NormalizeKeys", func() {
	It(
		"Should lift a Role row stored under the pre-v1.54 key format",
		func(ctx SpecContext) {
			kvDB := memkv.New()
			db := DeferClose(gorp.Wrap(kvDB, gorp.WithCodec(msgpack.Codec)))
			StartRun(db.Run)
			e := v1.Role{Key: uuid.New(), Name: "Operator"}
			legacy := gorptestutil.SetPreV54Row(
				ctx,
				kvDB,
				"Role",
				e.GorpKey(),
				e,
			)
			table := MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v1.Key, *v1.Role]{
				DB:         db,
				Migrations: []gorp.Migration{v1.NormalizeKeys},
			}))
			var res v1.Role
			Expect(gorp.BindValue(table.NewRetrieve().
				Where(gorp.MatchKeys[v1.Key, *v1.Role](e.GorpKey())),
				&res).Exec(ctx, db)).To(Succeed())
			Expect(res).To(Equal(e))
			Expect(db.Get(legacy)).Error().To(MatchError(query.ErrNotFound))
		},
	)
})
