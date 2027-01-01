// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package zyn_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"github.com/synnaxlabs/x/zyn"
)

var _ = Describe("Bool", func() {
	Describe("Basic Parsing", func() {
		Specify("interface destination", func() {
			var dest any
			Expect(zyn.Bool().Parse("true", &dest)).To(Succeed())
			Expect(dest).To(BeTrue())
		})

		Specify("boolean value", func() {
			var dest bool
			Expect(zyn.Bool().Parse(true, &dest)).To(Succeed())
			Expect(dest).To(BeTrue())
		})

		Specify("string 'true'", func() {
			var dest bool
			Expect(zyn.Bool().Parse("true", &dest)).To(Succeed())
			Expect(dest).To(BeTrue())
		})

		Specify("string '1'", func() {
			var dest bool
			Expect(zyn.Bool().Parse("1", &dest)).To(Succeed())
			Expect(dest).To(BeTrue())
		})

		Specify("string 'false'", func() {
			var dest bool
			Expect(zyn.Bool().Parse("false", &dest)).To(Succeed())
			Expect(dest).To(BeFalse())
		})

		Specify("string '0'", func() {
			var dest bool
			Expect(zyn.Bool().Parse("0", &dest)).To(Succeed())
			Expect(dest).To(BeFalse())
		})

		Specify("integer 1", func() {
			var dest bool
			Expect(zyn.Bool().Parse(1, &dest)).To(Succeed())
			Expect(dest).To(BeTrue())
		})

		Specify("integer 0", func() {
			var dest bool
			Expect(zyn.Bool().Parse(0, &dest)).To(Succeed())
			Expect(dest).To(BeFalse())
		})

		Specify("unsigned integer 1", func() {
			var dest bool
			Expect(zyn.Bool().Parse(uint8(1), &dest)).To(Succeed())
			Expect(dest).To(BeTrue())
		})

		Specify("float 1.0", func() {
			var dest bool
			Expect(zyn.Bool().Parse(1.0, &dest)).To(Succeed())
			Expect(dest).To(BeTrue())
		})

		Specify("float 0.0", func() {
			var dest bool
			Expect(zyn.Bool().Parse(0.0, &dest)).To(Succeed())
			Expect(dest).To(BeFalse())
		})
	})

	Describe("Parse checks", func() {
		It("Should return nil if the value is a valid boolean", func() {
			Expect(zyn.Bool().Parse(true, new(bool))).To(Succeed())
		})
		It("Should return nil if the value is not a valid boolean", func() {
			Expect(
				zyn.Bool().Parse(struct{}{}, new(bool)),
			).To(MatchError(validate.ErrInvalidType))
		})
		It("Should fail when a required boolean receives nil", func() {
			Expect(
				zyn.Bool().Parse(nil, new(bool)),
			).To(MatchError(validate.ErrRequired))
		})
	})

	Describe("Invalid Inputs", func() {
		Specify("invalid string", func() {
			var dest bool
			Expect(
				zyn.Bool().Parse("invalid", &dest),
			).To(MatchError(ContainSubstring("invalid boolean string 'invalid': must be 'true', 'false', '1', or '0'")))
		})

		Specify("nil pointer", func() {
			var dest *bool
			Expect(
				zyn.Bool().Parse(true, dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("non-pointer destination", func() {
			var dest bool
			Expect(
				zyn.Bool().Parse(true, dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("nil interface", func() {
			var dest any
			Expect(
				zyn.Bool().Parse(true, dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("invalid type", func() {
			var dest bool
			Expect(
				zyn.Bool().Parse(struct{}{}, &dest),
			).To(MatchError(ContainSubstring("expected boolean, string, number, or nil")))
		})

		Specify("string destination", func() {
			var dest string
			Expect(
				zyn.Bool().Parse(true, &dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("numeric destination", func() {
			var dest int
			Expect(
				zyn.Bool().Parse(true, &dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("float destination", func() {
			var dest float64
			Expect(
				zyn.Bool().Parse(true, &dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("channel destination", func() {
			var dest chan bool
			Expect(
				zyn.Bool().Parse(true, &dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("slice destination", func() {
			var dest []bool
			Expect(
				zyn.Bool().Parse(true, &dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("map destination", func() {
			var dest map[string]string
			Expect(
				zyn.Bool().Parse(true, &dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("struct destination", func() {
			var dest struct{ Flag bool }
			Expect(
				zyn.Bool().Parse(true, &dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})
	})

	Describe("Required Fields", func() {
		Specify("required field with nil value", func() {
			var dest bool
			Expect(zyn.Bool().Parse(nil, &dest)).To(MatchError(validate.ErrRequired))
		})
	})

	Describe("Dump", func() {
		Specify("boolean value", func() {
			Expect(zyn.Bool().Dump(true)).To(BeTrue())
		})

		Specify("string 'true'", func() {
			result := MustSucceed(zyn.Bool().Dump("true"))
			Expect(result).To(BeTrue())
		})

		Specify("string '1'", func() {
			result := MustSucceed(zyn.Bool().Dump("1"))
			Expect(result).To(BeTrue())
		})

		Specify("string 'false'", func() {
			result := MustSucceed(zyn.Bool().Dump("false"))
			Expect(result).To(BeFalse())
		})

		Specify("string '0'", func() {
			result := MustSucceed(zyn.Bool().Dump("0"))
			Expect(result).To(BeFalse())
		})

		Specify("integer 1", func() {
			result := MustSucceed(zyn.Bool().Dump(1))
			Expect(result).To(BeTrue())
		})

		Specify("integer 0", func() {
			result := MustSucceed(zyn.Bool().Dump(0))
			Expect(result).To(BeFalse())
		})

		Specify("unsigned integer 1", func() {
			Expect(MustSucceed(zyn.Bool().Dump(uint(1)))).To(BeTrue())
		})

		Specify("float 1.0", func() {
			result := MustSucceed(zyn.Bool().Dump(1.0))
			Expect(result).To(BeTrue())
		})

		Specify("float 0.0", func() {
			result := MustSucceed(zyn.Bool().Dump(0.0))
			Expect(result).To(BeFalse())
		})

		Specify("invalid string", func() {
			Expect(
				zyn.Bool().Dump("invalid"),
			).Error().
				To(MatchError(ContainSubstring("invalid boolean string 'invalid': must be 'true', 'false', '1', or '0'")))
		})

		Specify("nil value", func() {
			Expect(zyn.Bool().Dump(nil)).Error().To(MatchError(validate.ErrRequired))
		})

		Specify("nil pointer", func() {
			var b *bool
			Expect(zyn.Bool().Dump(b)).Error().To(MatchError(validate.ErrRequired))
		})

		Specify("invalid type", func() {
			Expect(
				zyn.Bool().Dump(struct{}{}),
			).Error().
				To(MatchError(ContainSubstring("expected boolean, string, number, or nil")))
		})

		Specify("custom type", func() {
			type MyBool bool
			result := MustSucceed(zyn.Bool().Dump(MyBool(true)))
			Expect(result).To(BeTrue())
		})
	})
})
