// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bind_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("ServiceConfig", func() {
	full := func() bind.ServiceConfig {
		return bind.ServiceConfig{
			IdempotencySecret: []byte("secret"),
			Holders:           taskconfig.NewHolders(),
			DB:                &gorp.DB{},
			RBAC:              &rbac.Service{},
			Held:              []string{"held"},
			Credentials:       []string{"held"},
			Owned:             []string{"owned"},
			OwnedPlaces:       []string{"place"},
			Carriers:          map[string]string{"carrier": "place"},
			Mirrors:           []string{"mirror"},
			Compound:          []string{"compound"},
			Shipped:           []resource.ID{{Type: resource.TypeColor, Key: "1"}},
			Now:               telem.Now,
		}
	}

	Describe("Validate", func() {
		It("Should succeed when every field is set", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should fail when a field is missing",
			func(unset func(*bind.ServiceConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
			},
			Entry(
				"db",
				func(c *bind.ServiceConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"rbac",
				func(c *bind.ServiceConfig) { c.RBAC = nil },
				"rbac: must be non-nil",
			),
			Entry(
				"holders",
				func(c *bind.ServiceConfig) { c.Holders = nil },
				"holders: must be non-nil",
			),
			Entry(
				"held",
				func(c *bind.ServiceConfig) { c.Held = nil },
				"held: must be non-empty",
			),
			Entry(
				"held, as an empty list",
				func(c *bind.ServiceConfig) { c.Held = []string{} },
				"held: must be non-empty",
			),
			Entry(
				"idempotency secret",
				func(c *bind.ServiceConfig) { c.IdempotencySecret = nil },
				"idempotency_secret: must be non-empty",
			),
			Entry(
				"now",
				func(c *bind.ServiceConfig) { c.Now = nil },
				"now: must be non-nil",
			),
		)
	})

	Describe("Override", func() {
		It("Should take the other config's fields when set", func() {
			cfg := full()
			merged := bind.ServiceConfig{}.Override(cfg)
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
			Expect(merged.Held).To(Equal(cfg.Held))
			Expect(merged.Credentials).To(Equal(cfg.Credentials))
			Expect(merged.Owned).To(Equal(cfg.Owned))
			Expect(merged.OwnedPlaces).To(Equal(cfg.OwnedPlaces))
			Expect(merged.Carriers).To(Equal(cfg.Carriers))
			Expect(merged.Holders).To(BeIdenticalTo(cfg.Holders))
			Expect(merged.Mirrors).To(Equal(cfg.Mirrors))
			Expect(merged.Compound).To(Equal(cfg.Compound))
			Expect(merged.Shipped).To(Equal(cfg.Shipped))
			Expect(merged.IdempotencySecret).To(Equal(cfg.IdempotencySecret))
			Expect(merged.Now).ToNot(BeNil())
		})

		It("Should keep the receiver's fields when the other's are nil", func() {
			cfg := full()
			merged := cfg.Override(bind.ServiceConfig{})
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
			Expect(merged.Held).To(Equal(cfg.Held))
			Expect(merged.Credentials).To(Equal(cfg.Credentials))
			Expect(merged.Owned).To(Equal(cfg.Owned))
			Expect(merged.OwnedPlaces).To(Equal(cfg.OwnedPlaces))
			Expect(merged.Carriers).To(Equal(cfg.Carriers))
			Expect(merged.Holders).To(BeIdenticalTo(cfg.Holders))
			Expect(merged.Mirrors).To(Equal(cfg.Mirrors))
			Expect(merged.Compound).To(Equal(cfg.Compound))
			Expect(merged.Shipped).To(Equal(cfg.Shipped))
			Expect(merged.IdempotencySecret).To(Equal(cfg.IdempotencySecret))
			Expect(merged.Now).ToNot(BeNil())
		})
	})
})

var _ = Describe("NewService", func() {
	It("Should return the error of an invalid config", func() {
		Expect(bind.NewService(bind.ServiceConfig{
			IdempotencySecret: []byte("secret"),
			Holders:           taskconfig.NewHolders(),
			RBAC:              &rbac.Service{},
			Held:              []string{"held"},
		})).Error().To(MatchError("db: must be non-nil"))
	})
})
