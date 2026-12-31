// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/group/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Migration", func() {
	It("Should keep each field of a stored group and leave its handle empty", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v1.Key, *v1.Group]{DB: db}))
		parent := groupID(uuid.New())
		old := v1.Group{
			Key:    uuid.New(),
			Name:   "Fuel Side",
			Scope:  resource.TypeProject,
			Parent: &parent,
		}
		Expect(gorp.NewCreate[v1.Key, *v1.Group]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v2.Key, *v2.Group]{
			DB: db, Migrations: []gorp.Migration{v2.Migration},
		}))
		var got v2.Group
		Expect(gorp.BindValue(gorp.NewRetrieve[v2.Key, *v2.Group]().
			Where(gorp.MatchKeys[v2.Key, *v2.Group](old.Key)),
			&got).Exec(ctx, db)).To(Succeed())
		Expect(got).To(Equal(v2.Group{
			Key:    old.Key,
			Name:   "Fuel Side",
			Scope:  resource.TypeProject,
			Parent: &parent,
		}))
	})
})
