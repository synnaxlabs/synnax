// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ranger_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	apiranger "github.com/synnaxlabs/synnax/pkg/api/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/configuration"
)

var _ = Describe("ServiceConfig", func() {
	full := func() apiranger.ServiceConfig {
		return apiranger.ServiceConfig{
			DB:            db,
			Ranger:        &ranger.Service{},
			Configuration: &configuration.Service{},
			RBAC:          &rbac.Service{},
		}
	}

	Describe("Validate", func() {
		It("Should succeed when every service is set", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should fail when a service is missing",
			func(unset func(*apiranger.ServiceConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
			},
			Entry(
				"db",
				func(c *apiranger.ServiceConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"ranger",
				func(c *apiranger.ServiceConfig) { c.Ranger = nil },
				"ranger: must be non-nil",
			),
			Entry(
				"configuration",
				func(c *apiranger.ServiceConfig) { c.Configuration = nil },
				"configuration: must be non-nil",
			),
			Entry(
				"rbac",
				func(c *apiranger.ServiceConfig) { c.RBAC = nil },
				"rbac: must be non-nil",
			),
		)
	})

	Describe("Override", func() {
		It("Should take the other config's services when set", func() {
			cfg := full()
			merged := apiranger.ServiceConfig{}.Override(cfg)
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Ranger).To(BeIdenticalTo(cfg.Ranger))
			Expect(merged.Configuration).To(BeIdenticalTo(cfg.Configuration))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
		})

		It("Should keep the receiver's services when the other's are nil", func() {
			cfg := full()
			merged := cfg.Override(apiranger.ServiceConfig{})
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Ranger).To(BeIdenticalTo(cfg.Ranger))
			Expect(merged.Configuration).To(BeIdenticalTo(cfg.Configuration))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
		})
	})
})
