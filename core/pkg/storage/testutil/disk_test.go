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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("OnDisk", func() {
	It("Should open a layer on a disk with the size and the free space", func() {
		l := DeferClose(testutil.OpenLayer(
			GinkgoT().Context(),
			testutil.OnDisk(10*telem.Gigabyte, 4*telem.Gigabyte),
		))
		Expect(MustBeOK(l.DiskSpace())).To(Equal(storage.DiskSpace{
			Size:    10 * telem.Gigabyte,
			Free:    4 * telem.Gigabyte,
			Reserve: 500 * telem.Megabyte,
		}))
	})
})
