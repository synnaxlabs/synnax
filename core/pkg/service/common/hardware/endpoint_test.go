// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package hardware_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("EndpointConfig", func() {
	var (
		db    *gorp.DB
		stat  *status.Service
		sec   *secret.Service
		certs *certificate.Service
		racks *rack.Service
		sigs  *signals.Provider
	)
	BeforeEach(func() {
		db = &gorp.DB{}
		stat = &status.Service{}
		sec = &secret.Service{}
		certs = &certificate.Service{}
		racks = &rack.Service{}
		sigs = &signals.Provider{}
	})
	full := func() hardware.EndpointConfig {
		return hardware.EndpointConfig{
			DB:          db,
			Status:      stat,
			Secret:      sec,
			Certificate: certs,
			Rack:        racks,
		}
	}

	Describe("Validate", func() {
		It("Should accept a config with every required field", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should reject a config missing a required field",
			func(field string, unset func(*hardware.EndpointConfig)) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(field+": must be non-nil")),
				))
			},
			Entry("db", "db", func(c *hardware.EndpointConfig) { c.DB = nil }),
			Entry("status", "status", func(c *hardware.EndpointConfig) {
				c.Status = nil
			}),
			Entry("secret", "secret", func(c *hardware.EndpointConfig) {
				c.Secret = nil
			}),
			Entry("certificate", "certificate", func(c *hardware.EndpointConfig) {
				c.Certificate = nil
			}),
			Entry("rack", "rack", func(c *hardware.EndpointConfig) { c.Rack = nil }),
		)
	})

	Describe("Override", func() {
		It("Should take each field that the other config sets", func() {
			cfg := hardware.EndpointConfig{}.Override(full())
			Expect(cfg.DB).To(BeIdenticalTo(db))
			Expect(cfg.Status).To(BeIdenticalTo(stat))
			Expect(cfg.Secret).To(BeIdenticalTo(sec))
			Expect(cfg.Certificate).To(BeIdenticalTo(certs))
			Expect(cfg.Rack).To(BeIdenticalTo(racks))
			Expect(cfg.Signals).To(BeNil())
			cfg = cfg.Override(hardware.EndpointConfig{Signals: sigs})
			Expect(cfg.Signals).To(BeIdenticalTo(sigs))
		})

		It("Should keep each field that the other config leaves unset", func() {
			cfg := full()
			cfg.Signals = sigs
			cfg = cfg.Override(hardware.EndpointConfig{})
			Expect(cfg.DB).To(BeIdenticalTo(db))
			Expect(cfg.Status).To(BeIdenticalTo(stat))
			Expect(cfg.Secret).To(BeIdenticalTo(sec))
			Expect(cfg.Certificate).To(BeIdenticalTo(certs))
			Expect(cfg.Rack).To(BeIdenticalTo(racks))
			Expect(cfg.Signals).To(BeIdenticalTo(sigs))
		})
	})
})
