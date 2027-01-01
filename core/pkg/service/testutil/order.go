// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
)

// DescribeNameOrder declares the specs that walk the records "amber", "Breaker", and
// "Valve" by name, ignoring case. plural names the records in the spec text. byName and
// pastBreaker return the order by name, and the order past "Breaker". names returns the
// names of the records that a retrieve in an order returns.
func DescribeNameOrder[O any](
	plural string,
	byName func(gorp.Direction) O,
	pastBreaker func(gorp.Direction) O,
	names func(ginkgo.SpecContext, O) []string,
) {
	ginkgo.GinkgoHelper()
	ginkgo.DescribeTable(
		"Should walk the "+plural+" by name, ignoring case",
		func(ctx ginkgo.SpecContext, dir gorp.Direction, expected []string) {
			gomega.Expect(names(ctx, byName(dir))).To(gomega.Equal(expected))
		},
		ginkgo.Entry(
			"ascending",
			gorp.DirectionAsc,
			[]string{"amber", "Breaker", "Valve"},
		),
		ginkgo.Entry(
			"descending",
			gorp.DirectionDesc,
			[]string{"Valve", "Breaker", "amber"},
		),
	)
	ginkgo.DescribeTable(
		"Should start strictly past the name and key",
		func(ctx ginkgo.SpecContext, dir gorp.Direction, expected []string) {
			gomega.Expect(names(ctx, pastBreaker(dir))).To(gomega.Equal(expected))
		},
		ginkgo.Entry("ascending", gorp.DirectionAsc, []string{"Valve"}),
		ginkgo.Entry("descending", gorp.DirectionDesc, []string{"amber"}),
	)
}
