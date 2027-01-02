// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package imex_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiimex "github.com/synnaxlabs/synnax/pkg/api/imex"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
)

var _ = Describe("ServiceConfig", func() {
	full := func() apiimex.ServiceConfig {
		return apiimex.ServiceConfig{
			ImEx:     &imex.Service{},
			Channel:  &channel.Service{},
			Resource: &resource.Service{},
			Status:   &status.Service{},
		}
	}

	Describe("Validate", func() {
		It("Should succeed when every service is set", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should fail when a service is missing",
			func(unset func(*apiimex.ServiceConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
			},
			Entry(
				"imex",
				func(c *apiimex.ServiceConfig) { c.ImEx = nil },
				"imex: must be non-nil",
			),
			Entry(
				"channel",
				func(c *apiimex.ServiceConfig) { c.Channel = nil },
				"channel: must be non-nil",
			),
			Entry(
				"resource",
				func(c *apiimex.ServiceConfig) { c.Resource = nil },
				"resource: must be non-nil",
			),
			Entry(
				"status",
				func(c *apiimex.ServiceConfig) { c.Status = nil },
				"status: must be non-nil",
			),
		)
	})

	Describe("Override", func() {
		It("Should take the other config's services when set", func() {
			cfg := full()
			merged := apiimex.ServiceConfig{}.Override(cfg)
			Expect(merged.ImEx).To(BeIdenticalTo(cfg.ImEx))
			Expect(merged.Channel).To(BeIdenticalTo(cfg.Channel))
			Expect(merged.Resource).To(BeIdenticalTo(cfg.Resource))
			Expect(merged.Status).To(BeIdenticalTo(cfg.Status))
		})

		It("Should keep the receiver's services when the other's are nil", func() {
			cfg := full()
			merged := cfg.Override(apiimex.ServiceConfig{})
			Expect(merged.ImEx).To(BeIdenticalTo(cfg.ImEx))
			Expect(merged.Channel).To(BeIdenticalTo(cfg.Channel))
			Expect(merged.Resource).To(BeIdenticalTo(cfg.Resource))
			Expect(merged.Status).To(BeIdenticalTo(cfg.Status))
		})
	})
})
