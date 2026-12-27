// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cleanup_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apicleanup "github.com/synnaxlabs/synnax/pkg/api/cleanup"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/cleanup"
	"github.com/synnaxlabs/synnax/pkg/service/cleanup/runtime"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ServiceConfig", func() {
	full := apicleanup.ServiceConfig{
		Cleanup: &cleanup.Service{},
		Runtime: &runtime.Service{},
		DB:      &gorp.DB{},
		RBAC:    &rbac.Service{},
	}

	DescribeTable("Should refuse to open a service without",
		func(clear func(cfg *apicleanup.ServiceConfig), message string) {
			cfg := full
			clear(&cfg)
			Expect(apicleanup.NewService(cfg)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry(
			"a cleanup service",
			func(cfg *apicleanup.ServiceConfig) { cfg.Cleanup = nil },
			"cleanup: must be non-nil",
		),
		Entry(
			"a runtime service",
			func(cfg *apicleanup.ServiceConfig) { cfg.Runtime = nil },
			"runtime: must be non-nil",
		),
		Entry(
			"a database",
			func(cfg *apicleanup.ServiceConfig) { cfg.DB = nil },
			"db: must be non-nil",
		),
		Entry(
			"an access service",
			func(cfg *apicleanup.ServiceConfig) { cfg.RBAC = nil },
			"rbac: must be non-nil",
		),
	)

	Describe("Override", func() {
		It("Should take the services of the other config when set", func() {
			Expect(apicleanup.ServiceConfig{}.Override(full)).To(Equal(full))
		})

		It("Should keep its own services when the other config has none", func() {
			Expect(full.Override(apicleanup.ServiceConfig{})).To(Equal(full))
		})
	})
})
