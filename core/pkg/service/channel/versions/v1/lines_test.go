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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("LineMigration", func() {
	It("Should rewrite the lines of each stored calculation", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		calculation := v1.Channel{
			Name:        "calc",
			Leaseholder: 1,
			LocalKey:    5,
			Expression:  "return a\n    + b",
		}
		Expect(gorp.WrapWriter[v1.Key, *v1.Channel](db).Set(ctx, &calculation)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Channel",
			Migrations: []gorp.Migration{v1.LineMigration},
		})).To(Succeed())
		var out v1.Channel
		Expect(gorp.BindValue(
			gorp.NewRetrieve[v1.Key, *v1.Channel]().
				Where(gorp.MatchKeys[v1.Key, *v1.Channel](calculation.Key())),
			&out,
		).Exec(ctx, db)).To(Succeed())
		Expect(out.Expression).To(Equal("return (a +\n    b)"))
	})
})
