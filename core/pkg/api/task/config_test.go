// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package task_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apitask "github.com/synnaxlabs/synnax/pkg/api/task"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/move"
	taskprovision "github.com/synnaxlabs/synnax/pkg/service/task/provision"
)

var _ = Describe("ServiceConfig", func() {
	full := func() apitask.ServiceConfig {
		return apitask.ServiceConfig{
			DB:        &gorp.DB{},
			Task:      &task.Service{},
			Status:    &status.Service{},
			RBAC:      &rbac.Service{},
			Stopper:   &task.Stopper{},
			Provision: &taskprovision.Service{},
			Move:      &move.Service{},
		}
	}

	Describe("Validate", func() {
		It("Should succeed when every service is set", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should fail when a service is missing",
			func(unset func(*apitask.ServiceConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
			},
			Entry(
				"db",
				func(c *apitask.ServiceConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"task",
				func(c *apitask.ServiceConfig) { c.Task = nil },
				"task: must be non-nil",
			),
			Entry(
				"status",
				func(c *apitask.ServiceConfig) { c.Status = nil },
				"status: must be non-nil",
			),
			Entry(
				"rbac",
				func(c *apitask.ServiceConfig) { c.RBAC = nil },
				"rbac: must be non-nil",
			),
			Entry(
				"stopper",
				func(c *apitask.ServiceConfig) { c.Stopper = nil },
				"stopper: must be non-nil",
			),
			Entry(
				"provision",
				func(c *apitask.ServiceConfig) { c.Provision = nil },
				"provision: must be non-nil",
			),
			Entry(
				"move",
				func(c *apitask.ServiceConfig) { c.Move = nil },
				"move: must be non-nil",
			),
		)
	})

	Describe("Override", func() {
		It("Should take the other config's services when set", func() {
			cfg := full()
			merged := apitask.ServiceConfig{}.Override(cfg)
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Task).To(BeIdenticalTo(cfg.Task))
			Expect(merged.Status).To(BeIdenticalTo(cfg.Status))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
			Expect(merged.Stopper).To(BeIdenticalTo(cfg.Stopper))
			Expect(merged.Move).To(BeIdenticalTo(cfg.Move))
		})

		It("Should keep the receiver's services when the other's are nil", func() {
			cfg := full()
			merged := cfg.Override(apitask.ServiceConfig{})
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Task).To(BeIdenticalTo(cfg.Task))
			Expect(merged.Status).To(BeIdenticalTo(cfg.Status))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
			Expect(merged.Stopper).To(BeIdenticalTo(cfg.Stopper))
			Expect(merged.Move).To(BeIdenticalTo(cfg.Move))
		})
	})
})
