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
	v0 "github.com/synnaxlabs/synnax/pkg/service/color/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/color/versions/v1"
	"github.com/synnaxlabs/x/color"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Migration", func() {
	It("Should keep each field of a stored color and leave it Core-wide", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		stored := v0.Named{
			Key:      uuid.New(),
			Name:     "Coolant",
			Light:    MustSucceed(color.Parse("#0000ff")),
			Dark:     new(MustSucceed(color.Parse("#00ffff"))),
			Group:    new(uuid.New()),
			Position: new("a0"),
		}
		Expect(gorp.NewCreate[v0.Key, *v0.Named]().Entry(&stored).Exec(ctx, db)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Named",
			Migrations: []gorp.Migration{v1.Migration},
		})).To(Succeed())
		var got v1.Named
		Expect(gorp.BindValue(gorp.NewRetrieve[v1.Key, *v1.Named]().
			Where(gorp.MatchKeys[v1.Key, *v1.Named](stored.Key)),
			&got).Exec(ctx, db)).To(Succeed())
		Expect(got).To(Equal(v1.Named{
			Key:      stored.Key,
			Name:     stored.Name,
			Light:    stored.Light,
			Dark:     stored.Dark,
			Group:    stored.Group,
			Position: stored.Position,
		}))
	})
})
