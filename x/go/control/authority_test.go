// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package control_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ErrorProvider", func() {
	var codec *errors.Codec
	BeforeEach(func() {
		codec = errors.NewCodec(control.ErrorProvider())
	})
	DescribeTable("Should round-trip a control error",
		func(sentinel error, typ string) {
			pld := codec.Encode(errors.Wrap(sentinel, "ch 5"), false)
			Expect(pld.Type).To(Equal(typ))
			Expect(codec.Decode(pld)).To(SatisfyAll(
				MatchError(sentinel),
				MatchError(ContainSubstring("ch 5")),
			))
		},
		Entry("unauthorized", control.ErrUnauthorized, "sy.control.unauthorized"),
		Entry("subject taken", control.ErrSubjectTaken, "sy.control.subject_taken"),
		Entry("held", control.ErrHeld, "sy.control.unauthorized.held"),
	)
	It("Should encode a held error with a validation cause as held", func() {
		err := control.HeldError{
			Message: "cannot write to time range",
			Cause:   validate.ErrValidation,
		}
		Expect(err).To(SatisfyAll(
			MatchError(control.ErrHeld),
			MatchError(control.ErrUnauthorized),
			MatchError(validate.ErrValidation),
		))
		codec := errors.NewCodec(control.ErrorProvider(), validate.ErrorProvider())
		pld := codec.Encode(err, false)
		Expect(pld.Type).To(Equal("sy.control.unauthorized.held"))
		Expect(codec.Decode(pld)).To(SatisfyAll(
			MatchError(control.ErrHeld),
			MatchError(control.ErrUnauthorized),
			MatchError(ContainSubstring("cannot write to time range")),
		))
	})
	DescribeTable("Should not repeat the sentinel message on each hop",
		func(sentinel error) {
			err := errors.Wrap(sentinel, "ch 5")
			Expect(codec.Decode(
				codec.Encode(codec.Decode(codec.Encode(err, false)), false),
			)).To(MatchError(err.Error()))
		},
		Entry("unauthorized", control.ErrUnauthorized),
		Entry("subject taken", control.ErrSubjectTaken),
		Entry("held", control.ErrHeld),
	)
	DescribeTable("Should round-trip the bare sentinel", func(sentinel error) {
		pld := codec.Encode(sentinel, false)
		Expect(codec.Decode(pld)).To(SatisfyAll(
			MatchError(sentinel),
			MatchError(sentinel.Error()),
		))
	},
		Entry("unauthorized", control.ErrUnauthorized),
		Entry("subject taken", control.ErrSubjectTaken),
		Entry("held", control.ErrHeld),
	)
	It("Should decode another control subtype as a control error", func() {
		err := codec.Decode(errors.Payload{Type: "sy.control.other", Data: "x"})
		Expect(err).To(MatchError(control.ErrControl))
		Expect(err).ToNot(MatchError(control.ErrUnauthorized))
		Expect(err).ToNot(MatchError(control.ErrSubjectTaken))
	})
	It("Should leave other errors to other providers", func() {
		Expect(codec.Encode(errors.New("cat"), false).Type).
			To(Equal(errors.TypeUnknown))
	})
})
