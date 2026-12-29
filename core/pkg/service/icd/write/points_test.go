// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package write_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

var _ = Describe("Points", func() {
	at := config.Point{
		Address:  "plant/tank",
		Device:   resource.ID{Type: resource.TypeMqttBroker, Key: "broker"},
		Disabled: true,
	}

	It("Should return the point for each channel of the message in order, and "+
		"nothing for a value", func() {
		of := func(ch channel.Key) config.Point {
			p := at
			p.Channel = ch
			return p
		}
		channelBinding := func(ch channel.Key) icd.WriteBinding {
			return icd.WriteBinding{Variant: icd.ChannelWriteBinding{
				WriteBaseBinding: icd.WriteBaseBinding{Field: uuid.New()},
				Channel:          ch,
			}}
		}
		Expect(write.Points(at, icd.WriteMessage{Bindings: []icd.WriteBinding{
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
		Expect(write.Points(at, icd.WriteMessage{})).To(BeEmpty())
	})
})
