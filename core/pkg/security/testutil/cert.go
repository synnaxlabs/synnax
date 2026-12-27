// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil generates small self-signed certificates for specs that need a
// secure Core.
package testutil

import (
	"os"
	"path/filepath"

	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/testutil"
)

// SmallKeySize to run tests faster.
const SmallKeySize = 1024

func GenerateCerts(fs xfs.FS) {
	ginkgo.GinkgoHelper()
	f := testutil.MustSucceed(cert.NewFactory(cert.FactoryConfig{
		FS:      fs,
		KeySize: 1024,
		Hosts:   []string{"localhost"},
	}))
	gomega.Expect(f.CreateCAPair()).To(gomega.Succeed())
	gomega.Expect(f.CreateNodePair()).To(gomega.Succeed())
}

// WriteForeignNodePair writes the node certificate and key of another CA to dir, for a
// host that is not this computer, as an operator with a CA of their own does.
func WriteForeignNodePair(dir string) {
	ginkgo.GinkgoHelper()
	source := ginkgo.GinkgoT().TempDir()
	f := testutil.MustSucceed(cert.NewFactory(cert.FactoryConfig{
		CertsDir: source,
		KeySize:  SmallKeySize,
		Hosts:    []string{"core.example.com"},
	}))
	gomega.Expect(f.CreateAll()).To(gomega.Succeed())
	files := ReadDir(source)
	for _, name := range []string{"node.crt", "node.key"} {
		gomega.Expect(
			os.WriteFile(filepath.Join(dir, name), []byte(files[name]), 0o600),
		).To(gomega.Succeed())
	}
}

// ReadDir returns the content of each file in dir by its name.
func ReadDir(dir string) map[string]string {
	ginkgo.GinkgoHelper()
	files := make(map[string]string)
	for _, entry := range testutil.MustSucceed(os.ReadDir(dir)) {
		path := filepath.Join(dir, entry.Name())
		data := testutil.MustSucceed(os.ReadFile(filepath.Clean(path)))
		files[entry.Name()] = string(data)
	}
	return files
}
