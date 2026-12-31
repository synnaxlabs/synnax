// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"os"
	"path"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	. "github.com/synnaxlabs/x/testutil"
)

// restoreCrashes are the crashes that each step of a restore takes. Each keeps every
// write to a file it keeps, so no metadata file is torn.
var restoreCrashes = crashes(1, 0)

// syncAll makes every file and directory under dir durable.
func syncAll(f *fault.FS, dir string) {
	GinkgoHelper()
	for _, i := range MustSucceed(f.List(dir)) {
		p := path.Join(dir, i.Name())
		if i.IsDir() {
			syncAll(f, p)
			continue
		}
		h := MustSucceed(f.Open(p, os.O_RDWR))
		Expect(h.Sync()).To(Succeed())
		Expect(h.Close()).To(Succeed())
	}
	Expect(f.SyncDir(dir)).To(Succeed())
}
