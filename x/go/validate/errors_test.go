// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package validate_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type fieldError struct{ msg string }

// Error panics on a nil receiver instead of reading through it. On some Windows CPUs,
// the exception frame of a nil dereference overruns the goroutine stack and corrupts
// the heap (golang/go#81238).
func (e *fieldError) Error() string {
	if e == nil {
		panic("nil fieldError")
	}
	return e.msg
}

// hidingError is a wrapper whose message leaves out the message of its cause.
type hidingError struct{ cause error }

func (hidingError) Error() string { return "hidden" }

func (e hidingError) Unwrap() error { return e.cause }

var _ = Describe("Errors", func() {
	Describe("PathedError", func() {
		It("Should add a path to an error", func() {
			base := errors.New("cat")
			Expect(
				validate.PathedError(base, "field"),
			).To(MatchError(ContainSubstring("field: cat")))
		})
		It("Should append nested paths correctly", func() {
			base := errors.New("cat")
			first := validate.PathedError(base, "first")
			Expect(
				validate.PathedError(first, "parent"),
			).To(MatchError(ContainSubstring("parent.first: cat")))
		})
		It("Should keep diagnostics whole under nested paths", func() {
			var diag diagnostics.Diagnostics
			diag.Add(diagnostics.Error(errors.New("undefined symbol: missing"), nil))
			err := validate.PathedError(
				validate.PathedError(&diag, "expression"),
				"calculations",
				"0",
			)
			got := MustBeOK(errors.AsType[*diagnostics.Diagnostics](err))
			Expect(got).To(BeIdenticalTo(&diag))
			pathErr := MustBeOK(errors.AsType[validate.PathError](err))
			Expect(pathErr.Path).To(Equal([]string{"calculations", "0", "expression"}))
		})
		It("Should prefix every member of a joined error independently", func() {
			joined := errors.Join(
				validate.PathedError(errors.New("cat"), "level"),
				validate.PathedError(errors.New("dog"), "notation"),
			)
			parent := validate.PathedError(joined, "title")
			Expect(parent).To(MatchError(ContainSubstring("title.level: cat")))
			Expect(parent).To(MatchError(ContainSubstring("title.notation: dog")))
		})
		It("Should match the error at the path", func() {
			base := errors.Wrap(validate.ErrValidation, "cat")
			pathed := validate.PathedError(
				validate.PathedError(base, "first"),
				"parent",
			)
			Expect(pathed).To(MatchError(validate.ErrValidation))
			Expect(pathed).To(MatchError(base))
		})
		DescribeTable("Segment case",
			func(segment, expected string) {
				pathErr := MustBeOK(errors.AsType[validate.PathError](
					validate.PathedError(errors.New("cat"), segment),
				))
				Expect(pathErr.Path).To(Equal([]string{expected}))
			},
			Entry("digit before a separator", "sync0_cycle", "sync0_cycle"),
			Entry("digit at the end", "y1", "y1"),
			Entry("digit before an upper case letter", "sync0Cycle", "sync0_cycle"),
			Entry("digit before a lower case letter", "2d", "2d"),
			Entry("camel case", "maxRetries", "max_retries"),
			Entry("acronym before a word", "HTTPServer2", "http_server2"),
			Entry("separators at the ends", "_max-retries_", "max_retries"),
		)
		It("Should return nil when the error is nil", func() {
			Expect(validate.PathedError(nil, "field")).To(Succeed())
		})

		Describe("Encoding + Decoding", func() {
			var codec *errors.Codec
			BeforeEach(func() {
				codec = errors.NewCodec(query.ErrorProvider(), validate.ErrorProvider())
			})
			It("Should correctly encode and decode", func() {
				base := errors.New("cat")
				pathed := validate.PathedError(base, "field")
				encoded := codec.Encode(pathed, false)
				Expect(
					codec.Decode(encoded),
				).To(MatchError(ContainSubstring("field: cat")))
			})

			It("Should have the correct encoded representation", func() {
				base := errors.New("cat")
				pathed := validate.PathedError(base, "field")
				encoded := codec.Encode(pathed, false)
				Expect(encoded.Type).To(Equal("sy.validation.path"))
				Expect(
					encoded.Data,
				).To(Equal("{\"error\":{\"type\":\"unknown\",\"data\":\"cat\"},\"path\":[\"field\"]}"))
			})

			It(
				"Should encode a path error around a query error as that error",
				func() {
					base := errors.Wrap(query.ErrNotFound, "cat")
					encoded := codec.Encode(
						validate.PathedError(base, "field"),
						false,
					)
					Expect(encoded.Type).To(Equal("sy.query.not_found"))
					Expect(
						codec.Decode(encoded),
					).To(MatchError(query.ErrNotFound))
				},
			)

			It(
				"Should correctly encode and decode nested paths",
				func() {
					base := errors.New("cat")
					first := validate.PathedError(base, "first")
					parent := validate.PathedError(first, "parent")
					encoded := codec.Encode(parent, false)
					Expect(
						codec.Decode(encoded),
					).To(MatchError(ContainSubstring("parent.first: cat")))
				},
			)
		})
	})

	Describe("Encoding + Decoding", func() {
		var codec *errors.Codec
		BeforeEach(func() {
			codec = errors.NewCodec(query.ErrorProvider(), validate.ErrorProvider())
		})
		It("Should send the message of a wrap", func() {
			err := errors.Wrap(validate.ErrValidation, "channel name already exists")
			encoded := codec.Encode(err, false)
			Expect(encoded).To(Equal(errors.Payload{
				Type: "sy.validation",
				Data: "channel name already exists",
			}))
			Expect(codec.Decode(encoded)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("channel name already exists"),
			))
		})

		It("Should send the formatted message of a wrapf", func() {
			err := errors.Wrapf(validate.ErrValidation, "rate of %d%% is too high", 50)
			encoded := codec.Encode(err, false)
			Expect(encoded.Data).To(Equal("rate of 50% is too high"))
			Expect(codec.Decode(encoded)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("rate of 50% is too high"),
			))
		})

		It("Should send the message of a wrap of a wrap", func() {
			err := errors.Wrap(errors.Wrap(validate.ErrValidation, "inner"), "outer")
			encoded := codec.Encode(err, false)
			Expect(encoded.Data).To(Equal("outer: inner"))
			Expect(codec.Decode(encoded)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("outer: inner"),
			))
		})

		DescribeTable(
			"Should keep the message of a derived sentinel",
			func(err error, msg string) {
				encoded := codec.Encode(err, false)
				Expect(encoded.Data).To(Equal(msg))
				Expect(codec.Decode(encoded)).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(msg),
				))
			},
			Entry(
				"required",
				errors.Wrap(validate.ErrRequired, "name"),
				"name: required",
			),
			Entry(
				"conversion",
				errors.Wrap(validate.ErrConversion, "rate"),
				"rate: conversion error",
			),
			Entry(
				"invalid type",
				validate.NewInvalidTypeError("int", "string"),
				"expected int but received string: invalid type",
			),
		)

		It("Should send the message of a path error", func() {
			err := validate.PathedError(validate.ErrRequired, "name")
			encoded := codec.Encode(err, false)
			Expect(encoded).To(Equal(errors.Payload{
				Type: "sy.validation.path",
				Data: `{"error":{"type":"sy.validation","data":"required"},` +
					`"path":["name"]}`,
			}))
			Expect(codec.Decode(encoded)).To(SatisfyAll(
				BeAssignableToTypeOf(validate.PathError{}),
				MatchError("name: required"),
			))
		})

		It("Should send the text before a path error", func() {
			err := errors.Wrap(errors.Wrap(
				validate.PathedError(validate.ErrRequired, "name"), "events.json",
			), "stand 3")
			encoded := codec.Encode(err, false)
			Expect(encoded).To(Equal(errors.Payload{
				Type: "sy.validation.path",
				Data: `{"error":{"type":"sy.validation","data":"required"},` +
					`"path":["name"],"prefix":"stand 3: events.json"}`,
			}))
			decoded := codec.Decode(encoded)
			Expect(decoded).To(MatchError("stand 3: events.json: name: required"))
			Expect(MustBeOK(errors.AsType[validate.PathError](decoded)).Path).
				To(Equal([]string{"name"}))
			Expect(codec.Encode(decoded, false)).To(Equal(encoded))
		})

		It("Should send each error of a join with a path error", func() {
			plain := func(msg string) error {
				return errors.Wrap(validate.ErrValidation, msg)
			}
			err := errors.Join(
				plain("first"),
				errors.Wrap(validate.PathedError(plain("taken"), "name"), "a.json"),
				errors.Wrap(validate.PathedError(plain("bad"), "rate"), "b.json"),
				plain("last"),
			)
			encoded := codec.Encode(err, false)
			Expect(encoded).To(Equal(errors.Payload{
				Type: "sy.validation.path",
				Data: `{"error":{"type":"sy.validation","data":"taken"},` +
					`"path":["name"],"prefix":"a.json","others":[` +
					`{"type":"sy.validation","data":"first"},` +
					`{"type":"sy.validation.path","data":"{\"error\":` +
					`{\"type\":\"sy.validation\",\"data\":\"bad\"},` +
					`\"path\":[\"rate\"],\"prefix\":\"b.json\"}"},` +
					`{"type":"sy.validation","data":"last"}]}`,
			}))
			decoded := codec.Decode(encoded)
			Expect(decoded).To(MatchError(
				"a.json: name: taken\nfirst\nb.json: rate: bad\nlast",
			))
			Expect(errors.UnwrapMulti(decoded)).To(HaveLen(4))
			Expect(codec.Encode(decoded, false)).To(Equal(encoded))
		})

		It("Should send the text before a join inside another one", func() {
			required := func(path string) error {
				return validate.PathedError(validate.ErrRequired, path)
			}
			err := errors.Join(
				errors.Wrap(errors.Join(required("a"), required("b")), "x.json"),
				required("c"),
			)
			Expect(codec.Decode(codec.Encode(err, false))).To(MatchError(
				"x.json: a: required\nb: required\nc: required",
			))
		})

		It("Should not send the text that a wrapper of a join rewrites", func() {
			err := hidingError{errors.Join(
				validate.PathedError(validate.ErrRequired, "name"),
				errors.Wrap(validate.ErrValidation, "key 12"),
			)}
			Expect(codec.Decode(codec.Encode(err, false))).
				To(MatchError("name: required"))
		})

		It("Should send the message of each joined error", func() {
			err := errors.Join(
				errors.Wrap(validate.ErrValidation, "first"),
				errors.Wrap(validate.ErrValidation, "second"),
			)
			encoded := codec.Encode(err, false)
			Expect(encoded.Data).To(Equal("first\nsecond"))
			Expect(codec.Decode(encoded)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("first\nsecond"),
			))
		})

		It("Should send a join with a typed nil member", func() {
			err := errors.Join(
				(*fieldError)(nil),
				errors.Wrap(validate.ErrValidation, "second"),
			)
			Expect(codec.Encode(err, false)).To(Equal(errors.Payload{
				Type: "sy.validation",
				Data: "<nil>\nsecond",
			}))
		})

		It("Should send the message of the bare sentinel", func() {
			encoded := codec.Encode(validate.ErrValidation, false)
			Expect(encoded.Data).To(Equal("validation error"))
			Expect(codec.Decode(encoded)).To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError("validation error"),
			))
		})
	})

	Describe("Replace", func() {
		errTarget := errors.New("key 12")
		named := func(err error) (error, bool) {
			if errors.Is(err, errTarget) {
				return errors.Wrap(validate.ErrValidation, "stand_3"), true
			}
			return nil, false
		}
		DescribeTable("Should keep what is around a replaced error",
			func(err error, msg string) {
				replaced := validate.Replace(err, named)
				Expect(errors.MessageWithout(replaced, validate.ErrValidation)).
					To(Equal(msg))
				Expect(replaced).To(MatchError(validate.ErrValidation))
				Expect(replaced).ToNot(MatchError(errTarget))
			},
			Entry("alone", errTarget, "stand_3"),
			Entry("under text", errors.Wrap(errTarget, "a.json"), "a.json: stand_3"),
			Entry(
				"under text and a path",
				errors.Wrap(validate.PathedError(
					errors.Wrap(errTarget, "tab"), "panel", "0",
				), "a.json"),
				"a.json: panel.0: tab: stand_3",
			),
			Entry(
				"in a join",
				errors.Wrap(errors.Join(
					errors.New("first"),
					validate.PathedError(errTarget, "name"),
					errTarget,
				), "a.json"),
				"a.json: first\nname: stand_3\nstand_3",
			),
			Entry(
				"under a wrapper that hides it",
				errors.Wrap(hidingError{errTarget}, "a.json"),
				"a.json: stand_3",
			),
		)

		It("Should keep the type of a path error", func() {
			err := validate.Replace(validate.PathedError(errTarget, "name"), named)
			Expect(err).To(BeAssignableToTypeOf(validate.PathError{}))
		})

		It("Should return an error with nothing to replace as it is", func() {
			err := errors.Join(
				errors.Wrap(validate.ErrRequired, "a.json"),
				validate.PathedError(validate.ErrRequired, "name"),
			)
			Expect(validate.Replace(err, named)).To(BeIdenticalTo(err))
			Expect(validate.Replace(nil, named)).To(Succeed())
		})
	})

	Describe("InvalidTypeError", func() {
		It("Should format the error message correctly", func() {
			err := validate.NewInvalidTypeError("cat", "dog")
			Expect(err).To(MatchError(validate.ErrInvalidType))
			Expect(
				err,
			).To(MatchError(ContainSubstring("expected cat but received dog")))
		})
	})
})
