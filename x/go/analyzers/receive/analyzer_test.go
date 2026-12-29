// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package receive_test

import (
	"github.com/golangci/plugin-module-register/register"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/analyzers/receive"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/tools/go/analysis/analysistest"
)

var _ = Describe("Analyzer", func() {
	DescribeTable("Should report each bare receive in the body of a Ginkgo node",
		func(pkg string) {
			analysistest.Run(GinkgoT(), analysistest.TestData(), receive.Analyzer, pkg)
		},
		Entry("receives in node bodies", "bad"),
		Entry("receives outside node bodies, and Eventually", "good"),
	)

	It("Should register a plugin that builds the analyzer", func() {
		newPlugin := MustSucceed(register.GetPlugin("receive"))
		plugin := MustSucceed(newPlugin(nil))
		Expect(plugin.BuildAnalyzers()).To(ConsistOf(receive.Analyzer))
		Expect(plugin.GetLoadMode()).To(Equal(register.LoadModeTypesInfo))
	})
})
