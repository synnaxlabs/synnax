// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"unicode"
	"uuid"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/x/validate"
)

// ItRenamesIfTaken adds the specs that a create of a taken name fails, and that the
// record gets a free name when the request sets rename_if_taken. create sends the
// request for a record called name as a user who can create it, and returns the name in
// the response.
func ItRenamesIfTaken(
	create func(ctx context.Context, name string, renameIfTaken bool) (string, error),
) {
	ginkgo.GinkgoHelper()
	ginkgo.It("Should refuse a taken name unless the request asks for a free one", func(
		ctx ginkgo.SpecContext,
	) {
		name := "Overview " + uuid.New().String()
		gomega.Expect(create(ctx, name, false)).To(gomega.Equal(name))
		gomega.Expect(create(ctx, name, false)).Error().
			To(gomega.MatchError(validate.ErrValidation))
		gomega.Expect(create(ctx, name, true)).To(gomega.Equal(name + " (1)"))
	})
}

// ItChecksCursorName adds the specs that a retrieve request accepts a cursor after the
// name of a noun, and refuses one after a name that no noun can have. check validates a
// retrieve request whose cursor is after name.
func ItChecksCursorName(noun string, check func(name string) error) {
	ginkgo.GinkgoHelper()
	article := "a "
	switch unicode.ToLower(rune(noun[0])) {
	case 'a', 'e', 'i', 'o':
		article = "an "
	}
	ginkgo.It("Should accept the name of "+article+noun, func() {
		gomega.Expect(check("Tank  1")).To(gomega.Succeed())
	})
	ginkgo.It("Should refuse a name that no "+noun+" can have", func() {
		gomega.Expect(check("Tank ")).To(gomega.SatisfyAll(
			gomega.MatchError(validate.ErrValidation),
			gomega.MatchError(
				gomega.ContainSubstring("after.name: Name must contain text"),
			),
		))
	})
}
