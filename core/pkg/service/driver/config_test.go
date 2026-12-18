// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
)

var _ = Describe("Config", func() {
	Describe("Validate", func() {
		It("should fail when DB is nil", func() {
			cfg := driver.Config{
				Rack:      rackService,
				RackKey:   coreRack,
				Task:      taskService,
				Framer:    framerSvc,
				Channel:   channelSvc,
				Factories: []driver.Factory{&mockFactory{name: "test"}},
				HostKey:   1,
			}
			Expect(
				cfg.Validate(),
			).To(MatchError(ContainSubstring("db: must be non-nil")))
		})

		It("should fail when Rack is nil", func() {
			cfg := driver.Config{
				DB:        db,
				Task:      taskService,
				Framer:    framerSvc,
				Channel:   channelSvc,
				Factories: []driver.Factory{&mockFactory{name: "test"}},
				HostKey:   1,
			}
			Expect(
				cfg.Validate(),
			).To(MatchError(ContainSubstring("rack: must be non-nil")))
		})

		It("should fail when Task is nil", func() {
			cfg := driver.Config{
				DB:        db,
				Rack:      rackService,
				RackKey:   coreRack,
				Framer:    framerSvc,
				Channel:   channelSvc,
				Factories: []driver.Factory{&mockFactory{name: "test"}},
				HostKey:   1,
			}
			Expect(
				cfg.Validate(),
			).To(MatchError(ContainSubstring("task: must be non-nil")))
		})

		It("should fail when Factories is empty", func() {
			cfg := driver.Config{
				DB:      db,
				Rack:    rackService,
				RackKey: coreRack,
				Task:    taskService,
				Framer:  framerSvc,
				Channel: channelSvc,
				HostKey: 1,
			}
			Expect(
				cfg.Validate(),
			).To(MatchError(ContainSubstring("factories: must be non-empty")))
		})

		It("should fail when RackKey is zero", func() {
			cfg := driver.Config{
				DB:        db,
				Rack:      rackService,
				Task:      taskService,
				Framer:    framerSvc,
				Channel:   channelSvc,
				Factories: []driver.Factory{&mockFactory{name: "test"}},
				HostKey:   1,
			}
			Expect(
				cfg.Validate(),
			).To(MatchError(ContainSubstring("rack_key: must be non-zero")))
		})

		It("should fail when HostKey is zero", func() {
			cfg := driver.Config{
				DB:        db,
				Rack:      rackService,
				RackKey:   coreRack,
				Task:      taskService,
				Framer:    framerSvc,
				Channel:   channelSvc,
				Factories: []driver.Factory{&mockFactory{name: "test"}},
			}
			Expect(
				cfg.Validate(),
			).To(MatchError(ContainSubstring("host_key: must be non-zero")))
		})

		It("should fail when StopTimeout is negative", func() {
			cfg := driver.Config{
				DB:          db,
				Rack:        rackService,
				RackKey:     coreRack,
				Task:        taskService,
				Framer:      framerSvc,
				Channel:     channelSvc,
				Factories:   []driver.Factory{&mockFactory{name: "test"}},
				HostKey:     1,
				StopTimeout: -1,
			}
			Expect(
				cfg.Validate(),
			).To(MatchError(ContainSubstring("stop_timeout: must be positive")))
		})
	})
})
