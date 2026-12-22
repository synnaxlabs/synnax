// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	channelv1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: the upgrade of a subtraction from a module", func() {
	// Each text compiles on v0.62.1.
	DescribeTable("Should keep a text that compiles",
		func(ctx SpecContext, src string) {
			n := testutil.NewNode(ctx)
			storeV062(ctx, n, []string{"pressure"}, func([]channelv1.Channel) {})
			storeModule(ctx, n, "export limit := i64(5)")
			spaced := strings.ReplaceAll(src, "-", " - ")
			arcs := storeArcs(ctx, n, []string{src, spaced}, nil)
			l := MustOpen(layer.Open(ctx, n))
			upgraded := sourceOf(ctx, n, arcs[0])
			_, err := l.Arc.CompileProgram(ctx, arcs[0])
			AddReportEntry(
				"upgraded",
				fmt.Sprintf("%q, compile error: %v", upgraded, err),
			)
			Expect(sourceOf(ctx, n, arcs[1])).To(Equal(spaced))
			MustSucceed(l.Arc.CompileProgram(ctx, arcs[1]))
			Expect(upgraded).To(Equal(src))
			Expect(err).To(Succeed())
		},
		Entry("of a module of the user in a function",
			"import m\nfunc f(n f32) i64 {\n    return m.limit-i64(n)\n}"),
		Entry("of a module of the user, with a use of the function",
			"import m\nfunc f(n f32) i64 {\n    return m.limit-i64(n)\n}\nx := f(2)"),
		Entry("of the math module",
			"import math\nfunc f(n f32) f64 {\n    return math.pi-f64(n)\n}"),
	)
})
