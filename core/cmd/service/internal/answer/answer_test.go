// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows || darwin

package answer_test

import (
	"bytes"
	"io"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/cmd/service/internal/answer"
	"github.com/synnaxlabs/x/errors"
)

var _ = Describe("Answer", func() {
	DescribeTable("Should carry the result in one line",
		func(result error, line string) {
			var out bytes.Buffer
			Expect(answer.Write(&out, result)).To(Succeed())
			Expect(out.String()).To(Equal(line + "\n"))
			if result == nil {
				Expect(answer.Read(&out)).To(Succeed())
			} else {
				Expect(answer.Read(&out)).To(MatchError(line))
			}
		},
		Entry("success", nil, "ok"),
		Entry("an error", errors.New("no license"), "no license"),
		Entry("an error of two lines", errors.New("no\nlicense"), "no license"),
		Entry("an error that is too long",
			errors.New(strings.Repeat("é", 4000)), strings.Repeat("é", 2047)),
	)

	DescribeTable("Should return an error for an answer that does not end",
		func(line string) {
			Expect(answer.Read(strings.NewReader(line))).To(And(
				MatchError(io.EOF),
				MatchError(ContainSubstring("gave no answer")),
			))
		},
		Entry("nothing", ""),
		Entry("no end of the line", "ok"),
		Entry("too many bytes", strings.Repeat("a", 5000)+"\n"),
	)
})
