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
	It("Should round trip pull first ahead of the validation provider", func() {
		pld := errors.Payload{
			Type: "sy.validation.pull_first",
			Data: "Git has another change of a.json: pull first",
		}
		err := codec.Decode(pld)
		Expect(err).To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(pld.Data)),
		))
		Expect(codec.Encode(err, false)).To(Equal(pld))
	})
	It("Should leave other errors to the next provider", func() {
		Expect(codec.Encode(validate.ErrValidation, false).Type).
			To(Equal("sy.validation"))
	})
})
