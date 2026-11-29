// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ = Describe("Seen", func() {
	idOf := func(k string) resource.ID {
		return resource.ID{Type: resource.TypeLabel, Key: k}
	}
	records := []resource.ID{idOf("deleted")}
	plan := func() impact.Plan {
		return impact.Plan{Entries: []impact.Entry{
			{Record: idOf("a"), Effect: impact.EffectDelete},
			{Record: idOf("b"), Effect: impact.EffectDetach},
			{Record: idOf("c"), Effect: impact.EffectDelete},
		}}
	}

	It("Should count each entry whose record visible hides by its effect", func() {
		p := plan()
		seen := impact.Seen(
			p,
			records,
			func(id resource.ID) bool { return id == idOf("b") },
		)
		Expect(seen.Records).To(Equal(records))
		Expect(seen.Entries).To(Equal([]impact.Entry{p.Entries[1]}))
		Expect(seen.Hidden).To(Equal(impact.Hidden{Delete: 2}))
		Expect(p.Entries).To(Equal(plan().Entries))
	})

	It("Should add to the hidden counts that the plan holds", func() {
		p := plan()
		p.Hidden.Delete = 3
		seen := impact.Seen(
			p,
			records,
			func(id resource.ID) bool { return id != idOf("a") },
		)
		Expect(seen.Hidden).To(Equal(impact.Hidden{Delete: 4}))
	})

	It("Should keep every entry when visible is nil", func() {
		seen := impact.Seen(plan(), records, nil)
		Expect(seen.Records).To(Equal(records))
		Expect(seen.Entries).To(Equal(plan().Entries))
		Expect(seen.Hidden).To(BeZero())
	})
})
