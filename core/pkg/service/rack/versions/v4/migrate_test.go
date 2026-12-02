// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	v3 "github.com/synnaxlabs/synnax/pkg/service/rack/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/rack/versions/v4"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Migration", func() {
	It("Should keep every field of each rack and leave its enrollment absent", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustSucceed(gorp.OpenTable(ctx, gorp.TableConfig[v3.Key, v3.Rack]{DB: db}))
		version := "0.62.0"
		role := uuid.New()
		old := v3.Rack{
			Key:          v3.Key(0x0001_0002),
			Name:         "Node 1",
			Integrations: []string{"ni"},
			Version:      &version,
			Role:         role,
		}
		Expect(gorp.NewCreate[v3.Key, v3.Rack]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			DB:         db,
			Namespace:  "Rack",
			Migrations: []gorp.Migration{v4.Migration},
		})).To(Succeed())
		var got v4.Rack
		Expect(gorp.NewRetrieve[v4.Key, v4.Rack]().
			Where(gorp.MatchKeys[v4.Key, v4.Rack](old.Key)).
			Entry(&got).Exec(ctx, db)).To(Succeed())
		Expect(got).To(Equal(v4.Rack{
			Key:          old.Key,
			Name:         "Node 1",
			Integrations: []string{"ni"},
			Version:      &version,
			Role:         role,
		}))
	})
})
