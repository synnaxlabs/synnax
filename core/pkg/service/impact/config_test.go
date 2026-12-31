// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ = Describe("OpenService", func() {
	DescribeTable("Should refuse a config with no required field",
		func(field string, unset func(*impact.ServiceConfig)) {
			cfg := impact.ServiceConfig{
				Deleters: map[resource.Type]impact.Deleter{},
				RecordOf: func(gorp.Target) resource.ID { return resource.ID{} },
				Names:    noNames,
			}
			unset(&cfg)
			Expect(impact.OpenService(cfg)).Error().
				To(MatchError(ContainSubstring(field + ": must be non-nil")))
		},
		Entry("deleters", "deleters", func(c *impact.ServiceConfig) {
			c.Deleters = nil
		}),
		Entry("record_of", "record_of", func(c *impact.ServiceConfig) {
			c.RecordOf = nil
		}),
		Entry("names", "names", func(c *impact.ServiceConfig) { c.Names = nil }),
	)
})
