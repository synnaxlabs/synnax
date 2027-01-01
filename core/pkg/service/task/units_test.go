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
	It("Should return the stated unit of each channel, else the one it has", func() {
		t := task.Task{ChannelSlots: []task.ChannelSlot{
			{Channel: new(channel.Key(1)), Unit: "bar"},
			{Channel: new(channel.Key(2))},
			{Channel: new(channel.Key(3)), Unit: "psi"},
			{Channel: new(channel.Key(4)), UnitKey: new(channel.UnitKey(0))},
			{Channel: new(channel.Key(5)), UnitKey: new(channel.UnitKey(7))},
			{
				Channel: new(channel.Key(6)),
				Unit:    "kPa",
				UnitKey: new(channel.UnitKey(7)),
			},
			{Unit: "V"},
		}}
		texts, keys := task.UnitsOf(t, channel.Keys{1, 2, 4, 6})
		Expect(texts).To(Equal(map[channel.Key]string{1: "bar", 6: "kPa"}))
		Expect(keys).To(Equal(map[channel.Key]uint16{4: 0}))
	})

	It("Should return no units for a task with no slots", func() {
		texts, keys := task.UnitsOf(task.Task{}, channel.Keys{1})
		Expect(texts).To(BeEmpty())
		Expect(keys).To(BeEmpty())
	})
})
