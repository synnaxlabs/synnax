// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package errvar_test

import (
	"github.com/golangci/plugin-module-register/register"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/analyzers/errvar"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/tools/go/analysis/analysistest"
)

var _ = Describe("Analyzer", func() {
	It("Should report each package-level error variable without an Err prefix", func() {
		analysistest.Run(GinkgoT(), analysistest.TestData(), errvar.Analyzer, "vars")
	})

	It("Should register a plugin that builds the analyzer", func() {
		newPlugin := MustSucceed(register.GetPlugin("errvar"))
		plugin := MustSucceed(newPlugin(nil))
		Expect(plugin.BuildAnalyzers()).To(ConsistOf(errvar.Analyzer))
		Expect(plugin.GetLoadMode()).To(Equal(register.LoadModeTypesInfo))
	})
})
