// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package engine_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/link/replication/runtime/engine"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Adopted", func() {
	var (
		a   *engine.Adopted
		all = []telem.TimeRange{telem.TimeRangeMax}
	)
	BeforeEach(func() {
		a = engine.NewAdopted()
		a.Set(2, []telem.TimeRange{{Start: 10, End: 20}, {Start: 30, End: 40}})
		a.Set(1, []telem.TimeRange{{Start: 5, End: 6}})
	})

	It("Should hold the times of each channel", func() {
		Expect(a.Channels()).To(Equal(channel.Keys{1, 2}))
		Expect(a.Keep(1, all)).To(Equal([]telem.TimeRange{{Start: 5, End: 6}}))
	})

	It("Should replace the times of a channel", func() {
		a.Set(2, []telem.TimeRange{{Start: 50, End: 51}})
		Expect(a.Keep(2, all)).To(Equal([]telem.TimeRange{{Start: 50, End: 51}}))
		a.Set(2, nil)
		Expect(a.Channels()).To(Equal(channel.Keys{1}))
	})

	It("Should drop the channels that are not tracked", func() {
		a.Track(channel.Keys{2, 3})
		Expect(a.Channels()).To(Equal(channel.Keys{2}))
		a.Track(nil)
		Expect(a.Channels()).To(BeEmpty())
	})

	It("Should keep the owed times and the last sample", func() {
		left := []telem.TimeRange{
			{Start: 12, End: 15}, {Start: 18, End: 20}, {Start: 39, End: 40},
		}
		Expect(a.Keep(2, []telem.TimeRange{
			{Start: 18, End: 25}, {Start: 12, End: 14}, {Start: 14, End: 15},
		})).To(Equal(left))
		By("Keeping no time again that it dropped")
		Expect(a.Keep(2, []telem.TimeRange{{Start: 0, End: 20}})).To(Equal(left))
		Expect(a.Keep(2, nil)).To(Equal([]telem.TimeRange{{Start: 39, End: 40}}))
	})

	It("Should keep nothing of a channel without times", func() {
		Expect(a.Keep(3, all)).To(BeEmpty())
		Expect(a.Channels()).To(Equal(channel.Keys{1, 2}))
	})
})
