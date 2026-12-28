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
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("CredentialConfig", func() {
	var (
		db    *gorp.DB
		stat  *status.Service
		sec   *secret.Service
		certs *certificate.Service
		sigs  *signals.Provider
	)
	BeforeEach(func() {
		db = &gorp.DB{}
		stat = &status.Service{}
		sec = &secret.Service{}
		certs = &certificate.Service{}
		sigs = &signals.Provider{}
	})
	full := func() hardware.CredentialConfig {
		return hardware.CredentialConfig{
			DB:          db,
			Status:      stat,
			Secret:      sec,
			Certificate: certs,
		}
	}

	Describe("Validate", func() {
		It("Should accept a config with every required field", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should reject a config missing a required field",
			func(field string, unset func(*hardware.CredentialConfig)) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(And(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(field+": must be non-nil")),
				))
			},
			Entry("db", "db", func(c *hardware.CredentialConfig) { c.DB = nil }),
			Entry("status", "status", func(c *hardware.CredentialConfig) {
				c.Status = nil
			}),
			Entry("secret", "secret", func(c *hardware.CredentialConfig) {
				c.Secret = nil
			}),
			Entry("certificate", "certificate", func(c *hardware.CredentialConfig) {
				c.Certificate = nil
			}),
		)
	})

	Describe("Override", func() {
		It("Should take each field that the other config sets", func() {
			cfg := hardware.CredentialConfig{}.Override(full())
			Expect(cfg.DB).To(BeIdenticalTo(db))
			Expect(cfg.Status).To(BeIdenticalTo(stat))
			Expect(cfg.Secret).To(BeIdenticalTo(sec))
			Expect(cfg.Certificate).To(BeIdenticalTo(certs))
			Expect(cfg.Signals).To(BeNil())
			cfg = cfg.Override(hardware.CredentialConfig{Signals: sigs})
			Expect(cfg.Signals).To(BeIdenticalTo(sigs))
		})

		It("Should keep each field that the other config leaves unset", func() {
			cfg := full()
			cfg.Signals = sigs
			cfg = cfg.Override(hardware.CredentialConfig{})
			Expect(cfg.DB).To(BeIdenticalTo(db))
			Expect(cfg.Status).To(BeIdenticalTo(stat))
			Expect(cfg.Secret).To(BeIdenticalTo(sec))
			Expect(cfg.Certificate).To(BeIdenticalTo(certs))
			Expect(cfg.Signals).To(BeIdenticalTo(sigs))
		})
	})
})
