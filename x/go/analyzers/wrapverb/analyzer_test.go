// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package wrapverb_test

import (
	"github.com/golangci/plugin-module-register/register"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/analyzers/wrapverb"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/tools/go/analysis/analysistest"
)

var _ = Describe("Analyzer", func() {
	It("Should report each error argument of Newf not formatted with %w", func() {
		analysistest.Run(
			GinkgoT(),
			analysistest.TestData(),
			wrapverb.Analyzer,
			"verbs",
		)
	})

	It(
		"Should report each message of New and Wrap built with fmt.Sprintf or fmt.Sprint",
		func() {
			analysistest.RunWithSuggestedFixes(
				GinkgoT(),
				analysistest.TestData(),
				wrapverb.Analyzer,
				"sprint",
			)
		},
	)

	It("Should register a plugin that builds the analyzer", func() {
		newPlugin := MustSucceed(register.GetPlugin("wrapverb"))
		plugin := MustSucceed(newPlugin(nil))
		Expect(plugin.BuildAnalyzers()).To(ConsistOf(wrapverb.Analyzer))
		Expect(plugin.GetLoadMode()).To(Equal(register.LoadModeTypesInfo))
	})
})
