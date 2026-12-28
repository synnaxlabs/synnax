// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read_test

import (
	"github.com/samber/lo"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

var _ = Describe("Points", func() {
	at := config.Point{
		Address:  "plant/tank",
		Device:   resource.ID{Type: resource.TypeMqttBroker, Key: "broker"},
		Disabled: true,
	}

	It("Should return the point for each channel of the messages in order", func() {
		of := func(ch channel.Key) config.Point {
			p := at
			p.Channel = ch
			return p
		}
		Expect(read.Points(
			at,
			icd.ReadMessage{Bindings: []icd.ReadBinding{{Channel: 3}, {Channel: 1}}},
			icd.ReadMessage{},
			icd.ReadMessage{Bindings: []icd.ReadBinding{{Channel: 2}}},
		)).To(Equal([]config.Point{of(3), of(1), of(2)}))
	})

	It("Should return the point for the channel of the raw readings", func() {
		channels := lo.Map(
			read.Points(at, icd.ReadMessage{Bindings: []icd.ReadBinding{
				saving(icd.ReadBinding{Channel: 3}, 4), {Channel: 1},
			}}),
			func(p config.Point, _ int) channel.Key { return p.Channel },
		)
		Expect(channels).To(Equal([]channel.Key{3, 4, 1}))
	})

	It("Should return no points for no messages", func() {
		Expect(read.Points(at)).To(BeEmpty())
	})
})
