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
	"encoding/json/jsontext"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/x/payload"
	. "github.com/synnaxlabs/x/testutil"
)

var (
	stringRule = func(v string) icd.JSONMatch {
		return icd.JSONMatch{Variant: icd.StringJSONMatch{Value: v}}
	}
	booleanRule = func(v bool) icd.JSONMatch {
		return icd.JSONMatch{Variant: icd.BooleanJSONMatch{Value: v}}
	}
	integerRule = func(v int64) icd.JSONMatch {
		return icd.JSONMatch{Variant: icd.IntegerJSONMatch{Value: payload.Integer(v)}}
	}
	unsignedRule = func(v uint64) icd.JSONMatch {
		return icd.JSONMatch{
			Variant: icd.UnsignedJSONMatch{Value: payload.Unsigned(v)},
		}
	}
	floatRule = func(v float64) icd.JSONMatch {
		return icd.JSONMatch{Variant: icd.FloatJSONMatch{Value: payload.Float(v)}}
	}
)

var _ = Describe("JSONClaims", func() {
	DescribeTable("Should return the earlier message of a value that two rules meet",
		func(first, second icd.JSONMatch, value string) {
			claims := icd.NewJSONClaims()
			taken, _, typed := claims.Claim(first, 0)
			Expect(typed).To(BeTrue())
			Expect(taken).To(Equal(-1))
			taken, text, typed := claims.Claim(second, 1)
			Expect(typed).To(BeTrue())
			Expect(taken).To(Equal(0))
			Expect(text).To(Equal(value))
		},
		Entry("two strings", stringRule("status"), stringRule("status"), `"status"`),
		Entry("two booleans", booleanRule(true), booleanRule(true), "true"),
		Entry("an integer and an unsigned", integerRule(3), unsignedRule(3), "3"),
		Entry("an integer and a float", integerRule(3), floatRule(3), "3"),
		Entry("a float and an integer", floatRule(3), integerRule(3), "3"),
		Entry("an integer that rounds to a float claimed after it",
			integerRule(9007199254740993), floatRule(9007199254740992),
			"9007199254740993"),
	)

	DescribeTable("Should keep rules that meet different values apart",
		func(first, second icd.JSONMatch) {
			claims := icd.NewJSONClaims()
			claims.Claim(first, 0)
			taken, _, _ := claims.Claim(second, 1)
			Expect(taken).To(Equal(-1))
		},
		Entry("two strings", stringRule("a"), stringRule("b")),
		Entry("a string and a number", stringRule("3"), integerRule(3)),
		Entry("a negative integer and a large unsigned", integerRule(-1),
			unsignedRule(18446744073709551615)),
		Entry("a float with a fraction and an integer", floatRule(2.5), integerRule(2)),
	)

	It("Should claim nothing for a present rule", func() {
		claims := icd.NewJSONClaims()
		present := icd.JSONMatch{Variant: icd.PresentJSONMatch{}}
		_, _, typed := claims.Claim(present, 0)
		Expect(typed).To(BeFalse())
		_, _, typed = claims.Claim(present, 1)
		Expect(typed).To(BeFalse())
	})

	Describe("Finding the message of a value", func() {
		var claims *icd.JSONClaims
		BeforeEach(func() {
			claims = icd.NewJSONClaims()
			claims.Claim(stringRule("status"), 0)
			claims.Claim(booleanRule(false), 1)
			claims.Claim(integerRule(-4), 2)
			claims.Claim(floatRule(2.5), 3)
		})

		It("Should find the message of a string and of a boolean", func() {
			Expect(MustBeOk(claims.Text([]byte("status")))).To(Equal(0))
			_, ok := claims.Text([]byte("event"))
			Expect(ok).To(BeFalse())
			Expect(MustBeOk(claims.Boolean(false))).To(Equal(1))
			_, ok = claims.Boolean(true)
			Expect(ok).To(BeFalse())
		})

		DescribeTable("Should find the message of a number",
			func(number string, message int, found bool) {
				m, ok := MustSucceed2(claims.Number(jsontext.Value(number)))
				Expect(ok).To(Equal(found))
				if found {
					Expect(m).To(Equal(message))
				}
			},
			Entry("an integer", "-4", 2, true),
			Entry("a float", "2.5", 3, true),
			Entry("a number that no rule meets", "7", 0, false),
		)

		It(
			"Should return the parse error of a number when a rule tests numbers",
			func() {
				Expect(claims.Number(jsontext.Value("1e999999999999"))).Error().
					To(MatchError(ContainSubstring("number")))
			},
		)

		It("Should match no number, even one that does not parse, with no number rule",
			func() {
				empty := icd.NewJSONClaims()
				empty.Claim(stringRule("status"), 0)
				_, ok := MustSucceed2(empty.Number(jsontext.Value("1e999999999999")))
				Expect(ok).To(BeFalse())
			})
	})
})

var _ = Describe("CANClaims", func() {
	claimed := func(claims *icd.CANClaims, id icd.CANIdentifier, message int) bool {
		_, _, ok := claims.Claim(id, message)
		return ok
	}
	DescribeTable(
		"Should return the earlier message of a frame that two IDs meet",
		func(first, second icd.CANIdentifier, frame uint32) {
			var claims icd.CANClaims
			Expect(claimed(&claims, first, 0)).To(BeFalse())
			taken, shared, ok := claims.Claim(second, 1)
			Expect(ok).To(BeTrue())
			Expect(taken).To(Equal(0))
			Expect(shared).To(Equal(frame))
		},
		Entry(
			"two equal standard IDs",
			icd.CANIdentifier{ID: 0x101},
			icd.CANIdentifier{ID: 0x101},
			uint32(0x101),
		),
		Entry(
			"two equal extended IDs",
			icd.CANIdentifier{ID: 0x1ABCDEF, Extended: true},
			icd.CANIdentifier{ID: 0x1ABCDEF, Extended: true},
			uint32(0x1ABCDEF),
		),
		Entry(
			"an ID under the mask of another",
			icd.CANIdentifier{ID: 0x100, Mask: new(uint32(0x700))},
			icd.CANIdentifier{ID: 0x1FF},
			uint32(0x1FF),
		),
		Entry(
			"two masks that both pass a frame",
			icd.CANIdentifier{ID: 0x100, Mask: new(uint32(0x700))},
			icd.CANIdentifier{ID: 0x00F, Mask: new(uint32(0x00F))},
			uint32(0x10F),
		),
		Entry(
			"a J1939 group at two priorities",
			icd.CANIdentifier{
				ID:        0x18FECA00,
				Extended:  true,
				Transport: icd.Transport{Variant: icd.J1939Transport{}},
			},
			icd.CANIdentifier{ID: 0x0CFECA00, Extended: true},
			uint32(0x0CFECA00),
		),
	)

	DescribeTable(
		"Should keep IDs that meet different frames apart",
		func(first, second icd.CANIdentifier) {
			var claims icd.CANClaims
			Expect(claimed(&claims, first, 0)).To(BeFalse())
			Expect(claimed(&claims, second, 1)).To(BeFalse())
		},
		Entry(
			"two standard IDs",
			icd.CANIdentifier{ID: 0x101},
			icd.CANIdentifier{ID: 0x102},
		),
		Entry(
			"a standard and an extended ID of one value",
			icd.CANIdentifier{ID: 0x101},
			icd.CANIdentifier{ID: 0x101, Extended: true},
		),
		Entry(
			"an ID outside the mask of another",
			icd.CANIdentifier{
				ID:   0x100,
				Mask: new(uint32(0x700)),
			},
			icd.CANIdentifier{ID: 0x2FF},
		),
		Entry(
			"a fast packet at two priorities",
			icd.CANIdentifier{
				ID:        0x0DF80500,
				Extended:  true,
				Transport: icd.Transport{Variant: icd.FastPacketTransport{}},
			},
			icd.CANIdentifier{
				ID:        0x09F80500,
				Extended:  true,
				Transport: icd.Transport{Variant: icd.FastPacketTransport{}},
			},
		),
	)

	It("Should return the earliest of several messages that meet a frame", func() {
		var claims icd.CANClaims
		Expect(claimed(&claims, icd.CANIdentifier{ID: 0x101}, 0)).To(BeFalse())
		Expect(claimed(&claims, icd.CANIdentifier{ID: 0x101}, 1)).To(BeTrue())
		taken, _, ok := claims.Claim(icd.CANIdentifier{ID: 0x101}, 2)
		Expect(ok).To(BeTrue())
		Expect(taken).To(Equal(0))
	})

	It("Should not claim an ID that exceeds the maximum of its kind", func() {
		var claims icd.CANClaims
		Expect(claimed(&claims, icd.CANIdentifier{ID: 0x800}, 0)).To(BeFalse())
		Expect(claimed(&claims, icd.CANIdentifier{ID: 0x800}, 1)).To(BeFalse())
	})
})

var _ = Describe("Unclaimed", func() {
	DescribeTable("Should report whether a payload has no identifier, prefix, or "+
		"match rule", func(p icd.Payload, unclaimed bool) {
		Expect(icd.Unclaimed(p)).To(Equal(unclaimed))
	},
		Entry("a binary payload with no identifier",
			icd.Payload{Variant: icd.BinaryPayload{}}, true),
		Entry("a binary payload with an identifier", icd.Payload{
			Variant: icd.BinaryPayload{Identifier: &icd.Identifier{
				Variant: icd.CANIdentifier{ID: 0x100},
			}},
		}, false),
		Entry("a text payload with no prefix",
			icd.Payload{Variant: icd.TextPayload{}}, true),
		Entry("a text payload with a prefix",
			icd.Payload{Variant: icd.TextPayload{Prefix: "T"}}, false),
		Entry("a JSON payload with no match rule",
			icd.Payload{Variant: icd.JSONPayload{}}, true),
		Entry("a JSON payload with a match rule",
			icd.Payload{Variant: icd.JSONPayload{Match: new(stringRule("status"))}},
			false),
	)
})
