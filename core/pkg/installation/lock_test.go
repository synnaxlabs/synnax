// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/installation"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Lock", func() {
	It("Should let in only one change at a time", func() {
		state := filepath.Join(GinkgoT().TempDir(), "state")
		first := MustSucceed(installation.Lock(state))
		Expect(installation.Lock(state)).Error().To(MatchError(
			HavePrefix("another change of the Core is in progress: "),
		))
		Expect(first.Close()).To(Succeed())
		Expect(MustSucceed(installation.Lock(state)).Close()).To(Succeed())
	})

	It("Should fail when the folder of the service is not there", func() {
		state := filepath.Join(GinkgoT().TempDir(), "service", "state")
		Expect(installation.Lock(state)).Error().To(MatchError(os.ErrNotExist))
	})
})
