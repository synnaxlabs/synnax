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
	"github.com/synnaxlabs/synnax/pkg/service/access"
	v2 "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("ArcDirectoryMigration", func() {
	It("Should give each Arc folder in the objects of a policy its new type", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		channel := resource.ID{Type: resource.TypeChannel, Key: "1"}
		p := v2.Policy{
			Key:  uuid.New(),
			Name: "policy",
			Objects: []resource.ID{
				{Type: "arc_directory"},
				channel,
				{Type: "arc_directory", Key: "lib"},
			},
			Actions: []access.Action{access.ActionRetrieve},
		}
		Expect(gorp.WrapWriter[v2.Key, *v2.Policy](db).Set(ctx, &p)).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Policy",
			Migrations: []gorp.Migration{v2.ArcDirectoryMigration},
		})).To(Succeed())
		var out v2.Policy
		Expect(gorp.BindValue(gorp.NewRetrieve[v2.Key, *v2.Policy]().
			Where(gorp.MatchKeys[v2.Key, *v2.Policy](p.Key)), &out).
			Exec(ctx, db)).To(Succeed())
		Expect(out.Objects).To(Equal([]resource.ID{
			{Type: resource.TypeArcFolder},
			channel,
			{Type: resource.TypeArcFolder, Key: "lib"},
		}))
	})
})
