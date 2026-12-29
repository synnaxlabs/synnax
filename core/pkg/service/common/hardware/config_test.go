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
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
)

var _ = Describe("Config", func() {
	var (
		db   *gorp.DB
		stat *status.Service
	)
	BeforeEach(func() {
		db = &gorp.DB{}
		stat = &status.Service{}
	})

	Describe("Validate", func() {
		It("Should accept a config with each required field", func() {
			Expect(hardware.Config{DB: db, Status: stat}.Validate()).To(Succeed())
		})

		DescribeTable("Should reject a config missing a required field",
			func(field string, unset func(*hardware.Config)) {
				cfg := hardware.Config{DB: db, Status: stat}
				unset(&cfg)
				Expect(cfg.Validate()).
					To(MatchError(ContainSubstring(field + ": must be non-nil")))
			},
			Entry("db", "db", func(c *hardware.Config) { c.DB = nil }),
			Entry("status", "status", func(c *hardware.Config) { c.Status = nil }),
		)
	})

	Describe("Override", func() {
		var (
			sig *signals.Provider
			ins alamos.Instrumentation
		)
		BeforeEach(func() {
			sig = &signals.Provider{}
			ins = alamos.New("hardware")
		})

		It("Should take each field the other config sets", func() {
			cfg := hardware.Config{
				DB:              &gorp.DB{},
				Status:          &status.Service{},
				Signals:         &signals.Provider{},
				Instrumentation: alamos.New("base"),
			}.Override(hardware.Config{
				DB:              db,
				Status:          stat,
				Signals:         sig,
				Instrumentation: ins,
			})
			Expect(cfg.DB).To(BeIdenticalTo(db))
			Expect(cfg.Status).To(BeIdenticalTo(stat))
			Expect(cfg.Signals).To(BeIdenticalTo(sig))
			Expect(cfg.Instrumentation).To(Equal(ins))
		})

		It("Should keep each field the other config leaves unset", func() {
			cfg := hardware.Config{
				DB:              db,
				Status:          stat,
				Signals:         sig,
				Instrumentation: ins,
			}.Override(hardware.Config{})
			Expect(cfg.DB).To(BeIdenticalTo(db))
			Expect(cfg.Status).To(BeIdenticalTo(stat))
			Expect(cfg.Signals).To(BeIdenticalTo(sig))
			Expect(cfg.Instrumentation).To(Equal(ins))
		})
	})
})
