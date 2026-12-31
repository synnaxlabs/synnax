// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package connectivity_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiconnectivity "github.com/synnaxlabs/synnax/pkg/api/connectivity"
	"github.com/synnaxlabs/synnax/pkg/service/core"
	"github.com/synnaxlabs/synnax/pkg/service/license"
)

var _ = Describe("ServiceConfig", func() {
	full := func() apiconnectivity.ServiceConfig {
		return apiconnectivity.ServiceConfig{
			DB:         &gorp.DB{},
			Identity:   node.Identity,
			Core:       &core.Service{},
			License:    &license.Service{},
			Replayable: func() []bind.Route { return nil },
			Large:      func() []bind.LargeRoute { return nil },
		}
	}

	Describe("Validate", func() {
		It("Should succeed when every service is set", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should fail when a service is missing",
			func(unset func(*apiconnectivity.ServiceConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
			},
			Entry(
				"database",
				func(c *apiconnectivity.ServiceConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"core",
				func(c *apiconnectivity.ServiceConfig) { c.Core = nil },
				"core: must be non-nil",
			),
			Entry(
				"identity key",
				func(c *apiconnectivity.ServiceConfig) { c.Identity.Key = uuid.Nil() },
				"identity.key: must be set",
			),
			Entry(
				"identity host key",
				func(c *apiconnectivity.ServiceConfig) { c.Identity.HostKey = 0 },
				"identity.host_key: must be non-zero",
			),
			Entry(
				"license",
				func(c *apiconnectivity.ServiceConfig) { c.License = nil },
				"license: must be non-nil",
			),
			Entry(
				"replayable",
				func(c *apiconnectivity.ServiceConfig) { c.Replayable = nil },
				"replayable: must be non-nil",
			),
			Entry(
				"large",
				func(c *apiconnectivity.ServiceConfig) { c.Large = nil },
				"large: must be non-nil",
			),
		)
	})

	Describe("Override", func() {
		It("Should take the other config's services when set", func() {
			cfg := full()
			merged := apiconnectivity.ServiceConfig{}.Override(cfg)
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Core).To(BeIdenticalTo(cfg.Core))
			Expect(merged.Identity).To(Equal(cfg.Identity))
			Expect(merged.License).To(BeIdenticalTo(cfg.License))
			Expect(merged.Replayable).ToNot(BeNil())
			Expect(merged.Large).ToNot(BeNil())
		})

		It("Should take the other config's instrumentation when set", func() {
			ins := alamos.New("connectivity")
			cfg := full()
			cfg.Instrumentation = ins
			Expect(full().Override(cfg).Instrumentation).To(Equal(ins))
			Expect(cfg.Override(full()).Instrumentation).To(Equal(ins))
		})

		It("Should keep the receiver's services when the other's are nil", func() {
			cfg := full()
			merged := cfg.Override(apiconnectivity.ServiceConfig{})
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Core).To(BeIdenticalTo(cfg.Core))
			Expect(merged.Identity).To(Equal(cfg.Identity))
			Expect(merged.License).To(BeIdenticalTo(cfg.License))
		})
	})
})
