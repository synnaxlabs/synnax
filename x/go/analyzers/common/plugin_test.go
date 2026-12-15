// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package common_test

import (
	"github.com/golangci/plugin-module-register/register"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/analyzers/common"
	. "github.com/synnaxlabs/x/testutil"
	"golang.org/x/tools/go/analysis"
)

var _ = Describe("Register", func() {
	It("Should register a plugin that builds the analyzer with the load mode", func() {
		analyzer := &analysis.Analyzer{Name: "commontest"}
		common.Register("commontest", register.LoadModeTypesInfo, analyzer)
		factory := MustSucceed(register.GetPlugin("commontest"))
		plugin := MustSucceed(factory(nil))
		Expect(MustSucceed(plugin.BuildAnalyzers())).To(
			ConsistOf(BeIdenticalTo(analyzer)),
		)
		Expect(plugin.GetLoadMode()).To(Equal(register.LoadModeTypesInfo))
	})
})
