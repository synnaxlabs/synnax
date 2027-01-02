// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package policy_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/policy"
)

var _ = Describe("Service", func() {
	full := func() policy.ServiceConfig {
		return policy.ServiceConfig{
			DB:         core.DB,
			ClusterKey: core.ClusterKey,
			Link:       core.Link,
			Status:     core.Status,
		}
	}

	DescribeTable("Should not open without",
		func(ctx SpecContext, unset func(*policy.ServiceConfig), message string) {
			cfg := full()
			unset(&cfg)
			Expect(policy.OpenService(ctx, cfg)).Error().To(beInvalid(message))
		},
		Entry("a store", func(c *policy.ServiceConfig) {
			c.DB = nil
		}, "db: must be non-nil"),
		Entry("the key of this Core", func(c *policy.ServiceConfig) {
			c.ClusterKey = uuid.Nil()
		}, "cluster_key: must be set"),
		Entry("the links", func(c *policy.ServiceConfig) {
			c.Link = nil
		}, "link: must be non-nil"),
		Entry("the statuses", func(c *policy.ServiceConfig) {
			c.Status = nil
		}, "status: must be non-nil"),
	)

	It("Should let a later config override an earlier one", func() {
		cfg, empty := full(), policy.ServiceConfig{}
		Expect(empty.Override(cfg)).To(Equal(cfg))
		Expect(cfg.Override(empty)).To(Equal(cfg))
	})
})
