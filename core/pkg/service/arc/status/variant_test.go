// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package status_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	arcstatus "github.com/synnaxlabs/synnax/pkg/service/arc/status"
	"github.com/synnaxlabs/x/diagnostics"
	. "github.com/synnaxlabs/x/diagnostics/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("CheckVariantLiteral", func() {
	check := func(source string) *diagnostics.Diagnostics {
		GinkgoHelper()
		expr := MustSucceed(parser.ParseExpression(source))
		var diags diagnostics.Diagnostics
		arcstatus.CheckVariantLiteral(&diags, expr)
		return &diags
	}

	It("Should accept a valid variant literal", func() {
		Expect(check(`"warning"`)).To(HaveNoDiagnostics())
	})

	It("Should reject an invalid variant literal", func() {
		diags := check(`"bogus"`)
		Expect(diags.Ok()).To(BeFalse())
		Expect(
			diags.String(),
		).To(ContainSubstring(`"bogus" is not a valid status variant`))
	})

	It("Should ignore an expression that is not a literal", func() {
		Expect(check(`variant`)).To(HaveNoDiagnostics())
	})

	It("Should ignore a literal that is not a string", func() {
		Expect(check(`1`)).To(HaveNoDiagnostics())
	})
})
