// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v0_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	v0 "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
)

var _ = Describe("RenameArcDirectory", func() {
	It("Should give the ID of an Arc folder its new type and keep its key", func() {
		id, renamed := v0.RenameArcDirectory(v0.ID{Type: "arc_directory", Key: "a"})
		Expect(id).To(Equal(v0.ID{Type: v0.TypeArcFolder, Key: "a"}))
		Expect(renamed).To(BeTrue())
	})

	It("Should keep the ID of a record of another type", func() {
		arc := v0.ID{Type: v0.TypeArc, Key: "a"}
		id, renamed := v0.RenameArcDirectory(arc)
		Expect(id).To(Equal(arc))
		Expect(renamed).To(BeFalse())
	})
})
