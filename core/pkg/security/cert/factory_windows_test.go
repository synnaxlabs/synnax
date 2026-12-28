// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package cert_test

import (
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A certificate file that another program has open", func() {
	DescribeTable("Should be replaced once the program closes it", func(name string) {
		dir := GinkgoT().TempDir()
		disk := fstestutil.Intercept(MustSucceed(xfs.Default.Sub(dir)))
		open := func(host string) *cert.Factory {
			GinkgoHelper()
			return MustSucceed(cert.NewFactory(cert.FactoryConfig{
				LoaderConfig:  cert.LoaderConfig{FS: disk, CertsDir: "certs"},
				AllowKeyReuse: new(true),
				Hosts:         []string{host},
				KeySize:       testutil.SmallKeySize,
			}))
		}
		f := open("old.synnaxlabs.com")
		Expect(f.CreateCAPair()).To(Succeed())
		Expect(f.CreateNodePairIfStale()).To(Succeed())

		release := fstestutil.Hold(filepath.Join(dir, "certs", name))
		disk.After(func(c *fstestutil.Call) bool {
			return c.Op == fstestutil.OpRename && c.Path == "certs/"+name+".next"
		}, release)
		f = open("new.synnaxlabs.com")
		Expect(f.CreateCAPair()).To(Succeed())
		Expect(f.CreateNodePairIfStale()).To(Succeed())
		Expect(MustSucceed(f.Loader.LoadCAs())).To(HaveLen(2))
		c, _ := MustSucceed2(f.Loader.LoadNodePair())
		Expect(c.DNSNames).To(ConsistOf("new.synnaxlabs.com"))
	},
		Entry("when it is the CA certificate", "ca.crt"),
		Entry("when it is the node key", "node.key"),
		Entry("when it is the node certificate", "node.crt"),
	)
})
