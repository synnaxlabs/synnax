// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/bus"
	"github.com/synnaxlabs/synnax/pkg/service/bus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/serial"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("OpenServices", func() {
	It("Should open each service on the node", func() {
		Expect(services.DB).ToNot(BeNil())
		Expect(services.Status).ToNot(BeNil())
		Expect(services.Channel).ToNot(BeNil())
		Expect(services.Enumeration).ToNot(BeNil())
		Expect(services.ICD).ToNot(BeNil())
	})
})

var _ = testutil.DescribeService(
	"serial",
	func() testutil.Services { return services },
	func(
		ctx context.Context,
		s testutil.Services,
	) *bus.Service[serial.ReadConfig, serial.WriteConfig, *serial.ReadConfig, *serial.WriteConfig] {
		return MustOpen(serial.OpenService(ctx, serial.ServiceConfig{
			DB:      s.DB,
			Channel: s.Channel,
			ICD:     s.ICD,
			Status:  s.Status,
		})).Service
	},
)
