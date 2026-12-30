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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	v2 "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions/v2"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = DescribeTable("NameMigration", func(ctx SpecContext, name, expected string) {
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	stored := v2.Device{
		Key: "01A2B3C4D", Name: name, Location: "Dev1",
		Properties: msgpack.EncodedJSON{"port": "1"},
	}
	Expect(gorp.NewCreate[v2.Key, *v2.Device]().Entry(&stored).Exec(ctx, db)).
		To(Succeed())
	Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
		DB:         db,
		Namespace:  "Device",
		Migrations: []gorp.Migration{v2.NameMigration},
	})).To(Succeed())
	var got v2.Device
	Expect(gorp.BindValue(gorp.NewRetrieve[v2.Key, *v2.Device]().
		Where(gorp.MatchKeys[v2.Key, *v2.Device](stored.Key)),
		&got).Exec(ctx, db)).To(Succeed())
	stored.Name = expected
	Expect(got).To(Equal(stored))
},
	Entry("empty", "", "Device 01A2B3C4"),
	Entry("a space at the end", "Rig ", "Rig"),
	Entry("spaces inside", "Rig  1", "Rig  1"),
)
