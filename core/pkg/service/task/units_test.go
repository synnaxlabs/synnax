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
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/task"
)

var _ = Describe("UnitsOf", func() {
	It("Should return the stated unit of each channel", func() {
		t := task.Task{ChannelSlots: []task.ChannelSlot{
			{Channel: new(channel.Key(1)), Unit: "bar"},
			{Channel: new(channel.Key(2))},
			{Channel: new(channel.Key(3)), Unit: "psi"},
			{Unit: "V"},
		}}
		Expect(task.UnitsOf(t, channel.Keys{1, 2})).
			To(Equal(map[channel.Key]string{1: "bar"}))
	})

	It("Should return no units for a task with no slots", func() {
		Expect(task.UnitsOf(task.Task{}, channel.Keys{1})).To(BeEmpty())
	})
})
