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
	v0 "github.com/synnaxlabs/synnax/pkg/service/access/rbac/role/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/access/rbac/role/versions/v1"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Migration", func() {
	It("Should keep each field of a stored role and leave its handle empty", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v0.Key, *v0.Role]{DB: db}))
		old := v0.Role{
			Key:         uuid.New(),
			Name:        "Test Lead",
			Internal:    true,
			Description: "Leads tests",
		}
		Expect(gorp.NewCreate[v0.Key, *v0.Role]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v1.Key, *v1.Role]{
			DB: db, Migrations: []gorp.Migration{v1.Migration},
		}))
		var got v1.Role
		Expect(gorp.BindValue(gorp.NewRetrieve[v1.Key, *v1.Role]().
			Where(gorp.MatchKeys[v1.Key, *v1.Role](old.Key)),
			&got).Exec(ctx, db)).To(Succeed())
		Expect(got).To(Equal(v1.Role{
			Key:         old.Key,
			Name:        "Test Lead",
			Internal:    true,
			Description: "Leads tests",
		}))
	})
})
