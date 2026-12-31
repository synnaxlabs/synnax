// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v5_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	v5 "github.com/synnaxlabs/synnax/pkg/service/http/versions/v5"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Repair", func() {
	It("Should lower a stored read rate above the maximum", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		fast := v5.ReadConfig{Key: uuid.New(), Rate: 50000}
		slow := v5.ReadConfig{Key: uuid.New(), Rate: 20}
		Expect(gorp.WrapWriter[uuid.UUID, *v5.ReadConfig](db).Set(ctx, &fast, &slow)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "http_read_config",
			Migrations: []gorp.Migration{v5.ReadRepairMigration},
		})).To(Succeed())
		var got []v5.ReadConfig
		Expect(gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *v5.ReadConfig]().
			Where(gorp.MatchKeys[uuid.UUID, *v5.ReadConfig](fast.Key, slow.Key)), &got).
			Exec(ctx, db)).To(Succeed())
		rates := map[uuid.UUID]telem.Rate{}
		for _, c := range got {
			rates[c.Key] = c.Rate
		}
		Expect(rates).To(Equal(map[uuid.UUID]telem.Rate{fast.Key: 10000, slow.Key: 20}))
	})
})
