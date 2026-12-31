// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package retention_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiretention "github.com/synnaxlabs/synnax/pkg/api/retention"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/retention"
	"github.com/synnaxlabs/synnax/pkg/service/retention/runtime"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ServiceConfig", func() {
	full := apiretention.ServiceConfig{
		Retention: &retention.Service{},
		Runtime:   &runtime.Service{},
		DB:        &gorp.DB{},
		RBAC:      &rbac.Service{},
	}

	DescribeTable("Should refuse to open a service without",
		func(unset func(cfg *apiretention.ServiceConfig), message string) {
			cfg := full
			unset(&cfg)
			Expect(apiretention.NewService(cfg)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry(
			"a retention service",
			func(cfg *apiretention.ServiceConfig) { cfg.Retention = nil },
			"retention: must be non-nil",
		),
		Entry(
			"a runtime service",
			func(cfg *apiretention.ServiceConfig) { cfg.Runtime = nil },
			"runtime: must be non-nil",
		),
		Entry(
			"a database",
			func(cfg *apiretention.ServiceConfig) { cfg.DB = nil },
			"db: must be non-nil",
		),
		Entry(
			"an access service",
			func(cfg *apiretention.ServiceConfig) { cfg.RBAC = nil },
			"rbac: must be non-nil",
		),
	)

	Describe("Override", func() {
		It("Should take the services of the other config when set", func() {
			Expect(apiretention.ServiceConfig{}.Override(full)).To(Equal(full))
		})

		It("Should keep its own services when the other config has none", func() {
			Expect(full.Override(apiretention.ServiceConfig{})).To(Equal(full))
		})
	})
})
