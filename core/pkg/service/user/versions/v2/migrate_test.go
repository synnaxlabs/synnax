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
	v1 "github.com/synnaxlabs/synnax/pkg/service/user/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/user/versions/v2"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("v1 -> v2 User migration", func() {
	It("Should keep each field and leave the user enabled", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		old := v1.User{Key: uuid.New(), Name: "Ada", RootUser: true, Role: uuid.New()}
		Expect(gorp.WrapWriter[v1.Key, *v1.User](db).Set(ctx, &old)).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "User",
			Migrations: []gorp.Migration{v2.Migration},
		})).To(Succeed())
		var u v2.User
		Expect(gorp.BindValue(gorp.NewRetrieve[v2.Key, *v2.User]().
			Where(gorp.MatchKeys[v2.Key, *v2.User](old.Key)), &u).
			Exec(ctx, db)).To(Succeed())
		Expect(u).To(Equal(v2.User{
			Key:      old.Key,
			Name:     "Ada",
			RootUser: true,
			Role:     old.Role,
		}))
	})
})
