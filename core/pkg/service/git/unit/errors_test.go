// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unit_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/git/unit"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ErrorProvider", func() {
	codec := errors.NewCodec(unit.ErrorProvider(), validate.ErrorProvider())
	It("Should round trip ErrPullFirst ahead of the validation provider", func() {
		err := errors.Wrap(unit.ErrPullFirst, "Git has another change of a.json")
		pld := codec.Encode(err, false)
		Expect(pld).To(Equal(errors.Payload{
			Type: "sy.validation.pull_first",
			Data: "Git has another change of a.json: pull first",
		}))
		Expect(codec.Decode(pld)).To(SatisfyAll(
			MatchError(unit.ErrPullFirst),
			MatchError(validate.ErrValidation),
			MatchError(err.Error()),
		))
	})
	It("Should leave other errors to the next provider", func() {
		Expect(codec.Encode(validate.ErrValidation, false).Type).
			To(Equal("sy.validation"))
	})
})
