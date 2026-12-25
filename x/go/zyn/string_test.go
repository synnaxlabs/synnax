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
	"math"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
	"github.com/synnaxlabs/x/zyn"
)

type textMarshaler struct {
	text string
	err  error
}

func (t textMarshaler) MarshalText() ([]byte, error) { return []byte(t.text), t.err }

var _ = Describe("String", func() {
	Describe("Basic Parsing", func() {
		Specify("interface destination", func() {
			var dest any
			Expect(zyn.String().Parse(12, &dest)).To(Succeed())
			Expect(dest).To(Equal("12"))
		})

		Specify("string value", func() {
			var dest string
			Expect(zyn.String().Parse("hello", &dest)).To(Succeed())
			Expect(dest).To(Equal("hello"))
		})

		Specify("empty string", func() {
			var dest string
			Expect(zyn.String().Parse("", &dest)).To(Succeed())
			Expect(dest).To(Equal(""))
		})

		Specify("non-string type", func() {
			var dest string
			Expect(zyn.String().Parse(42, &dest)).To(Succeed())
			Expect(dest).To(Equal("42"))
		})
	})

	Describe("Parse checks", func() {
		It("Should return nil if the value is a valid string", func() {
			Expect(zyn.String().Parse("hello", new(string))).To(Succeed())
		})
		It("Should return nil if the value is not a valid string", func() {
			Expect(
				zyn.String().Parse(struct{}{}, new(string)),
			).To(MatchError(validate.ErrInvalidType))
		})
		It("Should succeed when an optional string receives nil", func() {
			Expect(zyn.String().Optional().Parse(nil, new(string))).To(Succeed())
		})
		It("Should fail when a required string receives nil", func() {
			Expect(
				zyn.String().Parse(nil, new(string)),
			).To(MatchError(validate.ErrRequired))
		})
		It("Should succeed when an optional UUID string receives nil", func() {
			Expect(
				zyn.String().UUID().Optional().Parse(nil, new(uuid.UUID)),
			).To(Succeed())
		})
		It("Should fail when a required UUID string receives nil", func() {
			Expect(
				zyn.String().UUID().Parse(nil, new(uuid.UUID)),
			).To(MatchError(validate.ErrRequired))
		})
	})

	Describe("Invalid Inputs", func() {
		Specify("Non-string destination", func() {
			var dest chan struct{}
			Expect(
				zyn.String().Parse("hello", &dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("Numeric destination", func() {
			var dest int
			Expect(
				zyn.String().Parse("hello", &dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("Float destination", func() {
			var dest float64
			Expect(
				zyn.String().Parse("hello", &dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("Bool destination", func() {
			var dest bool
			Expect(
				zyn.String().Parse("hello", &dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("Slice destination", func() {
			var dest []string
			Expect(
				zyn.String().Parse("hello", &dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("Map destination", func() {
			var dest map[string]any
			Expect(
				zyn.String().Parse("hello", &dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("Struct destination", func() {
			var dest struct{ Name string }
			Expect(
				zyn.String().Parse("hello", &dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("UUID destination", func() {
			var dest uuid.UUID
			Expect(
				zyn.String().Parse("123e4567-e89b-12d3-a456-426614174000", &dest),
			).To(Succeed())
			Expect(dest.String()).To(Equal("123e4567-e89b-12d3-a456-426614174000"))
		})

		Specify("UUID data into a UUID destination", func() {
			id := uuid.New()
			var dest uuid.UUID
			Expect(zyn.String().Parse(id, &dest)).To(Succeed())
			Expect(dest).To(Equal(id))
		})

		Specify("UUID data into a string destination", func() {
			id := uuid.New()
			var dest string
			Expect(zyn.String().Parse(id, &dest)).To(Succeed())
			Expect(dest).To(Equal(id.String()))
		})

		Specify("invalid string into a UUID destination", func() {
			var dest uuid.UUID
			Expect(zyn.String().Parse("hello", &dest)).
				To(MatchError(validate.ErrValidation))
		})

		Specify("nil pointer", func() {
			var dest *string
			Expect(
				zyn.String().Parse("hello", dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("non-pointer destination", func() {
			var dest string
			Expect(
				zyn.String().Parse("hello", dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("nil interface", func() {
			var dest any
			Expect(
				zyn.String().Parse("hello", dest),
			).To(MatchError(zyn.ErrInvalidDestinationType))
		})

		Specify("invalid type", func() {
			var dest string
			Expect(
				zyn.String().Parse(struct{}{}, &dest),
			).To(MatchError(ContainSubstring("expected string or convertible to string")))
		})
	})

	Describe("Optional Fields", func() {
		Specify("optional field with nil value", func() {
			var dest *string
			Expect(zyn.String().Optional().Parse(nil, &dest)).To(Succeed())
			Expect(dest).To(BeNil())
		})

		Specify("required field with nil value", func() {
			var dest string
			Expect(zyn.String().Parse(nil, &dest)).To(MatchError(validate.ErrRequired))
		})

		Specify("optional field with value", func() {
			var dest *string
			Expect(zyn.String().Optional().Parse("hello", &dest)).To(Succeed())
			Expect(*dest).To(Equal("hello"))
		})

		Specify("optional field with custom type", func() {
			type MyString string
			var dest *MyString
			Expect(zyn.String().Optional().Parse("hello", &dest)).To(Succeed())
			Expect(*dest).To(Equal(MyString("hello")))
		})
	})

	Describe("Dump", func() {
		Describe("Basic DataTypes", func() {
			Specify("string value", func() {
				result := MustSucceed(zyn.String().Dump("hello"))
				Expect(result).To(Equal("hello"))
			})

			Specify("empty string", func() {
				result := MustSucceed(zyn.String().Dump(""))
				Expect(result).To(Equal(""))
			})

			Specify("numeric value", func() {
				result := MustSucceed(zyn.String().Dump(42))
				Expect(result).To(Equal("42"))
			})

			Specify("float value", func() {
				result := MustSucceed(zyn.String().Dump(42.5))
				Expect(result).To(Equal("42.5"))
			})

			Specify("float32 value at its own precision", func() {
				result := MustSucceed(zyn.String().Dump(float32(0.1)))
				Expect(result).To(Equal("0.1"))
			})

			Specify("float value in exponent notation", func() {
				result := MustSucceed(zyn.String().Dump(1e21))
				Expect(result).To(Equal("1e+21"))
			})

			Specify("NaN value", func() {
				result := MustSucceed(zyn.String().Dump(math.NaN()))
				Expect(result).To(Equal("NaN"))
			})

			Specify("boolean value", func() {
				result := MustSucceed(zyn.String().Dump(true))
				Expect(result).To(Equal("true"))
			})
		})

		Describe("Custom DataTypes", func() {
			type MyString string
			type MyInt int
			type MyFloat float64
			type MyBool bool

			Specify("custom string type", func() {
				result := MustSucceed(zyn.String().Dump(MyString("hello")))
				Expect(result).To(Equal("hello"))
			})

			Specify("custom int type", func() {
				result := MustSucceed(zyn.String().Dump(MyInt(42)))
				Expect(result).To(Equal("42"))
			})

			Specify("custom float type", func() {
				result := MustSucceed(zyn.String().Dump(MyFloat(42.5)))
				Expect(result).To(Equal("42.5"))
			})

			Specify("custom bool type", func() {
				result := MustSucceed(zyn.String().Dump(MyBool(true)))
				Expect(result).To(Equal("true"))
			})

			Specify("text marshaler", func() {
				result := MustSucceed(zyn.String().Dump(textMarshaler{text: "hi"}))
				Expect(result).To(Equal("hi"))
			})

			Specify("text marshaler pointer", func() {
				result := MustSucceed(zyn.String().Dump(&textMarshaler{text: "hi"}))
				Expect(result).To(Equal("hi"))
			})

			Specify("text marshaler error", func() {
				err := errors.New("cannot marshal")
				Expect(zyn.String().Dump(textMarshaler{err: err})).Error().
					To(MatchError(err))
			})
		})

		Describe("Invalid Inputs", func() {
			Specify("nil value", func() {
				Expect(
					zyn.String().Dump(nil),
				).Error().
					To(MatchError(validate.ErrRequired))
			})

			Specify("nil pointer", func() {
				var s *string
				Expect(
					zyn.String().Dump(s),
				).Error().
					To(MatchError(validate.ErrRequired))
			})

			Specify("optional nil value", func() {
				result := MustSucceed(zyn.String().Optional().Dump(nil))
				Expect(result).To(BeNil())
			})

			Specify("optional nil pointer", func() {
				var s *string
				result := MustSucceed(zyn.String().Optional().Dump(s))
				Expect(result).To(BeNil())
			})

			Specify("complex type", func() {
				type Complex struct{}
				Expect(
					zyn.String().Dump(Complex{}),
				).Error().
					To(MatchError(ContainSubstring("expected string or convertible to string")))
			})
		})
	})

	Describe("UUID", func() {
		Describe("Parse", func() {
			Specify("valid string UUID", func() {
				var dest string
				Expect(
					zyn.String().
						UUID().
						Parse("123e4567-e89b-12d3-a456-426614174000", &dest),
				).To(Succeed())
				Expect(dest).To(Equal("123e4567-e89b-12d3-a456-426614174000"))
			})

			Specify("valid UUID type", func() {
				u := uuid.New()
				var dest string
				Expect(zyn.String().UUID().Parse(u, &dest)).To(Succeed())
				Expect(dest).To(Equal(u.String()))
			})

			Specify("interface destination", func() {
				var dest any
				Expect(
					zyn.String().
						UUID().
						Parse("123e4567-e89b-12d3-a456-426614174000", &dest),
				).To(Succeed())
				Expect(dest).To(Equal(
					uuid.MustParse("123e4567-e89b-12d3-a456-426614174000"),
				))
			})

			Specify("invalid string UUID", func() {
				var dest string
				Expect(
					zyn.String().UUID().Parse("not-a-uuid", &dest),
				).To(MatchError(ContainSubstring("must be a valid UUID string")))
			})

			Specify("invalid type", func() {
				var dest string
				Expect(zyn.String().UUID().Parse(42, &dest)).To(MatchError(
					ContainSubstring("expected UUID or string but received int"),
				))
			})

			Specify("nil value", func() {
				var dest string
				Expect(
					zyn.String().UUID().Parse(nil, &dest),
				).To(MatchError(validate.ErrRequired))
			})

			Specify("optional nil value", func() {
				var dest *string
				Expect(zyn.String().UUID().Optional().Parse(nil, &dest)).To(Succeed())
				Expect(dest).To(BeNil())
			})

			Specify("custom UUID type", func() {
				type MyUUID uuid.UUID
				u := uuid.New()
				var dest string
				Expect(
					zyn.String().UUID().Parse(MyUUID(u), &dest),
				).To(MatchError(ContainSubstring("expected UUID or string")))
			})

			Specify("numeric destination", func() {
				var dest int
				Expect(
					zyn.String().
						UUID().
						Parse("123e4567-e89b-12d3-a456-426614174000", &dest),
				).To(MatchError(zyn.ErrInvalidDestinationType))
			})

			Specify("bool destination", func() {
				var dest bool
				Expect(
					zyn.String().
						UUID().
						Parse("123e4567-e89b-12d3-a456-426614174000", &dest),
				).To(MatchError(zyn.ErrInvalidDestinationType))
			})

			Specify("slice destination", func() {
				var dest []string
				Expect(
					zyn.String().
						UUID().
						Parse("123e4567-e89b-12d3-a456-426614174000", &dest),
				).To(MatchError(zyn.ErrInvalidDestinationType))
			})

			Specify("struct destination", func() {
				var dest struct{ ID string }
				Expect(
					zyn.String().
						UUID().
						Parse("123e4567-e89b-12d3-a456-426614174000", &dest),
				).To(MatchError(zyn.ErrInvalidDestinationType))
			})
		})

		Describe("Dump", func() {
			Specify("valid string UUID", func() {
				result := MustSucceed(
					zyn.String().UUID().Dump("123e4567-e89b-12d3-a456-426614174000"),
				)
				Expect(result).To(Equal("123e4567-e89b-12d3-a456-426614174000"))
			})

			Specify("valid UUID type", func() {
				u := uuid.New()
				result := MustSucceed(zyn.String().UUID().Dump(u))
				Expect(result).To(Equal(u.String()))
			})

			Specify("invalid string UUID", func() {
				Expect(
					zyn.String().UUID().Dump("not-a-uuid"),
				).Error().
					To(MatchError(ContainSubstring("must be a valid UUID string")))
			})

			Specify("invalid type", func() {
				Expect(
					zyn.String().UUID().Dump(42),
				).Error().
					To(MatchError(ContainSubstring("expected UUID or string")))
			})

			Specify("nil value", func() {
				Expect(
					zyn.String().UUID().Dump(nil),
				).Error().
					To(MatchError(validate.ErrRequired))
			})

			Specify("optional nil value", func() {
				result := MustSucceed(zyn.String().UUID().Optional().Dump(nil))
				Expect(result).To(BeNil())
			})

			Specify("custom UUID type", func() {
				type MyUUID uuid.UUID
				u := uuid.New()
				Expect(
					zyn.String().UUID().Dump(MyUUID(u)),
				).Error().
					To(MatchError(ContainSubstring("expected UUID or string")))
			})
		})
	})
})
