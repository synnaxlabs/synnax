// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package sift_test

import (
	"context"
	"fmt"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/validate"
)

// createDevice creates a legacy Sift device with props on the embedded rack, and
// deletes it after the spec.
func createDevice(ctx context.Context, props sift.Properties) device.Device {
	GinkgoHelper()
	dev := device.Device{
		Key:        uuid.New().String(),
		Rack:       rackSvc.EmbeddedKey,
		Location:   "sift",
		Make:       sift.Make,
		Model:      "sift",
		Name:       "sift-" + uuid.New().String()[:8],
		Configured: true,
		Properties: toJSON(props),
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return deviceSvc.NewWriter(tx).Create(ctx, &dev)
	})).To(Succeed())
	deleteDeviceAfterSpec(dev)
	return dev
}

// deleteDeviceAfterSpec deletes dev when the spec ends, unless the spec deleted it.
func deleteDeviceAfterSpec(dev device.Device) {
	GinkgoHelper()
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return deviceSvc.NewWriter(tx).Delete(ctx, dev.Key)
		})).To(Succeed())
	})
}
