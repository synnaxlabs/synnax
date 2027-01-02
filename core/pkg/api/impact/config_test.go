// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/channel/tree"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/project/bundle"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
)

var _ = Describe("ServiceConfig", func() {
	full := func() apiimpact.ServiceConfig {
		return apiimpact.ServiceConfig{
			RBAC:     &rbac.Service{},
			Impact:   &impact.Service{},
			Tree:     &tree.Service{},
			Channel:  &channel.Service{},
			Resource: &resource.Service{},
			ImEx:     &imex.Service{},
			Status:   &status.Service{},
			Applier:  &session.Applier{},
			GitUnit:  &unit.Service{},
			Bundle:   &bundle.Service{},
			DB:       &gorp.DB{},
		}
	}

	Describe("Validate", func() {
		It("Should succeed when every service is set", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should fail when a service is missing",
			func(unset func(*apiimpact.ServiceConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
			},
			Entry(
				"status",
				func(c *apiimpact.ServiceConfig) { c.Status = nil },
				"status: must be non-nil",
			),
			Entry(
				"rbac",
				func(c *apiimpact.ServiceConfig) { c.RBAC = nil },
				"rbac: must be non-nil",
			),
			Entry(
				"impact",
				func(c *apiimpact.ServiceConfig) { c.Impact = nil },
				"impact: must be non-nil",
			),
			Entry(
				"tree",
				func(c *apiimpact.ServiceConfig) { c.Tree = nil },
				"tree: must be non-nil",
			),
			Entry(
				"channel",
				func(c *apiimpact.ServiceConfig) { c.Channel = nil },
				"channel: must be non-nil",
			),
			Entry(
				"resource",
				func(c *apiimpact.ServiceConfig) { c.Resource = nil },
				"resource: must be non-nil",
			),
			Entry(
				"imex",
				func(c *apiimpact.ServiceConfig) { c.ImEx = nil },
				"imex: must be non-nil",
			),
			Entry(
				"applier",
				func(c *apiimpact.ServiceConfig) { c.Applier = nil },
				"applier: must be non-nil",
			),
			Entry(
				"git unit",
				func(c *apiimpact.ServiceConfig) { c.GitUnit = nil },
				"git_unit: must be non-nil",
			),
			Entry(
				"bundle",
				func(c *apiimpact.ServiceConfig) { c.Bundle = nil },
				"bundle: must be non-nil",
			),
			Entry(
				"db",
				func(c *apiimpact.ServiceConfig) { c.DB = nil },
				"db: must be non-nil",
			),
		)
	})
})
