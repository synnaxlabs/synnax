// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	v2 "github.com/synnaxlabs/synnax/pkg/service/ni/device/versions/v2"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Device", func() {
	It("Should have a table prefix of its own", func() {
		Expect(types.Name[v2.Device]()).To(Equal("ni_device"))
	})

	It("Should identify itself by its key", func() {
		key := uuid.MustParse("22222222-2222-4222-8222-222222222222")
		d := v2.Device{Key: key}
		Expect(d.GorpKey()).To(Equal(key))
		Expect(d.ResourceID()).To(Equal(resource.ID{
			Type: resource.TypeNIDevice,
			Key:  key.String(),
		}))
	})

	Describe("DigitalOutputChannels", func() {
		It("Should accept a line with a command and no state", func() {
			ch := v2.DigitalOutputChannels{
				Lines: map[uint8]channel.CommandStatePair{0: {Command: 1}},
			}
			Expect(ch.Validate()).To(Succeed())
		})

		It("Should reject a line with no command", func() {
			ch := v2.DigitalOutputChannels{
				Lines: map[uint8]channel.CommandStatePair{
					3: {State: new(channel.Key(2))},
				},
			}
			Expect(ch.Validate()).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("lines.3.command")),
			))
		})
	})
})
