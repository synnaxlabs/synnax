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
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	v0 "github.com/synnaxlabs/synnax/pkg/service/sift/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/sift/versions/v1"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("MigrateStreamConfig", func() {
	It(
		"Should point the config at the environment of its device",
		func(ctx SpecContext) {
			var old v0.StreamConfig
			old.Key = uuid.NewV7()
			old.AutoStart = true
			old.Device = "sift-device"
			old.Asset = "vehicle"
			cfg := MustSucceed(v1.MigrateStreamConfig(ctx, old))
			Expect(cfg.Device).To(Equal(new(device.TypedKey(old.Device))))
			Expect(cfg.Key).To(Equal(old.Key))
			Expect(cfg.AutoStart).To(BeTrue())
			Expect(cfg.Asset).To(Equal("vehicle"))
		},
	)

	It("Should leave a config with no device without an environment",
		func(ctx SpecContext) {
			var old v0.StreamConfig
			old.Key = uuid.NewV7()
			Expect(MustSucceed(v1.MigrateStreamConfig(ctx, old)).Device).To(BeNil())
		},
	)
})
