// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package wiring_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Wiring", func() {
	device := func(key string) resource.ID {
		return resource.ID{Type: resource.TypeLabjackDevice, Key: key}
	}
	t7 := device("5f0c8f6a-6a50-4f52-8a4b-0f4f3c1d2e01")
	t8 := device("5f0c8f6a-6a50-4f52-8a4b-0f4f3c1d2e02")
	// field returns a slot of the channel field of ch, which holds wired at place.
	field := func(ch *channel.Key, place string, wired ...channel.Key) wiring.Slot {
		return wiring.Slot{
			Device:  t7,
			Place:   place,
			Channel: *ch,
			Set:     func(key channel.Key) { *ch = key },
			Wired:   wired,
		}
	}

	Describe("EntryPath", func() {
		It("Should name a field of one channel of a config", func() {
			Expect(wiring.EntryPath(2, "cmd_channel")).
				To(Equal([]string{"channels", "2", "cmd_channel"}))
		})
	})

	Describe("Slot", func() {
		DescribeTable("In", func(path []string, holds bool) {
			config := map[string]any{"channels": []any{
				map[string]any{"port": "AIN0"},
				map[string]any{"port": "AIN1", "channel": 0},
			}}
			Expect(wiring.Slot{Path: path}.In(config)).To(Equal(holds))
		},
			Entry("a field with a zero", []string{"channels", "1", "channel"}, true),
			Entry("a field that is left out",
				[]string{"channels", "0", "channel"}, false),
			Entry("an item past the end", []string{"channels", "2", "channel"}, false),
			Entry("a step into a list by name",
				[]string{"channels", "first", "channel"}, false),
			Entry("a step into a text",
				[]string{"channels", "0", "port", "channel"}, false),
		)
	})

	Describe("Places", func() {
		It("Should hold each channel of a place and no zero channel", func() {
			places := make(wiring.Places)
			places.Add("AIN0", 1)
			places.Add("AIN0", 2)
			places.Add("AIN1", 0)
			places.AddOptional("DIO0", new(channel.Key(3)))
			places.AddOptional("DIO1", new(channel.Key(0)))
			places.AddOptional("DIO2", nil)
			Expect(places).To(Equal(wiring.Places{"AIN0": {1, 2}, "DIO0": {3}}))
		})
	})

	Describe("Join", func() {
		var reads []uuid.UUID
		BeforeEach(func() { reads = nil })
		read := func(
			_ context.Context, _ gorp.Snapshot, key uuid.UUID,
		) (wiring.Places, error) {
			reads = append(reads, key)
			if key.String() != t7.Key {
				return nil, errors.Wrapf(query.ErrNotFound, "device %s", key)
			}
			return wiring.Places{"AIN0": {1}}, nil
		}
		at := func(dev resource.ID, place string) wiring.Slot {
			return wiring.Slot{Device: dev, Place: place}
		}

		It("Should set the channels of each place, and read each device once", func(
			ctx SpecContext,
		) {
			slots := MustSucceed(wiring.Join(
				ctx, nil, []wiring.Slot{at(t7, "AIN0"), at(t7, "AIN1")}, read,
			))
			Expect(slots).To(HaveExactElements(
				SatisfyAll(
					HaveField("Place", "AIN0"),
					HaveField("Wired", []channel.Key{1}),
				),
				SatisfyAll(HaveField("Place", "AIN1"), HaveField("Wired", BeEmpty())),
			))
			Expect(reads).To(HaveLen(1))
		})

		It("Should leave out a slot of no device and of a device that is gone", func(
			ctx SpecContext,
		) {
			Expect(wiring.Join(ctx, nil, []wiring.Slot{
				at(resource.ID{}, "AIN0"), at(t8, "AIN0"), at(t8, "AIN1"),
			}, read)).To(BeEmpty())
			Expect(reads).To(HaveLen(1))
		})

		It("Should return the error of a read", func(ctx SpecContext) {
			failure := errors.New("no disk")
			Expect(wiring.Join(ctx, nil, []wiring.Slot{at(t7, "AIN0")}, func(
				context.Context, gorp.Snapshot, uuid.UUID,
			) (wiring.Places, error) {
				return nil, failure
			})).Error().To(MatchError(failure))
		})

		It("Should refuse a device whose key is not a UUID", func(ctx SpecContext) {
			Expect(wiring.Join(
				ctx, nil, []wiring.Slot{at(device("t7"), "AIN0")}, read,
			)).Error().To(MatchError(ContainSubstring("labjack")))
			Expect(reads).To(BeEmpty())
		})
	})

	Describe("Of", func() {
		It("Should join the slots of a config", func(ctx SpecContext) {
			of := wiring.Of(
				func(place string) []wiring.Slot {
					return []wiring.Slot{{Device: t7, Place: place}}
				},
				func(
					context.Context, gorp.Snapshot, uuid.UUID,
				) (wiring.Places, error) {
					return wiring.Places{"AIN0": {1}}, nil
				},
			)
			Expect(of(ctx, nil, "AIN0")).
				To(HaveExactElements(HaveField("Wired", []channel.Key{1})))
		})
	})

	DescribeTable("Covered",
		func(covered bool, ch channel.Key, wired []channel.Key, others ...channel.Key) {
			slots := []wiring.Slot{field(&ch, "AIN0", wired...)}
			for _, other := range others {
				slots = append(slots, field(&other, "AIN0", wired...))
			}
			found := false
			for _, s := range wiring.Covered(slots) {
				found = found || s.Channel == ch
			}
			Expect(found).To(Equal(covered))
		},
		Entry("the device holds exactly the channel",
			true, channel.Key(1), []channel.Key{1}),
		Entry("the device holds none", false, channel.Key(1), nil),
		Entry("the device holds another", false, channel.Key(1), []channel.Key{2}),
		Entry("the device holds several", false, channel.Key(1), []channel.Key{1, 2}),
		Entry("the slot is empty", false, channel.Key(0), []channel.Key{1}),
		Entry("a second slot holds the same channel",
			true, channel.Key(1), []channel.Key{1}, channel.Key(1)),
		Entry("a second slot holds another channel",
			false, channel.Key(1), []channel.Key{1}, channel.Key(2)),
		Entry("a second slot is empty",
			false, channel.Key(1), []channel.Key{1}, channel.Key(0)),
	)

	Describe("Take", func() {
		DescribeTable("Should fill an empty slot from its device",
			func(want, ch channel.Key, wired []channel.Key, others ...channel.Key) {
				slots := []wiring.Slot{field(&ch, "AIN0", wired...)}
				for i := range others {
					slots = append(slots, field(&others[i], "AIN0", wired...))
				}
				empty := wiring.Take(slots)
				Expect(ch).To(Equal(want))
				if want == 0 {
					Expect(empty).To(ContainElement(HaveField("Place", "AIN0")))
				} else {
					Expect(empty).To(BeEmpty())
				}
			},
			Entry("the device holds one", channel.Key(1), channel.Key(0),
				[]channel.Key{1}),
			Entry("the device holds none", channel.Key(0), channel.Key(0), nil),
			Entry("the device holds several",
				channel.Key(0), channel.Key(0), []channel.Key{1, 2}),
			Entry("the slot holds a channel",
				channel.Key(2), channel.Key(2), []channel.Key{1}),
			Entry("a second slot holds a channel",
				channel.Key(0), channel.Key(0), []channel.Key{1}, channel.Key(1)),
			Entry("a second slot is empty too",
				channel.Key(1), channel.Key(0), []channel.Key{1}, channel.Key(0)),
		)

		It("Should keep apart the same place of two devices", func() {
			var first, second channel.Key = 0, 2
			other := field(&second, "AIN0", 2)
			other.Device = t8
			Expect(wiring.Take([]wiring.Slot{field(&first, "AIN0", 1), other})).
				To(BeEmpty())
			Expect(first).To(Equal(channel.Key(1)))
		})
	})
})
