// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
)

var _ = Describe("ServiceConfig", func() {
	full := func() apichannel.ServiceConfig {
		return apichannel.ServiceConfig{
			DB:          &gorp.DB{},
			RBAC:        &rbac.Service{},
			Channel:     &channel.Service{},
			Status:      &status.Service{},
			Calculation: &calculation.Service{},
			Holders:     taskconfig.NewHolders(arc.DriftTable),
			Impact:      &impact.Service{},
			Tree:        &tree.Service{},
		}
	}

	Describe("Validate", func() {
		It("Should succeed when every service is set", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should fail when a service is missing",
			func(unset func(*apichannel.ServiceConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
			},
			Entry(
				"db",
				func(c *apichannel.ServiceConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"rbac",
				func(c *apichannel.ServiceConfig) { c.RBAC = nil },
				"rbac: must be non-nil",
			),
			Entry(
				"channel",
				func(c *apichannel.ServiceConfig) { c.Channel = nil },
				"channel: must be non-nil",
			),
			Entry(
				"status",
				func(c *apichannel.ServiceConfig) { c.Status = nil },
				"status: must be non-nil",
			),
			Entry(
				"calculation",
				func(c *apichannel.ServiceConfig) { c.Calculation = nil },
				"calculation: must be non-nil",
			),
			Entry(
				"holders",
				func(c *apichannel.ServiceConfig) { c.Holders = nil },
				"holders: must be non-nil",
			),
			Entry(
				"impact",
				func(c *apichannel.ServiceConfig) { c.Impact = nil },
				"impact: must be non-nil",
			),
			Entry(
				"tree",
				func(c *apichannel.ServiceConfig) { c.Tree = nil },
				"tree: must be non-nil",
			),
		)
	})

	Describe("Override", func() {
		It("Should take the other config's services when set", func() {
			cfg := full()
			merged := apichannel.ServiceConfig{}.Override(cfg)
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
			Expect(merged.Channel).To(BeIdenticalTo(cfg.Channel))
			Expect(merged.Status).To(BeIdenticalTo(cfg.Status))
			Expect(merged.Calculation).To(BeIdenticalTo(cfg.Calculation))
			Expect(merged.Holders).To(BeIdenticalTo(cfg.Holders))
			Expect(merged.Impact).To(BeIdenticalTo(cfg.Impact))
			Expect(merged.Tree).To(BeIdenticalTo(cfg.Tree))
		})

		It("Should keep the receiver's services when the other's are nil", func() {
			cfg := full()
			merged := cfg.Override(apichannel.ServiceConfig{})
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
			Expect(merged.Channel).To(BeIdenticalTo(cfg.Channel))
			Expect(merged.Status).To(BeIdenticalTo(cfg.Status))
			Expect(merged.Calculation).To(BeIdenticalTo(cfg.Calculation))
			Expect(merged.Impact).To(BeIdenticalTo(cfg.Impact))
			Expect(merged.Tree).To(BeIdenticalTo(cfg.Tree))
		})
	})
})

var _ = Describe("NamerConfig", func() {
	full := func() apichannel.NamerConfig {
		return apichannel.NamerConfig{
			DB:              &gorp.DB{},
			Channel:         &channel.Service{},
			RBAC:            &rbac.Service{},
			Instrumentation: alamos.New("test"),
		}
	}

	Describe("Validate", func() {
		It("Should succeed when every service is set", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should fail when a service is missing",
			func(unset func(*apichannel.NamerConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
			},
			Entry(
				"db",
				func(c *apichannel.NamerConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"channel",
				func(c *apichannel.NamerConfig) { c.Channel = nil },
				"channel: must be non-nil",
			),
			Entry(
				"rbac",
				func(c *apichannel.NamerConfig) { c.RBAC = nil },
				"rbac: must be non-nil",
			),
		)
	})

	Describe("Override", func() {
		It("Should take the other config's services when set", func() {
			cfg := full()
			merged := apichannel.NamerConfig{}.Override(cfg)
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Channel).To(BeIdenticalTo(cfg.Channel))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
			Expect(merged.Meta).To(Equal(cfg.Meta))
		})

		It("Should keep the receiver's services when the other's are nil", func() {
			cfg := full()
			merged := cfg.Override(apichannel.NamerConfig{})
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Channel).To(BeIdenticalTo(cfg.Channel))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
			Expect(merged.Meta).To(Equal(cfg.Meta))
		})
	})
})
