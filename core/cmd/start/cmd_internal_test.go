// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package start

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Options", func() {
	It("Should leave weak password hashes off when unset", func() {
		cfg := defaultCoreConfig().Override(Options{}.coreConfig())
		Expect(cfg.weakPasswordHashes).To(HaveValue(BeFalse()))
	})

	It("Should turn weak password hashes on when set", func() {
		opts := Options{WeakPasswordHashes: true}
		cfg := defaultCoreConfig().Override(opts.coreConfig())
		Expect(cfg.weakPasswordHashes).To(HaveValue(BeTrue()))
	})
})
