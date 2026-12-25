// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"archive/tar"
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/x/testutil"
)

// WriteBackup writes a backup with the given name, such as 0000000001-0.60.0, and with
// empty files, to the data directory dir.
func WriteBackup(dir, name string, files ...string) {
	ginkgo.GinkgoHelper()
	backups := filepath.Join(dir, "backups")
	gomega.Expect(os.MkdirAll(backups, 0o700)).To(gomega.Succeed())
	f := testutil.MustSucceed(
		os.Create(filepath.Clean(filepath.Join(backups, name+".tar"))),
	)
	w := tar.NewWriter(f)
	for _, part := range []string{"kv/", "cesium/"} {
		gomega.Expect(w.WriteHeader(&tar.Header{
			Typeflag: tar.TypeDir,
			Name:     part,
			Mode:     0o700,
		})).To(gomega.Succeed())
	}
	for _, file := range files {
		gomega.Expect(w.WriteHeader(&tar.Header{
			Typeflag: tar.TypeReg,
			Name:     file,
			Mode:     0o600,
		})).To(gomega.Succeed())
	}
	gomega.Expect(w.Close()).To(gomega.Succeed())
	gomega.Expect(f.Close()).To(gomega.Succeed())
}
