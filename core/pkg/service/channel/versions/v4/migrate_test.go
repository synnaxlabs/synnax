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
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	v3 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v4"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("Migration", func() {
	It("Should keep its key, which the applied set holds forever", func() {
		Expect(v4.Migration.Key()).To(Equal("v64_channel_origin"))
	})

	It("Should keep each field of a channel and give it no origin", func(
		ctx SpecContext,
	) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		group, project := uuid.New(), uuid.New()
		key := channel.NewKey(1, 7)
		Expect(gorp.WrapWriter[v3.Key, *v3.Channel](db).Set(ctx, &v3.Channel{
			RawKey:      key,
			Name:        "pressure",
			DataType:    telem.Float32T,
			Virtual:     true,
			Description: "of the tank",
			Group:       &group,
			Project:     &project,
		})).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: alamos.New("test"),
			DB:              db,
			Namespace:       "channel",
			Migrations:      []gorp.Migration{v4.Migration},
		})).To(Succeed())
		var got v4.Channel
		Expect(gorp.BindValue(gorp.NewRetrieve[v4.Key, *v4.Channel]().
			Where(gorp.MatchKeys[v4.Key, *v4.Channel](key)), &got).
			Exec(ctx, db)).To(Succeed())
		Expect(got).To(Equal(v4.Channel{
			RawKey:      key,
			Name:        "pressure",
			DataType:    telem.Float32T,
			Virtual:     true,
			Description: "of the tank",
			Group:       &group,
			Project:     &project,
		}))
	})
})
