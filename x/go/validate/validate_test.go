// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package validate_test

import (
	"encoding/base64"
	"fmt"
	"math"
	"runtime"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

type testZeroable struct {
	value int
}

func (t testZeroable) IsZero() bool { return t.value == 0 }

var errHeld = errors.New("held")

// heldError is a cause that wraps a sentinel, as a clash of a unique index does.
type heldError struct{ entry int }

func (e heldError) Error() string { return fmt.Sprintf("held by entry %d", e.entry) }

func (heldError) Unwrap() error { return errHeld }

var _ = Describe("Validate", func() {
	var v *validate.Validator

	BeforeEach(func() {
		v = validate.New()
	})

	Describe("Exec", func() {
		It("Should accumulate no error for a passing check", func() {
			v.Exec(func() error { return nil })
			Expect(v.Error()).To(Succeed())
		})

		It("Should return a sole failure unchanged", func() {
			err := errors.New("failure")
			v.Exec(func() error { return err })
			v.Exec(func() error { return nil })
			Expect(v.Error()).To(BeIdenticalTo(err))
		})

		It("Should flatten joined failures", func() {
			v.Exec(func() error {
				return errors.Join(errors.New("first"), errors.New("second"))
			})
			v.Exec(func() error { return errors.New("third") })
			Expect(errors.UnwrapMulti(v.Error())).To(HaveLen(3))
			Expect(v.Error()).To(MatchError("first\nsecond\nthird"))
		})

		It("Should allocate in linear proportion to the number of failures", func() {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			for range 20000 {
				v.Exec(func() error { return validate.ErrRequired })
			}
			runtime.ReadMemStats(&after)
			Expect(after.TotalAlloc - before.TotalAlloc).To(
				BeNumerically("<", 256<<20),
			)
			Expect(errors.UnwrapMulti(v.Error())).To(HaveLen(20000))
		})
	})

	Describe("Ternary", func() {
		It("Should accumulate the error if the condition is met", func() {
			v.Ternary("field", true, "error message")
			Expect(v.Error()).To(MatchError(ContainSubstring("field: error message")))
		})

		It("Should not accumulate the error if the condition is not met", func() {
			v.Ternary("field", false, "error message")
			Expect(v.Error()).To(Succeed())
		})

		It("Should keep one error when later checks pass", func() {
			v.Ternary("field", true, "error message")
			for range 64 {
				v.Ternary("other", false, "other message")
			}
			Expect(errors.UnwrapMulti(v.Error())).To(BeNil())
			Expect(v.Error()).To(MatchError("field: error message"))
		})

		It("Should keep every failure flat when later checks pass", func() {
			v.Ternary("first", true, "first message")
			v.Ternary("second", true, "second message")
			for range 64 {
				v.Ternary("other", false, "other message")
			}
			Expect(errors.UnwrapMulti(v.Error())).To(HaveLen(2))
			Expect(v.Error()).To(MatchError(ContainSubstring("second: second message")))
		})

		It("Should return true if an error was accumulated", func() {
			result := v.Ternary("field", true, "error message")
			Expect(result).To(BeTrue())
		})
	})

	Describe("Ternaryf", func() {
		It("Should format the error message correctly", func() {
			v.Ternaryf("field", true, "error %d", 42)
			Expect(v.Error()).To(MatchError(ContainSubstring("error 42")))
		})

		It("Should include the field name in the error", func() {
			v.Ternaryf("myField", true, "invalid value")
			Expect(v.Error()).To(MatchError(ContainSubstring("my_field")))
		})
	})

	Describe("Failing checks", func() {
		It("Should keep the Ternary message and path", func() {
			v.Ternary("parent.childField", true, "100% wrong")
			Expect(v.Error()).To(MatchError("parent.child_field: 100% wrong"))
			pathErr := MustBeOK(errors.AsType[validate.PathError](v.Error()))
			Expect(pathErr.Path).To(Equal([]string{"parent", "child_field"}))
		})

		It("Should keep the Ternaryf message and path", func() {
			v.Ternaryf("parent.childField", true, "invalid value: %v", 12)
			Expect(v.Error()).To(MatchError("parent.child_field: invalid value: 12"))
			pathErr := MustBeOK(errors.AsType[validate.PathError](v.Error()))
			Expect(pathErr.Path).To(Equal([]string{"parent", "child_field"}))
		})

		It("Should mark the Ternary error as a validation error", func() {
			v.Ternary("field", true, "wrong")
			Expect(v.Error()).To(MatchError(validate.ErrValidation))
			Expect(errors.CheapIs(v.Error(), validate.ErrValidation)).To(BeTrue())
		})

		It("Should mark the Errorf error as a validation error", func() {
			err := validate.Errorf("wrong: %d", 1)
			Expect(err).To(MatchError("wrong: 1"))
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(errors.CheapIs(err, validate.ErrValidation)).To(BeTrue())
		})

		It("Should let errors.As and not errors.Is reach the cause of WithCause",
			func() {
				cause := heldError{entry: 7}
				err := validate.WithCause(cause, "name %q taken", "pt")
				Expect(err).To(MatchError(`name "pt" taken`))
				Expect(err).To(MatchError(validate.ErrValidation))
				Expect(err).ToNot(MatchError(errHeld))
				pathed := validate.PathedError(err, "0", "name")
				Expect(MustBeOK(errors.AsType[heldError](pathed))).To(Equal(cause))
				Expect(pathed).To(MatchError(validate.ErrValidation))
				Expect(pathed).ToNot(MatchError(errHeld))
			})

		It("Should mark the Ternaryf error as a validation error", func() {
			v.Ternaryf("field", true, "wrong: %d", 1)
			Expect(v.Error()).To(MatchError(validate.ErrValidation))
			Expect(errors.CheapIs(v.Error(), validate.ErrValidation)).To(BeTrue())
		})

		DescribeTable("Should decode a failure with its exact text", func(err error) {
			codec := errors.NewCodec(validate.ErrorProvider())
			decoded := codec.Decode(codec.Encode(err, false))
			Expect(decoded).To(MatchError(validate.ErrValidation))
			Expect(decoded.Error()).To(Equal(err.Error()))
		},
			Entry("a Ternary failure", func() error {
				v := validate.New()
				v.Ternary("field", true, "100% wrong")
				return v.Error()
			}()),
			Entry("a TernaryLinked failure", func() error {
				v := validate.New()
				v.TernaryLinked("field", true, "100% wrong", "other")
				return v.Error()
			}()),
			Entry("an Errorf failure", validate.Errorf("%d%% wrong", 100)),
		)

		Describe("TernaryLinked", func() {
			It("Should name the linked fields in the error, under any path", func() {
				Expect(v.TernaryLinked("field", true, "wrong", "a", "b")).To(BeTrue())
				Expect(v.Error()).To(MatchError("field: wrong"))
				pathed := validate.PathedError(v.Error(), "parent")
				Expect(validate.LinkedFields(pathed)).To(Equal([]string{"a", "b"}))
			})

			It("Should add no error when the condition is false", func() {
				Expect(v.TernaryLinked("field", false, "wrong", "a")).To(BeFalse())
				Expect(v.Error()).To(Succeed())
			})
		})

		It("Should name no linked field in another failure", func() {
			v.Ternary("field", true, "wrong")
			Expect(validate.LinkedFields(v.Error())).To(BeEmpty())
		})

		It("Should keep an earlier failure through a passing check", func() {
			v.Ternary("first", true, "failed")
			Expect(v.Ternary("second", false, "passed")).To(BeTrue())
			Expect(v.Ternaryf("third", false, "passed: %d", 1)).To(BeTrue())
			Expect(v.Error()).To(MatchError("first: failed"))
		})
	})

	Describe("Validation Helpers", func() {
		Describe("NotNil", func() {
			It("Should validate non-nil values", func() {
				value := "not nil"
				Expect(v.NotNil("field", &value)).To(BeFalse())
				Expect(v.Error()).To(Succeed())
			})
			var p *any
			var f func()
			var m map[any]any
			var s []any
			var c chan any
			var i any
			DescribeTable("Should catch nil values", func(value any) {
				Expect(v.NotNil("field", value)).To(BeTrue())
				Expect(v.Error()).To(MatchError(ContainSubstring("must be non-nil")))
			},
				Entry("pointers", p),
				Entry("functions", f),
				Entry("maps", m),
				Entry("slices", s),
				Entry("channels", c),
				Entry("interfaces", i),
			)
		})

		Describe("Numeric Validations", func() {
			Describe("Positive", func() {
				It("Should validate positive numbers", func() {
					Expect(v.Positive("field", 42)).To(BeFalse())
					Expect(v.Error()).To(Succeed())
				})

				It("Should catch non-positive numbers", func() {
					Expect(v.Positive("field", 0)).To(BeTrue())
					Expect(
						v.Error(),
					).To(MatchError(ContainSubstring("field: must be positive")))
				})
			})

			Describe("Filtering", func() {
				It("Should validate numbers greater than threshold", func() {
					Expect(v.GreaterThan("field", 10, 5)).To(BeFalse())
					Expect(v.Error()).To(Succeed())
				})

				It("Should catch numbers less than or equal to threshold", func() {
					Expect(v.GreaterThan("field", 5, 5)).To(BeTrue())
					Expect(
						v.Error(),
					).To(MatchError(ContainSubstring("field: must be greater than 5")))
				})
			})

			Describe("InBounds", func() {
				It("Should validate values within bounds", func() {
					Expect(v.InBounds("field", 5, 1, 10)).To(BeFalse())
					Expect(v.Error()).To(Succeed())
				})

				It("Should accept values at lower bound (inclusive)", func() {
					Expect(v.InBounds("field", 1, 1, 10)).To(BeFalse())
					Expect(v.Error()).To(Succeed())
				})

				It("Should reject values at upper bound (exclusive)", func() {
					Expect(v.InBounds("field", 10, 1, 10)).To(BeTrue())
					Expect(v.Error()).To(MatchError(
						ContainSubstring("field: must be in bounds [1, 10)"),
					))
				})

				It("Should reject values below lower bound", func() {
					Expect(v.InBounds("field", 0, 1, 10)).To(BeTrue())
					Expect(v.Error()).To(MatchError(
						ContainSubstring("field: must be in bounds [1, 10)"),
					))
				})

				It("Should reject values above upper bound", func() {
					Expect(v.InBounds("field", 11, 1, 10)).To(BeTrue())
					Expect(v.Error()).To(MatchError(
						ContainSubstring("field: must be in bounds [1, 10)"),
					))
				})

				It("Should work with float values", func() {
					Expect(v.InBounds("field", 5.5, 1.0, 10.0)).To(BeFalse())
					Expect(v.Error()).To(Succeed())
				})

				It("Should include bounds in error message", func() {
					v.InBounds("field", 0, 1, 10)
					Expect(v.Error()).To(MatchError(ContainSubstring("[1, 10)")))
				})
			})
		})

		Describe("Non-finite values", func() {
			positive := func(value float64) bool { return v.Positive("field", value) }
			inBounds := func(value float64) bool {
				return v.InBounds("field", value, math.Inf(-1), math.Inf(1))
			}
			greaterThan := func(value float64) bool {
				return v.GreaterThan("field", value, math.Inf(-1))
			}
			greaterThanEq := func(value float64) bool {
				return v.GreaterThanEq("field", value, math.Inf(-1))
			}
			lessThanEq := func(value float64) bool {
				return v.LessThanEq("field", value, math.Inf(1))
			}
			finite := func(value float64) bool { return v.Finite("field", value) }
			DescribeTable("Should reject non-finite values in every numeric comparison",
				func(check func(value float64) bool, value float64) {
					Expect(check(value)).To(BeTrue())
					Expect(v.Error()).To(MatchError(ContainSubstring("field: must")))
				},
				Entry("Positive with NaN", positive, math.NaN()),
				Entry("Positive with +Inf", positive, math.Inf(1)),
				Entry("Positive with -Inf", positive, math.Inf(-1)),
				Entry("InBounds with NaN", inBounds, math.NaN()),
				Entry("InBounds with +Inf", inBounds, math.Inf(1)),
				Entry("InBounds with -Inf", inBounds, math.Inf(-1)),
				Entry("GreaterThan with NaN", greaterThan, math.NaN()),
				Entry("GreaterThan with +Inf", greaterThan, math.Inf(1)),
				Entry("GreaterThan with -Inf", greaterThan, math.Inf(-1)),
				Entry("GreaterThanEq with NaN", greaterThanEq, math.NaN()),
				Entry("GreaterThanEq with +Inf", greaterThanEq, math.Inf(1)),
				Entry("GreaterThanEq with -Inf", greaterThanEq, math.Inf(-1)),
				Entry("LessThanEq with NaN", lessThanEq, math.NaN()),
				Entry("LessThanEq with +Inf", lessThanEq, math.Inf(1)),
				Entry("LessThanEq with -Inf", lessThanEq, math.Inf(-1)),
				Entry("Finite with NaN", finite, math.NaN()),
				Entry("Finite with +Inf", finite, math.Inf(1)),
				Entry("Finite with -Inf", finite, math.Inf(-1)),
			)

			It("Should accept a finite value in Finite", func() {
				Expect(v.Finite("field", -1.5)).To(BeFalse())
				Expect(v.Error()).To(Succeed())
			})

			It("Should accept the integer extremes", func() {
				Expect(v.GreaterThanEq("field", int64(math.MaxInt64), 0)).To(BeFalse())
				Expect(v.LessThanEq("field", uint64(math.MaxUint64), math.MaxUint64)).
					To(BeFalse())
				Expect(v.Error()).To(Succeed())
			})
		})

		Describe("Collection Validations", func() {
			Describe("NotEmptySlice", func() {
				It("Should validate non-empty slices", func() {
					slice := []int{1, 2, 3}
					Expect(v.NotEmptySlice("field", slice)).To(BeFalse())
					Expect(v.Error()).To(Succeed())
				})

				It("Should catch empty slices", func() {
					slice := []int{}
					Expect(v.NotEmptySlice("field", slice)).To(BeTrue())
					Expect(
						v.Error(),
					).To(MatchError(ContainSubstring("field: must be non-empty")))
				})
			})

			Describe("NotEmptyString", func() {
				It("Should validate non-empty strings", func() {
					Expect(v.NotEmptyString("field", "hello")).To(BeFalse())
					Expect(v.Error()).To(Succeed())
				})

				It("Should catch empty strings", func() {
					Expect(v.NotEmptyString("field", "")).To(BeTrue())
					Expect(
						v.Error(),
					).To(MatchError(ContainSubstring("field: required")))
				})
			})

			Describe("MinLength", func() {
				DescribeTable("Should count Unicode code points", func(value string) {
					Expect(v.MinLength("field", value, 4)).To(BeFalse())
					Expect(v.Error()).To(Succeed())
				},
					Entry("ASCII letters", "abcd"),
					Entry("accented letters", "éééé"),
					Entry("emoji", "😀😀😀😀"),
				)

				DescribeTable("Should catch short strings", func(value string) {
					Expect(v.MinLength("field", value, 4)).To(BeTrue())
					Expect(v.Error()).To(MatchError(ContainSubstring(
						"field: must be at least 4 characters long",
					)))
				},
					Entry("ASCII letters", "abc"),
					Entry("accented letters", "ééé"),
					Entry("emoji", "😀😀😀"),
				)
			})

			Describe("MaxLength", func() {
				DescribeTable("Should count Unicode code points", func(value string) {
					Expect(v.MaxLength("field", value, 4)).To(BeFalse())
					Expect(v.Error()).To(Succeed())
				},
					Entry("ASCII letters", "abcd"),
					Entry("accented letters", "éééé"),
					Entry("emoji", "😀😀😀😀"),
				)

				It("Should allocate nothing for a value within the cap", func() {
					Expect(testing.AllocsPerRun(100, func() {
						v.MaxLength("field", "abcd", 1024)
					})).To(BeZero())
				})

				DescribeTable("Should catch long strings", func(value string) {
					Expect(v.MaxLength("field", value, 4)).To(BeTrue())
					Expect(v.Error()).To(MatchError(ContainSubstring(
						"field: must be at most 4 characters long",
					)))
				},
					Entry("ASCII letters", "abcde"),
					Entry("accented letters", "ééééé"),
					Entry("emoji", "😀😀😀😀😀"),
					Entry("a family emoji, which is five code points", "👨‍👩‍👧"),
				)
			})

			// Each text decodes to fewer bytes than it has characters, so a bound that
			// counted the text would give the wrong result.
			DescribeTable(
				"MinBytes should count decoded bytes",
				func(text string, short bool) {
					value := MustSucceed(base64.StdEncoding.DecodeString(text))
					Expect(v.MinBytes("field", value, 3)).To(Equal(short))
					if short {
						Expect(v.Error()).To(MatchError(ContainSubstring(
							"field: must be at least 3 bytes long",
						)))
					} else {
						Expect(v.Error()).To(Succeed())
					}
				},
				Entry("2 bytes in 4 characters", "AQI=", true),
				Entry("3 bytes in 4 characters", "AQID", false),
			)

			DescribeTable(
				"MaxBytes should count UTF-8 bytes",
				func(value string, long bool) {
					Expect(v.MaxBytes("field", value, 4)).To(Equal(long))
					if long {
						Expect(v.Error()).To(MatchError(ContainSubstring(
							"field: must be at most 4 bytes long",
						)))
					} else {
						Expect(v.Error()).To(Succeed())
					}
				},
				Entry("4 ASCII bytes", "abcd", false),
				Entry("5 ASCII bytes", "abcde", true),
				Entry("two accented letters in 4 bytes", "éé", false),
				Entry("one emoji in 4 bytes", "😀", false),
				Entry("three accented letters in 6 bytes", "ééé", true),
			)
		})

		Describe("MultipleOf", func() {
			DescribeTable("Should check an integer step", func(value int64, off bool) {
				Expect(v.MultipleOf("keep_alive", value, 5)).To(Equal(off))
				if off {
					Expect(v.Error()).To(MatchError(ContainSubstring(
						"keep_alive: must be a multiple of 5",
					)))
				} else {
					Expect(v.Error()).To(Succeed())
				}
			},
				Entry("zero", int64(0), false),
				Entry("a multiple", int64(15), false),
				Entry("a negative multiple", int64(-10), false),
				Entry("not a multiple", int64(7), true),
			)

			It("Should name a TimeSpan step by its duration", func() {
				Expect(v.MultipleOf(
					"keep_alive",
					1500*telem.Millisecond,
					telem.Second,
				)).To(BeTrue())
				Expect(v.Error()).To(MatchError(ContainSubstring(
					"keep_alive: must be a multiple of 1s",
				)))
			})
		})

		Describe("Unique", func() {
			var keys []string
			BeforeEach(func() {
				keys = []string{"a", "b", "a", "c", "b"}
			})
			keyOf := func(i int) any { return keys[i] }

			It("Should accept items with distinct keys", func() {
				Expect(v.Unique("reads", "channel", 3, func(i int) any { return i })).
					To(BeFalse())
				Expect(v.Error()).To(Succeed())
			})

			It("Should flag each item whose key an earlier item holds", func() {
				Expect(v.Unique("reads", "channel", len(keys), keyOf)).To(BeTrue())
				Expect(v.Error()).To(SatisfyAll(
					MatchError(ContainSubstring("reads.2.channel: must be unique")),
					MatchError(ContainSubstring("reads.4.channel: must be unique")),
					Not(MatchError(ContainSubstring("reads.0.channel"))),
					Not(MatchError(ContainSubstring("reads.1.channel"))),
				))
			})
		})

		Describe("MinItems", func() {
			It("Should accept a slice with enough items", func() {
				Expect(v.MinItems("points", []int{1, 2}, 2)).To(BeFalse())
				Expect(v.Error()).To(Succeed())
			})

			It("Should refuse a slice with too few items", func() {
				Expect(v.MinItems("points", []int{1}, 2)).To(BeTrue())
				Expect(v.Error()).To(MatchError(
					ContainSubstring("points: must hold at least 2 items"),
				))
			})
		})

		Describe("Increasing", func() {
			var values []float64
			BeforeEach(func() {
				values = []float64{1, 2, 2, 3, 1}
			})
			increases := func(i int) bool { return values[i-1] < values[i] }

			It("Should accept strictly increasing items", func() {
				Expect(v.Increasing("points", "x", 2, increases)).To(BeFalse())
				Expect(v.Error()).To(Succeed())
			})

			It(
				"Should flag each item that does not increase on the one before",
				func() {
					Expect(
						v.Increasing("points", "x", len(values), increases),
					).To(BeTrue())
					Expect(v.Error()).To(SatisfyAll(
						MatchError(ContainSubstring(
							"points.2.x: must be greater than the item before it",
						)),
						MatchError(ContainSubstring("points.4.x")),
						Not(MatchError(ContainSubstring("points.1.x"))),
						Not(MatchError(ContainSubstring("points.3.x"))),
					))
				},
			)

			It("Should path an error at the item when the key is empty", func() {
				Expect(v.Increasing("coeffs", "", len(values), increases)).To(BeTrue())
				Expect(v.Error()).To(MatchError(ContainSubstring(
					"coeffs.2: must be greater than the item before it",
				)))
			})
		})

		Describe("MaxSamplesPerRead", func() {
			const msg = "must be at most 100 times the stream rate"
			disabled := []bool{false, true, false}
			enabled := func(i int) bool { return !disabled[i] }

			It("Should accept a read at the limit", func() {
				Expect(
					v.MaxSamplesPerRead("sample_rate", 100, 2, 3, enabled, 100, msg),
				).To(BeFalse())
				Expect(v.Error()).To(Succeed())
			})

			It("Should flag a read over the limit", func() {
				Expect(
					v.MaxSamplesPerRead("sample_rate", 102, 2, 3, enabled, 100, msg),
				).To(BeTrue())
				Expect(
					v.Error(),
				).To(MatchError(ContainSubstring("sample_rate: " + msg)))
			})

			It("Should floor the samples of one item", func() {
				Expect(
					v.MaxSamplesPerRead("sample_rate", 101.9, 2, 3, enabled, 100, msg),
				).To(BeFalse())
			})

			It("Should count every item when counted is nil", func() {
				Expect(
					v.MaxSamplesPerRead("sample_rate", 100, 2, 3, nil, 100, msg),
				).To(BeTrue())
			})

			It("Should count one item when none counts", func() {
				none := func(int) bool { return false }
				Expect(
					v.MaxSamplesPerRead("sample_rate", 200, 2, 3, none, 100, msg),
				).To(BeFalse())
				Expect(
					v.MaxSamplesPerRead("sample_rate", 202, 2, 0, nil, 100, msg),
				).To(BeTrue())
				Expect(
					v.Error(),
				).To(MatchError(ContainSubstring("sample_rate: " + msg)))
			})

			It("Should attach nothing while the stream rate is not positive", func() {
				Expect(
					v.MaxSamplesPerRead("sample_rate", 1e12, 0, 3, nil, 100, msg),
				).To(BeFalse())
				Expect(v.Error()).To(Succeed())
			})
		})

		Describe("NonZero", func() {
			DescribeTable("Should accept a non-zero value", func(check func() bool) {
				Expect(check()).To(BeFalse())
				Expect(v.Error()).To(Succeed())
			},
				Entry("number", func() bool { return v.NonZero("field", 42) }),
				Entry("string", func() bool { return v.NonZero("field", "a") }),
				Entry("UUID", func() bool { return v.NonZero("field", uuid.New()) }),
			)

			DescribeTable("Should catch a zero value", func(check func() bool) {
				Expect(check()).To(BeTrue())
				Expect(
					v.Error(),
				).To(MatchError(ContainSubstring("field: must be non-zero")))
			},
				Entry("number", func() bool { return v.NonZero("field", 0) }),
				Entry("string", func() bool { return v.NonZero("field", "") }),
				Entry("UUID", func() bool { return v.NonZero("field", uuid.Nil()) }),
			)
		})

		Describe("Zeroable", func() {
			It("Should validate non-zero zeroables", func() {
				z := testZeroable{value: 42}
				Expect(v.NonZeroable("field", z)).To(BeFalse())
				Expect(v.Error()).To(Succeed())
			})

			It("Should catch zero zeroables", func() {
				z := testZeroable{value: 0}
				Expect(v.NonZeroable("field", z)).To(BeTrue())
				Expect(
					v.Error(),
				).To(MatchError(ContainSubstring("field: must be non-zero")))
			})
		})
	})
})
