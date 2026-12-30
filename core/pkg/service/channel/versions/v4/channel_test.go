// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v4_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	v4 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v4"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
)

var _ = Describe("Channel", func() {
	stored := v4.Channel{
		RawKey:   channel.NewKey(1, 7),
		Name:     "pressure",
		DataType: telem.Float32T,
	}
	virtual := v4.Channel{
		RawKey:   channel.NewKey(node.KeyFree, 9),
		Name:     "doubled",
		DataType: telem.Float32T,
		Virtual:  true,
	}

	It("Should keep the stored name", func() {
		Expect(types.Name[v4.Channel]()).To(Equal("Channel"))
	})

	It("Should return the key that it stores", func() {
		Expect(stored.Key()).To(Equal(channel.NewKey(1, 7)))
		Expect(stored.GorpKey()).To(Equal(stored.RawKey))
	})

	DescribeTable("Should tell the policy for concurrent writes and if it is free",
		func(ch v4.Channel, concurrency control.Concurrency, free bool) {
			Expect(ch.Concurrency()).To(Equal(concurrency))
			Expect(ch.Free()).To(Equal(free))
		},
		Entry("a stored channel", stored, control.ConcurrencyExclusive, false),
		Entry("a free virtual channel", virtual, control.ConcurrencyShared, true),
		Entry("a leased virtual channel", v4.Channel{
			RawKey: channel.NewKey(1, 8), Virtual: true,
		}, control.ConcurrencyShared, false),
	)

	It(
		"Should give the distribution layer its key, name, type, storage, and units",
		func() {
			ch := virtual
			ch.Unit, ch.Units = 2, map[v4.UnitKey]string{0: "psi", 2: "bar"}
			Expect(ch.Distribution()).To(Equal(channel.Channel{
				RawKey:   virtual.RawKey,
				Name:     "doubled",
				DataType: telem.Float32T,
				Virtual:  true,
				Unit:     2,
				Units:    map[uint16]string{0: "psi", 2: "bar"},
			}))
			Expect(virtual.Distribution().Units).To(BeNil())
		},
	)

	DescribeTable("Should differ in each field that Equals compares, unless excluded",
		func(field string, edit func(*v4.Channel)) {
			other := stored
			Expect(stored.Equals(other)).To(BeTrue())
			edit(&other)
			Expect(stored.Equals(other)).To(BeFalse())
			Expect(stored.Equals(other, field)).To(BeTrue())
		},
		Entry("key", "Key", func(c *v4.Channel) { c.RawKey++ }),
		Entry("name", "Name", func(c *v4.Channel) { c.Name = "other" }),
		Entry("data type", "DataType", func(c *v4.Channel) {
			c.DataType = telem.Int64T
		}),
		Entry("virtual", "Virtual", func(c *v4.Channel) { c.Virtual = true }),
	)

	It("Should give signals the origin of a copy only", func() {
		ch := stored
		ch.Origin = &v4.Origin{Core: uuid.New(), Channel: channel.NewKey(1, 3)}
		Expect(ch.ToPayload()).To(HaveKeyWithValue("origin", *ch.Origin))
		Expect(stored.ToPayload()).ToNot(HaveKey("origin"))
	})

	It("Should give signals that a copy held averages, minimums, or maximums", func() {
		ch := stored
		ch.Reduced = true
		Expect(ch.ToPayload()).To(HaveKeyWithValue("reduced", true))
		Expect(stored.ToPayload()).ToNot(HaveKey("reduced"))
	})

	DescribeTable(
		"Should refuse an origin that does not name a channel of a Core",
		func(origin v4.Origin, message string) {
			ch := stored
			ch.Origin = &origin
			Expect(ch.Validate()).To(MatchError(ContainSubstring(message)))
		},
		Entry("no Core", v4.Origin{Channel: 7}, "origin.core: must be non-zero"),
		Entry(
			"no channel",
			v4.Origin{Core: uuid.New()},
			"origin.channel: must be non-zero",
		),
	)

	It("Should give signals no index and no local key", func() {
		g := uuid.New()
		ch := stored
		ch.Group, ch.Description = &g, "of the tank"
		ch.Unit, ch.Units = 1, map[v4.UnitKey]string{0: "V", 1: "psi"}
		Expect(ch.ToPayload()).To(Equal(map[string]any{
			"key":         ch.RawKey,
			"name":        ch.Name,
			"data_type":   telem.Float32T,
			"virtual":     false,
			"description": "of the tank",
			"concurrency": control.ConcurrencyExclusive,
			"group":       g,
			"unit":        "psi",
		}))
		Expect(stored.ToPayload()).ToNot(HaveKey("group"))
		Expect(stored.ToPayload()).To(HaveKeyWithValue("unit", ""))
	})
})
