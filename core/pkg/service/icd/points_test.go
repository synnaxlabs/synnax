// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package icd_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

var _ = Describe("Points", func() {
	at := config.Point{
		Address:  "plant/tank",
		Device:   resource.ID{Type: resource.TypeMqttBroker, Key: "broker"},
		Disabled: true,
	}
	of := func(ch channel.Key) config.Point {
		p := at
		p.Channel = ch
		return p
	}

	Describe("ReadPoints", func() {
		It("Should return the point for each channel of the messages in order", func() {
			Expect(icd.ReadPoints(
				at,
				icd.ReadMessage{
					Bindings: []icd.ReadBinding{{Channel: 3}, {Channel: 1}},
				},
				icd.ReadMessage{},
				icd.ReadMessage{Bindings: []icd.ReadBinding{{Channel: 2}}},
			)).To(Equal([]config.Point{of(3), of(1), of(2)}))
		})

		It("Should return no points for no messages", func() {
			Expect(icd.ReadPoints(at)).To(BeEmpty())
		})
	})

	Describe("WritePoints", func() {
		channelBinding := func(ch channel.Key) icd.WriteBinding {
			return icd.WriteBinding{Variant: icd.ChannelWriteBinding{
				WriteBaseBinding: icd.WriteBaseBinding{Field: uuid.New()},
				Channel:          ch,
			}}
		}

		It("Should return the point for each channel of the message in order, and "+
			"nothing for a value", func() {
			Expect(icd.WritePoints(at, icd.WriteMessage{Bindings: []icd.WriteBinding{
				channelBinding(3),
				{Variant: icd.ValueWriteBinding{
					WriteBaseBinding: icd.WriteBaseBinding{Field: uuid.New()},
					Value: icd.WriteValue{
						Variant: icd.StringWriteValue{Value: "auto"},
					},
				}},
				{},
				channelBinding(1),
			}})).To(Equal([]config.Point{of(3), of(1)}))
		})

		It("Should return no points for a message with no bindings", func() {
			Expect(icd.WritePoints(at, icd.WriteMessage{})).To(BeEmpty())
		})
	})
})
