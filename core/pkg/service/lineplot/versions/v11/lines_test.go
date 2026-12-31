// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v11_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v0"
	v11 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v11"
	v8 "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions/v8"
)

var _ = Describe("Lines", func() {
	plot := uuid.New()

	Describe("LineKey", func() {
		It("Should key a line against time as an x1 channel of 0", func() {
			Expect(v11.LineKey(plot, v11.YAxisKeyY1, 5, nil)).
				To(Equal(v8.LineKey(plot, v11.YAxisKeyY1, 5, 0)))
		})

		It("Should key a line by its x1 channel", func() {
			x := channel.Key(3)
			Expect(v11.LineKey(plot, v11.YAxisKeyY2, 5, &x)).
				To(Equal(v8.LineKey(plot, v11.YAxisKeyY2, 5, 3)))
			Expect(v11.LineKey(plot, v11.YAxisKeyY2, 5, &x)).
				ToNot(Equal(v11.LineKey(plot, v11.YAxisKeyY2, 5, nil)))
		})
	})

	Describe("ReconcileLines", func() {
		It("Should give a new channel a line with default styling", func() {
			lines := v11.ReconcileLines(plot, v11.Channels{
				Y3: []channel.Key{7},
			}, nil)
			Expect(lines).To(HaveLen(1))
			Expect(lines[0].YAxis).To(Equal(v11.YAxisKeyY3))
			Expect(lines[0].YChannel).To(Equal(channel.Key(7)))
			Expect(lines[0].StrokeWidth).To(Equal(2.0))
			Expect(lines[0].Label).To(BeNil())
			Expect(lines[0].Key).To(Equal(v11.LineKey(plot, v11.YAxisKeyY3, 7, nil)))
		})

		It("Should keep the styling of a line and rekey it for the x1 channel", func() {
			x := channel.Key(9)
			old := v11.Line{
				Key:         "old",
				YAxis:       v11.YAxisKeyY4,
				YChannel:    7,
				StrokeWidth: 5,
			}
			lines := v11.ReconcileLines(plot, v11.Channels{
				X1: &x,
				Y4: []channel.Key{7},
			}, []v11.Line{old})
			Expect(lines).To(HaveLen(1))
			Expect(lines[0].StrokeWidth).To(Equal(5.0))
			Expect(lines[0].Key).To(Equal(v11.LineKey(plot, v11.YAxisKeyY4, 7, &x)))
		})

		It("Should give a channel bound twice to an axis one line", func() {
			lines := v11.ReconcileLines(plot, v11.Channels{
				Y1: []channel.Key{7, 7},
				Y2: []channel.Key{7},
			}, nil)
			Expect(lines).To(HaveLen(2))
			Expect(lines[0].YAxis).To(Equal(v11.YAxisKeyY1))
			Expect(lines[1].YAxis).To(Equal(v11.YAxisKeyY2))
		})

		It("Should drop the line of a channel on no axis", func() {
			lines := v11.ReconcileLines(plot, v11.Channels{}, []v11.Line{
				{YAxis: v11.YAxisKeyY1, YChannel: 7},
			})
			Expect(lines).To(BeEmpty())
		})
	})
})
