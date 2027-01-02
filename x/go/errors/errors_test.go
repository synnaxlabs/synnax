// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package errors_test

import (
	stderrors "errors"
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/diagnostics"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

type customError struct{ msg string }

// Error panics on a nil receiver instead of reading through it. On some Windows CPUs,
// the exception frame of a nil dereference overruns the goroutine stack and corrupts
// the heap (golang/go#81238).
func (e *customError) Error() string {
	if e == nil {
		panic("nil customError")
	}
	return e.msg
}

type aggregateError struct{ errs []error }

func (e *aggregateError) Error() string { return "aggregate" }

func (e *aggregateError) Unwrap() []error { return e.errs }

type parenError struct{ cause error }

func (e *parenError) Error() string { return "outer (" + e.cause.Error() + ")" }

func (e *parenError) Unwrap() error { return e.cause }

// rewriteError wraps cause under a message of its own, and removes a reference from
// that message itself.
type rewriteError struct {
	cause   error
	msg     string
	without string
}

func (e *rewriteError) Error() string { return e.msg }

func (e *rewriteError) Unwrap() error { return e.cause }

func (e *rewriteError) MessageWithout(error) string { return e.without }

type causeError struct{ cause error }

func (e *causeError) Error() string { return "cause: " + e.cause.Error() }

func (e *causeError) Cause() error { return e.cause }

type panicError struct{}

func (panicError) Error() string { panic("member failed") }

type panicWrapper struct{ cause error }

func (panicWrapper) Error() string { panic("member failed") }

func (e panicWrapper) Unwrap() error { return e.cause }

//go:noinline
func createFirstMember() error { return errors.New("err1") }

//go:noinline
func createSecondMember() error { return errors.New("err2") }

var _ = Describe("ErrUnsupported", func() {
	It("Should be the standard library sentinel", func() {
		Expect(errors.ErrUnsupported).To(MatchError("unsupported operation"))
	})
})

var _ = Describe("Is", func() {
	Describe("ErrUnsupported", func() {
		It("Should be the standard library sentinel", func() {
			Expect(errors.ErrUnsupported).To(BeIdenticalTo(stderrors.ErrUnsupported))
		})
	})

	Describe("Is", func() {
		It("Should work with sub-errors", func() {
			err1 := errors.New("err1")
			errUnderneath := errors.Wrap(err1, "errUnderneath")
			By("Returning true for sub-errors")
			Expect(errors.Is(errUnderneath, err1)).To(BeTrue())
			By("Returning false for same layer errors")
			Expect(errors.Is(errUnderneath, errUnderneath)).To(BeTrue())
			By("Returning false for parent errors")
			Expect(errors.Is(err1, errUnderneath)).To(BeFalse())
			Expect(errors.Is(err1, err1)).To(BeTrue())
		})

		It("Should return false for errors with completely different types", func() {
			err1 := errors.New("err1")
			err2 := errors.New("err2")
			Expect(errors.Is(err1, err2)).To(BeFalse())
		})
	})

	Describe("Wrap", func() {
		var base error
		BeforeEach(func() {
			base = errors.New("base")
		})
		It("Should wrap the given error with a sub message", func() {
			wrapped := errors.Wrap(base, "wrapped")
			Expect(errors.Is(wrapped, base)).To(BeTrue())
			Expect(wrapped).To(MatchError("wrapped: base"))
		})

		Describe("Wrapf", func() {
			It("Should wrap an error with a format", func() {
				wrapped := errors.Wrapf(base, "wrapped %s", "cat")
				Expect(errors.Is(wrapped, base)).To(BeTrue())
				Expect(wrapped).To(MatchError("wrapped cat: base"))
			})
		})

		DescribeTable("Should keep only the cause of Wrapf for any verb",
			func(verb string) {
				wrapped := errors.Wrapf(errors.New("other"), "x: "+verb, base)
				Expect(errors.Is(wrapped, base)).To(BeFalse())
			},
			Entry("%w", "%w"),
			Entry("%v", "%v"),
		)
	})

	DescribeTable("Newf should make only a %w argument the cause",
		func(verb string, matches bool) {
			base := errors.New("base")
			Expect(errors.Is(errors.Newf("x: "+verb, base), base)).To(Equal(matches))
		},
		Entry("%w", "%w", true),
		Entry("%v", "%v", false),
		Entry("%s", "%s", false),
	)

	Describe("Mark", func() {
		var reference error
		BeforeEach(func() {
			reference = errors.New("reference")
		})
		It("Should match the reference and keep the message of the error", func() {
			cause := errors.New("cause")
			marked := errors.Mark(errors.Wrap(cause, "context"), reference)
			Expect(marked).To(MatchError("context: cause"))
			Expect(errors.Is(marked, reference)).To(BeTrue())
			Expect(errors.Is(marked, cause)).To(BeTrue())
		})
		It("Should not match a different reference", func() {
			marked := errors.Mark(errors.New("cause"), reference)
			Expect(errors.Is(marked, errors.New("other"))).To(BeFalse())
		})
		It("Should return nil for a nil error", func() {
			Expect(errors.Mark(nil, reference)).To(Succeed())
		})
	})

	DescribeTable("IsAny", func(err error, errs []error, expected bool) {
		Expect(errors.IsAny(err, errs...)).To(BeEquivalentTo(expected))
	},
		Entry(
			"Should return false if no errors are given",
			errors.Newf("test"),
			[]error{},
			false,
		),
		Entry(
			"Should return false if no errors are the same as the given error",
			errors.Newf("test"),
			[]error{errors.Newf("test1"), errors.Newf("test2")},
			false,
		),
		Entry(
			"Should return true if any of the errors are the same as the given error",
			errors.Newf("test"),
			[]error{errors.Newf("test1"), errors.Newf("test")},
			true,
		),
	)

	Describe("Skip", func() {
		It("Should return nil if the error matches the reference error", func() {
			err := errors.Newf("test")
			Expect(errors.Skip(err, err)).To(Succeed())
		})
		It("Should return nil if the error is nil", func() {
			Expect(errors.Skip(nil, nil)).To(Succeed())
		})
		It(
			"Should return the error if the error does not match the reference error",
			func() {
				e1 := errors.Newf("test1")
				e2 := errors.Newf("test2")
				Expect(errors.Skip(e1, e2)).To(Equal(e1))
			},
		)
	})

	Describe("Combine", func() {
		It("Should return err if otherErr is nil", func() {
			err := errors.New("test")
			Expect(errors.Combine(err, nil)).To(Equal(err))
		})

		It("Should return nil if both errors are nil", func() {
			Expect(errors.Combine(nil, nil)).To(Succeed())
		})

		It("Should return otherErr if err is nil", func() {
			otherErr := errors.New("other")
			Expect(errors.Combine(nil, otherErr)).To(Equal(otherErr))
		})

		It("Should combine both errors when both are non-nil", func() {
			err1 := errors.New("err1")
			err2 := errors.New("err2")
			combined := errors.Combine(err1, err2)
			Expect(errors.Is(combined, err1)).To(BeTrue())
			// Expect this to be attached as a secondary error.
			Expect(errors.Is(combined, err2)).To(BeFalse())
		})
	})

	Describe("Join", func() {
		It("Should return nil if no errors are provided", func() {
			Expect(errors.Join()).To(Succeed())
		})

		It("Should return nil if all errors are nil", func() {
			Expect(errors.Join(nil, nil, nil)).To(Succeed())
		})

		It("Should join multiple errors", func() {
			err1 := errors.New("err1")
			err2 := errors.New("err2")
			joined := errors.Join(err1, err2)
			Expect(errors.Is(joined, err1)).To(BeTrue())
			Expect(errors.Is(joined, err2)).To(BeTrue())
		})

		It("Should skip nil errors when joining", func() {
			err1 := errors.New("err1")
			err2 := errors.New("err2")
			joined := errors.Join(err1, nil, err2)
			Expect(errors.Is(joined, err1)).To(BeTrue())
			Expect(errors.Is(joined, err2)).To(BeTrue())
		})

		It("Should return a sole error unchanged", func() {
			err := errors.New("err")
			Expect(errors.Join(nil, err, nil)).To(BeIdenticalTo(err))
		})

		It("Should splice the members of a joined argument", func() {
			var joined error
			for i := range 64 {
				joined = errors.Join(joined, errors.Newf("err%d", i), nil)
			}
			Expect(errors.UnwrapMulti(joined)).To(HaveLen(64))
			Expect(joined.Error()).To(HavePrefix("err0\nerr1\n"))
			Expect(joined.Error()).To(HaveSuffix("err62\nerr63"))
		})

		It("Should keep a multi-cause error that is not a join as one member", func() {
			agg := &aggregateError{
				errs: []error{errors.New("err1"), errors.New("err2")},
			}
			joined := errors.Join(agg, errors.New("err3"))
			Expect(errors.UnwrapMulti(joined)).To(HaveLen(2))
			var target *aggregateError
			Expect(errors.As(joined, &target)).To(BeTrue())
		})

		It("Should return a sole joined error unchanged", func() {
			joined := errors.Join(errors.New("err1"), errors.New("err2"))
			Expect(errors.Join(joined, nil)).To(BeIdenticalTo(joined))
		})

		It("Should keep a wrapped join as one member", func() {
			wrapped := errors.Wrap(
				errors.Join(errors.New("err1"), errors.New("err2")),
				"context",
			)
			joined := errors.Join(wrapped, errors.New("err3"))
			Expect(errors.UnwrapMulti(joined)).To(HaveLen(2))
			Expect(joined).To(MatchError("context: err1\nerr2\nerr3"))
		})

		It("Should print the same message through a formatter", func() {
			joined := errors.Join(errors.New("err1"), errors.New("err2"))
			Expect(fmt.Sprintf("%v", joined)).To(Equal("err1\nerr2"))
			Expect(fmt.Sprintf("%v", errors.Mark(joined, errors.New("mark")))).
				To(Equal("err1\nerr2"))
		})

		DescribeTable("Should recover a panic in a member",
			func(member error, want string) {
				joined := errors.Join(member, errors.New("err2"))
				first := joined.Error()
				Expect(first).To(SatisfyAll(
					ContainSubstring(want),
					HaveSuffix("\nerr2"),
				))
				Expect(joined.Error()).To(Equal(first))
			},
			Entry("a typed nil", (*customError)(nil), "<nil>"),
			Entry("a member that panics", panicError{}, "member failed"),
		)

		DescribeTable("Should render an empty member as the formatter does",
			func(want string, messages ...string) {
				members := make([]error, len(messages))
				for i, message := range messages {
					members[i] = errors.New(message)
				}
				joined := errors.Join(members...)
				Expect(joined.Error()).To(Equal(want))
				payload := errors.NewCodec().Encode(joined, false)
				Expect(payload.Data).To(Equal(want))
			},
			Entry("before one character", "z", "", "z"),
			Entry("before a word", "\nerr2", "", "err2"),
			Entry("between words", "err1\nerr3", "err1", "", "err3"),
		)

		It("Should keep the member stacks in the verbose format", func() {
			joined := errors.Join(createFirstMember(), createSecondMember())
			Expect(fmt.Sprintf("%+v", joined)).To(SatisfyAll(
				ContainSubstring("errors_test.createFirstMember"),
				ContainSubstring("errors_test.createSecondMember"),
			))
		})

		It("Should stay matchable after transport", func() {
			sentinel := errors.New("sentinel")
			codec := errors.NewCodec()
			payload := codec.Encode(
				errors.Join(errors.Wrap(sentinel, "context"), errors.New("other")),
				true,
			)
			decoded := codec.Decode(payload)
			Expect(decoded).To(MatchError("context: sentinel\nother"))
			Expect(errors.Is(decoded, sentinel)).To(BeTrue())
			Expect(errors.UnwrapMulti(decoded)).To(HaveLen(2))
		})

		It("Should keep diagnostics whole after transport", func() {
			var diag diagnostics.Diagnostics
			diag.Add(diagnostics.Error(errors.New("undefined symbol: a"), nil))
			diag.Add(diagnostics.Error(errors.New("undefined symbol: b"), nil))
			codec := errors.NewCodec()
			decoded := codec.Decode(codec.Encode(&diag, true))
			Expect(errors.UnwrapMulti(decoded)).To(BeNil())
		})

		DescribeTable("Should format a join rewrapped in a loop in polynomial time",
			func(format func(error) string, wrap func(error) error) {
				var err error
				for i := range 64 {
					err = wrap(errors.Join(err, errors.Newf("err%d", i)))
				}
				formatted := make(chan string, 1)
				go func() { formatted <- format(err) }()
				Eventually(formatted, 10*time.Second).Should(Receive(Not(BeEmpty())))
			},
			Entry("Error under Wrap",
				error.Error,
				func(err error) error { return errors.Wrap(err, "context") },
			),
			Entry(
				"Error under Mark",
				error.Error,
				func(err error) error { return errors.Mark(err, errors.ErrUnsupported) },
			),
			Entry(
				"Error under two stacks",
				error.Error,
				func(err error) error { return errors.WithStack(errors.WithStack(err)) },
			),
			Entry("the verbose format under Wrap",
				func(err error) string { return fmt.Sprintf("%+v", err) },
				func(err error) error { return errors.Wrap(err, "context") },
			),
			Entry("transport encoding under Wrap",
				func(err error) string {
					return errors.NewCodec().Encode(err, true).Data
				},
				func(err error) error { return errors.Wrap(err, "context") },
			),
		)
	})

	Describe("Unwrap", func() {
		It("Should return the one cause of a wrapper", func() {
			cause := errors.New("bad value")
			Expect(errors.Unwrap(&parenError{cause: cause})).To(BeIdenticalTo(cause))
		})

		DescribeTable("Should return nil for an error with no single cause",
			func(err error) { Expect(errors.Unwrap(err)).To(Succeed()) },
			Entry("nil", nil),
			Entry("a leaf", &customError{msg: "leaf"}),
			Entry("a join", stderrors.Join(stderrors.New("a"), stderrors.New("b"))),
		)
	})

	Describe("UnwrapMulti", func() {
		It("Should return the individual causes of a joined error", func() {
			err1 := errors.New("err1")
			err2 := errors.New("err2")
			causes := errors.UnwrapMulti(errors.Join(err1, err2))
			Expect(causes).To(HaveLen(2))
			Expect(errors.Is(causes[0], err1)).To(BeTrue())
			Expect(errors.Is(causes[1], err2)).To(BeTrue())
		})

		It("Should find the join through single-cause wrappers", func() {
			joined := errors.Join(errors.New("err1"), errors.New("err2"))
			Expect(errors.UnwrapMulti(errors.Wrap(joined, "context"))).To(HaveLen(2))
		})

		It("Should return nil for a single-cause error", func() {
			Expect(
				errors.UnwrapMulti(errors.Wrap(errors.New("base"), "context")),
			).To(BeNil())
		})

		It("Should return nil for a nil error", func() {
			Expect(errors.UnwrapMulti(nil)).To(BeNil())
		})

		It("Should return the causes of a standard library join", func() {
			joined := stderrors.Join(errors.New("err1"), errors.New("err2"))
			Expect(errors.UnwrapMulti(errors.Wrap(joined, "context"))).To(HaveLen(2))
		})

		It("Should keep a multi-cause error that is not a join whole", func() {
			whole := &aggregateError{
				errs: []error{errors.New("err1"), errors.New("err2")},
			}
			Expect(errors.UnwrapMulti(whole)).To(BeNil())
			Expect(errors.UnwrapMulti(errors.Wrap(whole, "context"))).To(BeNil())
		})
	})

	Describe("Prefix", func() {
		cause := errors.New("bad value")
		DescribeTable("Should return the text before the cause",
			func(err error, prefix string) {
				Expect(MustBeOK(errors.Prefix(err, cause))).To(Equal(prefix))
			},
			Entry("with no wrapper", cause, ""),
			Entry("with no text", errors.WithStackDepth(cause, 0), ""),
			Entry("with one text", errors.Wrap(cause, "a.json"), "a.json"),
			Entry(
				"with two texts",
				errors.Wrap(errors.Wrap(cause, "a.json"), "stand 3"),
				"stand 3: a.json",
			),
		)

		DescribeTable(
			"Should find no text when the message is not in front of the cause",
			func(err error) {
				prefix, ok := errors.Prefix(err, cause)
				Expect(ok).To(BeFalse())
				Expect(prefix).To(BeEmpty())
			},
			Entry("for another message", errors.New("another error")),
			Entry("for a message with no colon", errors.New("a bad value")),
		)
	})

	Describe("MessageWithout", func() {
		var ref error
		BeforeEach(func() {
			ref = errors.New("ref")
		})

		It("Should remove the reference and its separator from a wrap", func() {
			Expect(
				errors.MessageWithout(errors.Wrap(ref, "outer"), ref),
			).To(Equal("outer"))
		})

		It("Should keep every wrapper above the reference", func() {
			err := errors.Wrap(errors.Wrapf(ref, "inner %d", 1), "outer")
			Expect(errors.MessageWithout(err, ref)).To(Equal("outer: inner 1"))
		})

		It("Should look through a wrapper that adds no message", func() {
			err := errors.Wrapf(ref, "bad value: %v", errors.New("cause"))
			Expect(errors.MessageWithout(err, ref)).To(Equal("bad value: cause"))
		})

		It("Should return an empty message for the reference itself", func() {
			Expect(errors.MessageWithout(ref, ref)).To(BeEmpty())
		})

		It("Should remove the reference from each member of a join", func() {
			err := errors.Join(errors.Wrap(ref, "first"), errors.Wrap(ref, "second"))
			Expect(errors.MessageWithout(err, ref)).To(Equal("first\nsecond"))
		})

		It("Should keep the wrapper above a join", func() {
			err := errors.Wrap(
				errors.Join(errors.Wrap(ref, "first"), errors.Wrap(ref, "second")),
				"outer",
			)
			Expect(errors.MessageWithout(err, ref)).To(Equal("outer: first\nsecond"))
		})

		It("Should drop a member of a join that has no message left", func() {
			err := errors.Join(ref, errors.Wrap(ref, "second"))
			Expect(errors.MessageWithout(err, ref)).To(Equal("second"))
		})

		It("Should remove the reference from a standard library join", func() {
			err := stderrors.Join(errors.Wrap(ref, "first"), errors.New("second"))
			Expect(errors.MessageWithout(err, ref)).To(Equal("first\nsecond"))
		})

		DescribeTable("Should recover a panic in a member of a join",
			func(member error, want string) {
				err := errors.Join(member, errors.Wrap(ref, "second"))
				Expect(errors.MessageWithout(err, ref)).To(Equal(want + "\nsecond"))
			},
			Entry("a typed nil", (*customError)(nil), "<nil>"),
			Entry(
				"a member that panics",
				panicError{},
				"%!v(PANIC=SafeFormatter method: member failed)",
			),
		)

		It("Should keep the message of an error without the reference", func() {
			err := errors.Wrap(errors.New("other"), "outer")
			Expect(errors.MessageWithout(err, ref)).To(Equal("outer: other"))
		})

		It("Should keep the message of a wrapper that encloses its cause", func() {
			err := &parenError{cause: errors.Wrap(ref, "inner")}
			Expect(errors.MessageWithout(err, ref)).To(Equal("outer (inner: ref)"))
		})

		It("Should return an empty message for a nil error", func() {
			Expect(errors.MessageWithout(nil, ref)).To(BeEmpty())
		})

		Describe("An error that removes the reference itself", func() {
			rewrite := func() error {
				return &rewriteError{
					cause:   errors.Wrap(ref, "inner"),
					msg:     "rewritten: ref",
					without: "rewritten",
				}
			}

			It("Should return the message that the error gives", func() {
				Expect(errors.MessageWithout(rewrite(), ref)).To(Equal("rewritten"))
			})

			It("Should keep the wrapper above the error", func() {
				err := errors.Wrap(rewrite(), "outer")
				Expect(errors.MessageWithout(err, ref)).To(Equal("outer: rewritten"))
			})

			It("Should use the message that a member of a join gives", func() {
				err := errors.Join(rewrite(), errors.Wrap(ref, "second"))
				Expect(errors.MessageWithout(err, ref)).To(Equal("rewritten\nsecond"))
			})
		})

		It("Should recover a panic in a member of a join that holds the reference",
			func() {
				err := errors.Join(panicWrapper{cause: ref}, errors.Wrap(ref, "second"))
				Expect(errors.MessageWithout(err, ref)).To(Equal(
					"%!v(PANIC=SafeFormatter method: member failed)\nsecond",
				))
			},
		)

		It("Should remove nothing for a nil reference", func() {
			err := errors.Join(errors.Wrap(ref, "first"), errors.New("second"))
			Expect(errors.MessageWithout(err, nil)).To(Equal("first: ref\nsecond"))
		})
	})

	Describe("New", func() {
		It("Should create a new error with the given message", func() {
			Expect(errors.New("test error")).To(MatchError(Equal("test error")))
		})

		It("Should create unique errors for different messages", func() {
			err1 := errors.New("test1")
			err2 := errors.New("test2")
			Expect(errors.Is(err1, err2)).To(BeFalse())
		})
	})

	Describe("Newf", func() {
		It("Should create a new error with formatted message", func() {
			Expect(errors.Newf("test %s", "error")).To(MatchError(Equal("test error")))
		})

		It("Should handle multiple format arguments", func() {
			Expect(
				errors.Newf("test %s %d", "error", 123),
			).To(MatchError(Equal("test error 123")))
		})
	})

	Describe("As", func() {
		It("Should return false for non-matching error types", func() {
			err := errors.New("test")
			var errCustom *customError
			Expect(errors.As(err, &errCustom)).To(BeFalse())
		})

		It("Should return true and set target for matching error types", func() {
			originalErr := &customError{msg: "test"}
			err := errors.Wrap(originalErr, "wrapped")
			var errCustom *customError
			Expect(errors.As(err, &errCustom)).To(BeTrue())
			Expect(errCustom).To(Equal(originalErr))
		})

		It("Should panic if target is not a pointer", func() {
			err := errors.New("test")
			var errCustom customError
			Expect(func() { errors.As(err, errCustom) }).To(Panic())
		})
	})

	Describe("AsType", func() {
		It("Should return the zero value and false for a non-matching type", func() {
			target, ok := errors.AsType[*customError](errors.New("test"))
			Expect(ok).To(BeFalse())
			Expect(target).ToNot(HaveOccurred())
		})

		It("Should return a wrapped error of the matching type", func() {
			original := &customError{msg: "test"}
			target := MustBeOK(
				errors.AsType[*customError](errors.Wrap(original, "wrapped")),
			)
			Expect(target).To(BeIdenticalTo(original))
		})

		It("Should find a member of a joined error", func() {
			original := &customError{msg: "test"}
			target := MustBeOK(errors.AsType[*customError](
				errors.Join(errors.New("other"), original),
			))
			Expect(target).To(BeIdenticalTo(original))
		})

		It("Should follow a Cause chain", func() {
			original := &customError{msg: "test"}
			target := MustBeOK(
				errors.AsType[*customError](&causeError{cause: original}),
			)
			Expect(target).To(BeIdenticalTo(original))
		})

		It("Should match an interface type", func() {
			original := &customError{msg: "test"}
			target := MustBeOK(errors.AsType[interface{ Error() string }](original))
			Expect(target).To(BeIdenticalTo(original))
		})
	})
})
