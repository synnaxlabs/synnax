// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package metadata_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apimetadata "github.com/synnaxlabs/synnax/pkg/api/ranger/metadata"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/metadata"
)

var _ = Describe("ServiceConfig", func() {
	full := func() apimetadata.ServiceConfig {
		return apimetadata.ServiceConfig{
			Metadata: &metadata.Service{},
		}
	}

	Describe("Validate", func() {
		It("Should succeed when every service is set", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should fail when a service is missing",
			func(unset func(*apimetadata.ServiceConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
			},
			Entry(
				"metadata",
				func(c *apimetadata.ServiceConfig) { c.Metadata = nil },
				"metadata: must be non-nil",
			),
		)
	})

	Describe("Override", func() {
		It("Should take the other config's services when set", func() {
			cfg := full()
			merged := apimetadata.ServiceConfig{}.Override(cfg)
			Expect(merged.Metadata).To(BeIdenticalTo(cfg.Metadata))
		})

		It("Should keep the receiver's services when the other's are nil", func() {
			cfg := full()
			merged := cfg.Override(apimetadata.ServiceConfig{})
			Expect(merged.Metadata).To(BeIdenticalTo(cfg.Metadata))
		})
	})
})
