// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rtsp_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Factory", func() {
	It("Should require its services", func() {
		Expect(rtsp.NewFactory()).Error().To(MatchError(validate.ErrValidation))
	})

	It("Should have the name of the integration that a rack lists", func() {
		Expect(newFactory().Name()).To(Equal("rtsp"))
	})

	It("Should run one scan task on each rack", func() {
		Expect(newFactory().InitialTasks()).To(Equal([]task.Task{
			{Name: "RTSP Scanner", Type: "rtsp_scan"},
		}))
	})

	It("Should leave a task of another type to its own factory", func(ctx SpecContext) {
		Expect(newFactory().ConfigureTask(
			ctx, task.Task{Type: "mqtt_read"}, driver.NoCommand,
		)).Error().To(MatchError(driver.ErrTaskNotHandled))
	})
})
