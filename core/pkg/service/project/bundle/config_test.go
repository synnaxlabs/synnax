// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bundle_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/project/bundle"
)

var _ = Describe("Config", func() {
	full := func() bundle.Config {
		return bundle.Config{
			Retention:   retentionSvc,
			Resource:    resourceSvc,
			Project:     projectSvc,
			Group:       groupSvc,
			Panel:       panelSvc,
			ImEx:        imexSvc,
			Channel:     channelSvc,
			Calculation: calculationSvc,
			Arc:         arcSvc,
			Task:        taskSvc,
			Rack:        rackSvc,
			Status:      statusSvc,
			DB:          db,
		}
	}

	It("Should accept a config with every field set", func() {
		Expect(full().Validate()).To(Succeed())
	})

	DescribeTable(
		"Should require each field",
		func(unset func(*bundle.Config), msg string) {
			cfg := full()
			unset(&cfg)
			Expect(cfg.Validate()).To(MatchError(msg))
		},
		Entry(
			"resource",
			func(c *bundle.Config) { c.Resource = nil },
			"resource: must be non-nil",
		),
		Entry(
			"project",
			func(c *bundle.Config) { c.Project = nil },
			"project: must be non-nil",
		),
		Entry(
			"group",
			func(c *bundle.Config) { c.Group = nil },
			"group: must be non-nil",
		),
		Entry(
			"panel",
			func(c *bundle.Config) { c.Panel = nil },
			"panel: must be non-nil",
		),
		Entry("imex", func(c *bundle.Config) { c.ImEx = nil }, "imex: must be non-nil"),
		Entry(
			"retention",
			func(c *bundle.Config) { c.Retention = nil },
			"retention: must be non-nil",
		),
		Entry(
			"channel",
			func(c *bundle.Config) { c.Channel = nil },
			"channel: must be non-nil",
		),
		Entry(
			"calculation",
			func(c *bundle.Config) { c.Calculation = nil },
			"calculation: must be non-nil",
		),
		Entry("arc", func(c *bundle.Config) { c.Arc = nil }, "arc: must be non-nil"),
		Entry("task", func(c *bundle.Config) { c.Task = nil }, "task: must be non-nil"),
		Entry("rack", func(c *bundle.Config) { c.Rack = nil }, "rack: must be non-nil"),
		Entry(
			"status",
			func(c *bundle.Config) { c.Status = nil },
			"status: must be non-nil",
		),
		Entry("db", func(c *bundle.Config) { c.DB = nil }, "db: must be non-nil"),
	)

	It("Should take each field set on the override", func() {
		Expect(bundle.Config{}.Override(full())).To(Equal(full()))
	})

	It("Should keep each field the override leaves unset", func() {
		Expect(full().Override(bundle.Config{})).To(Equal(full()))
	})
})
