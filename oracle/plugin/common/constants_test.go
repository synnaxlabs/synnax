// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package common_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/common"
	"github.com/synnaxlabs/oracle/resolution"
	. "github.com/synnaxlabs/oracle/testutil"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("GenerateConstants", func() {
	var loader *MockFileLoader
	BeforeEach(func() { loader = NewMockFileLoader() })

	names := func(_ string, constants []resolution.Constant) ([]byte, error) {
		var out []byte
		for _, k := range constants {
			out = append(out, k.Name...)
		}
		return out, nil
	}

	It("Should render one file for each output path that holds a constant", func() {
		req := MustGenerateRequest(`
			@go output "x/go/words"

			Names const string[] = ["a", "b"]
			Counts const uint8[] = [1, 2]
		`, "words", loader)
		resp := MustSucceed(common.GenerateConstants(
			req, "go", "constants.gen.go", names,
		))
		Expect(resp.Files).To(HaveLen(1))
		Expect(resp.Files[0].Path).To(Equal("x/go/words/constants.gen.go"))
		Expect(string(resp.Files[0].Content)).To(Or(
			Equal("NamesCounts"),
			Equal("CountsNames"),
		))
	})

	It("Should emit no file for a language with no output path", func() {
		req := MustGenerateRequest(`
			@go output "x/go/words"

			Names const string[] = ["a"]
		`, "words", loader)
		resp := MustSucceed(common.GenerateConstants(
			req, "ts", "constants.gen.ts", names,
		))
		Expect(resp.Files).To(BeEmpty())
	})

	It("Should return the error of render", func() {
		req := MustGenerateRequest(`
			@go output "x/go/words"

			Names const string[] = ["a"]
		`, "words", loader)
		err := errors.New("render failed")
		Expect(common.GenerateConstants(
			req, "go", "constants.gen.go",
			func(string, []resolution.Constant) ([]byte, error) { return nil, err },
		)).Error().To(MatchError(err))
	})
})
