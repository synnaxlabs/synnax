// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package confirm_test

import (
	"bytes"
	"io"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/confirm"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Ask", func() {
	DescribeTable("an answer",
		func(answer string, expected bool) {
			var out bytes.Buffer
			Expect(confirm.Ask(strings.NewReader(answer), &out, false, "Go on?")).
				To(Equal(expected))
			Expect(out.String()).To(Equal("\nGo on? [y/N] "))
		},
		Entry("y", "y\n", true),
		Entry("yes in capitals with spaces", " YES \n", true),
		Entry("yes with no end of line", "yes", true),
		Entry("n", "n\n", false),
		Entry("only an end of line", "\n", false),
		Entry("another word", "yesterday\n", false),
	)

	It("Should not ask with yes", func() {
		var out bytes.Buffer
		Expect(confirm.Ask(strings.NewReader(""), &out, true, "Go on?")).To(BeTrue())
		Expect(out.Len()).To(BeZero())
	})

	It("Should refuse an input that ends with no answer", func() {
		Expect(confirm.Ask(strings.NewReader(""), io.Discard, false, "Go on?")).
			Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("the input ended with no answer")),
		))
	})

	It("Should refuse a file that is not a terminal", func() {
		f := MustOpen(os.CreateTemp(GinkgoT().TempDir(), "answers"))
		MustSucceed(f.WriteString("y\n"))
		MustSucceed(f.Seek(0, io.SeekStart))
		Expect(confirm.Ask(f, io.Discard, false, "Go on?")).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("no terminal to confirm")),
		))
	})
})
