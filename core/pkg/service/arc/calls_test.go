// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"crypto/rand"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
)

var _ = Describe("Import of a call that only the compiler can write", func() {
	It("Should store equal text with no warning", func(ctx SpecContext) {
		x, y := createIn(ctx, "", "calls_eq_x"), createIn(ctx, "", "calls_eq_y")
		name := "calls_" + rand.Text()
		key := importOlderArc(
			ctx, "arc-automation", name, x.Name+" -> write(channel="+y.Name+")\n",
		)
		Expect(storedText(ctx, key)).To(Equal(x.Name + " -> " + y.Name + "\n"))
		Expect(repeatWarnings(ctx, name)).To(BeEmpty())
	})

	It("Should store the closest text and warn when none is equal", func(
		ctx SpecContext,
	) {
		x, y := createIn(ctx, "", "calls_near_x"), createIn(ctx, "", "calls_near_y")
		name := "calls_" + rand.Text()
		key := importOlderArc(
			ctx, "arc-automation", name,
			y.Name+" -> on(channel="+x.Name+") -> "+y.Name+"\n",
		)
		Expect(storedText(ctx, key)).
			To(ContainSubstring("newest_f32(c=" + x.Name + ") -> " + y.Name))
		Expect(repeatWarnings(ctx, name)).To(HaveExactElements(SatisfyAll(
			HaveField("Message", "Check this Arc"),
			HaveField("Description", ContainSubstring(
				"only the newest value of `"+x.Name+"`",
			)),
		)))
	})

	DescribeTable("Should warn only about what an Arc does in another way",
		func(calls arc.Calls, message string, parts ...string) {
			got, description := calls.Warning()
			Expect(got).To(Equal(message))
			for _, part := range parts {
				Expect(description).To(ContainSubstring(part))
			}
			Expect(description == "").To(Equal(len(parts) == 0))
		},
		Entry("nothing", arc.Calls{Changed: true, Compares: true}, ""),
		Entry("a call that stays", arc.Calls{Kept: []string{"gt", "on"}},
			"Change this Arc by hand", "Its text calls `gt` and `on`"),
		Entry("both kinds, with two channels",
			arc.Calls{Newest: []string{"a", "b"}, Counts: []string{"c"}},
			"Check this Arc",
			"newest value of `a` and `b`",
			"The samples in `c` stay the same",
		),
	)
})
