// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("RewriteStored", func() {
	It("Should store only the configs that the edit reports as changed", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
		kept := stagedConfig{Key: uuid.New(), Task: "Kept", Value: "old"}
		changed := stagedConfig{Key: uuid.New(), Task: "Changed", Value: "old"}
		Expect(gorp.WrapWriter[uuid.UUID, *stagedConfig](db).
			Set(ctx, &kept, &changed)).To(Succeed())
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return config.RewriteStored(ctx, tx, func(c *stagedConfig) bool {
				c.Value = "new"
				return c.Task == "Changed"
			})
		})).To(Succeed())
		var got []stagedConfig
		Expect(gorp.BindValues(
			gorp.NewRetrieve[uuid.UUID, *stagedConfig](), &got,
		).Exec(ctx, db)).To(Succeed())
		changed.Value = "new"
		Expect(got).To(ConsistOf(kept, changed))
	})
})
