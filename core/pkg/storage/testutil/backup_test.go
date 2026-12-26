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
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("WriteBackup", func() {
	It("Should write a backup that a restore accepts", func() {
		dir := GinkgoT().TempDir()
		testutil.WriteBackup(dir, "0000000001-0.60.0", "kv/CURRENT")
		backups := MustSucceed(
			storage.NewBackups(storage.BackupsConfig{Dirname: dir}),
		)
		Expect(MustSucceed(backups.Restore("0000000001-0.60.0")).Backup.Version).
			To(Equal("0.60.0"))
	})
})
