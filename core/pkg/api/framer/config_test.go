// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac"
	"github.com/synnaxlabs/synnax/pkg/service/activity"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/auth/password"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
)

var _ = Describe("ServiceConfig", func() {
	full := func() apiframer.ServiceConfig {
		return apiframer.ServiceConfig{
			DB:              &gorp.DB{},
			Instrumentation: alamos.New("test"),
			Framer:          &framer.Service{},
			Channel:         &channel.Service{},
			Calculation:     &calculation.Service{},
			RBAC:            &rbac.Service{},
			Errors:          errors.NewCodec(),
			User:            &user.Service{},
			APIKey:          &apikey.Service{},
			Password:        &password.Service{},
			Rack:            &rack.Service{},
			Namer:           &apichannel.Namer{},
			Task:            &task.Service{},
			Activity:        &activity.Service{},
			Ranger:          &ranger.Service{},
		}
	}

	Describe("Validate", func() {
		It("Should succeed when every service is set", func() {
			Expect(full().Validate()).To(Succeed())
		})

		DescribeTable(
			"Should fail when a service is missing",
			func(unset func(*apiframer.ServiceConfig), msg string) {
				cfg := full()
				unset(&cfg)
				Expect(cfg.Validate()).To(MatchError(msg))
			},
			Entry(
				"db",
				func(c *apiframer.ServiceConfig) { c.DB = nil },
				"db: must be non-nil",
			),
			Entry(
				"framer",
				func(c *apiframer.ServiceConfig) { c.Framer = nil },
				"framer: must be non-nil",
			),
			Entry(
				"channel",
				func(c *apiframer.ServiceConfig) { c.Channel = nil },
				"channel: must be non-nil",
			),
			Entry(
				"calculation",
				func(c *apiframer.ServiceConfig) { c.Calculation = nil },
				"calculation: must be non-nil",
			),
			Entry(
				"rbac",
				func(c *apiframer.ServiceConfig) { c.RBAC = nil },
				"rbac: must be non-nil",
			),
			Entry(
				"errors",
				func(c *apiframer.ServiceConfig) { c.Errors = nil },
				"errors: must be non-nil",
			),
			Entry(
				"user",
				func(c *apiframer.ServiceConfig) { c.User = nil },
				"user: must be non-nil",
			),
			Entry(
				"api key",
				func(c *apiframer.ServiceConfig) { c.APIKey = nil },
				"api_key: must be non-nil",
			),
			Entry(
				"password",
				func(c *apiframer.ServiceConfig) { c.Password = nil },
				"password: must be non-nil",
			),
			Entry(
				"rack",
				func(c *apiframer.ServiceConfig) { c.Rack = nil },
				"rack: must be non-nil",
			),
			Entry(
				"namer",
				func(c *apiframer.ServiceConfig) { c.Namer = nil },
				"namer: must be non-nil",
			),
			Entry(
				"task",
				func(c *apiframer.ServiceConfig) { c.Task = nil },
				"task: must be non-nil",
			),
			Entry(
				"activity",
				func(c *apiframer.ServiceConfig) { c.Activity = nil },
				"activity: must be non-nil",
			),
			Entry(
				"ranger",
				func(c *apiframer.ServiceConfig) { c.Ranger = nil },
				"ranger: must be non-nil",
			),
		)
	})

	Describe("Override", func() {
		It("Should take the other config's services when set", func() {
			cfg := full()
			merged := apiframer.ServiceConfig{}.Override(cfg)
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Framer).To(BeIdenticalTo(cfg.Framer))
			Expect(merged.Channel).To(BeIdenticalTo(cfg.Channel))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
			Expect(merged.Errors).To(BeIdenticalTo(cfg.Errors))
			Expect(merged.User).To(BeIdenticalTo(cfg.User))
			Expect(merged.APIKey).To(BeIdenticalTo(cfg.APIKey))
			Expect(merged.Password).To(BeIdenticalTo(cfg.Password))
			Expect(merged.Rack).To(BeIdenticalTo(cfg.Rack))
			Expect(merged.Namer).To(BeIdenticalTo(cfg.Namer))
			Expect(merged.Task).To(BeIdenticalTo(cfg.Task))
			Expect(merged.Activity).To(BeIdenticalTo(cfg.Activity))
			Expect(merged.Ranger).To(BeIdenticalTo(cfg.Ranger))
			Expect(merged.Meta).To(Equal(cfg.Meta))
		})

		It("Should keep the receiver's services when the other's are nil", func() {
			cfg := full()
			merged := cfg.Override(apiframer.ServiceConfig{})
			Expect(merged.DB).To(BeIdenticalTo(cfg.DB))
			Expect(merged.Framer).To(BeIdenticalTo(cfg.Framer))
			Expect(merged.Channel).To(BeIdenticalTo(cfg.Channel))
			Expect(merged.RBAC).To(BeIdenticalTo(cfg.RBAC))
			Expect(merged.Errors).To(BeIdenticalTo(cfg.Errors))
			Expect(merged.User).To(BeIdenticalTo(cfg.User))
			Expect(merged.APIKey).To(BeIdenticalTo(cfg.APIKey))
			Expect(merged.Password).To(BeIdenticalTo(cfg.Password))
			Expect(merged.Rack).To(BeIdenticalTo(cfg.Rack))
			Expect(merged.Namer).To(BeIdenticalTo(cfg.Namer))
			Expect(merged.Task).To(BeIdenticalTo(cfg.Task))
			Expect(merged.Activity).To(BeIdenticalTo(cfg.Activity))
			Expect(merged.Ranger).To(BeIdenticalTo(cfg.Ranger))
			Expect(merged.Meta).To(Equal(cfg.Meta))
		})
	})
})
