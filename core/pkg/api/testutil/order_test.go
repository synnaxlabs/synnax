// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
)

var _ = Describe("CreateNameOrder", func() {
	It("Should create each order name with the prefix", func() {
		var created []string
		CreateNameOrder("p-", func(name string) uuid.UUID {
			created = append(created, name)
			return uuid.New()
		})
		Expect(created).To(Equal(OrderNames("p-")))
		Expect(created).To(Equal([]string{"p-beta", "p-Alpha", "p-Gamma", "p-alpha"}))
	})

	It("Should order the equal names by the trailing bytes of the key", func() {
		keys := map[string]uuid.UUID{
			"beta":  {0: 1},
			"Alpha": {0: 9, 15: 2},
			"Gamma": {0: 3},
			"alpha": {0: 1, 15: 1},
		}
		Expect(CreateNameOrder("", func(name string) uuid.UUID {
			return keys[name]
		})).To(Equal([]uuid.UUID{
			keys["alpha"],
			keys["Alpha"],
			keys["beta"],
			keys["Gamma"],
		}))
	})
})
