// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cert_test

import (
	"bytes"
	"encoding/pem"
	"os"
	"path"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

func countPEMBlocks(b []byte) int {
	count := 0
	for {
		block, rest := pem.Decode(b)
		if block == nil {
			return count
		}
		count++
		b = rest
	}
}

func loadCA(l *cert.Loader) error {
	_, _, err := l.LoadCAPair()
	return err
}

func loadNode(l *cert.Loader) error {
	_, _, err := l.LoadNodePair()
	return err
}

var _ = Describe("Loader", func() {
	var fs xfs.FS
	BeforeEach(func() {
		fs = xfs.NewMem()
	})
	// The file of the node certificate also holds the CA that signed it.
	Describe("TrustAnchorsPEM", func() {
		It("Should return both the CA and the node certificate", func() {
			testutil.GenerateCerts(fs)
			l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
			Expect(countPEMBlocks(MustSucceed(l.TrustAnchorsPEM()))).To(Equal(3))
		})

		It("Should return the node certificate when there is no CA", func() {
			testutil.GenerateCerts(fs)
			l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
			def := cert.DefaultLoaderConfig
			Expect(fs.Remove(path.Join(def.CertsDir, def.CACertPath))).To(Succeed())
			Expect(countPEMBlocks(MustSucceed(l.TrustAnchorsPEM()))).To(Equal(2))
		})

		It("Should separate a CA certificate with no trailing newline", func() {
			testutil.GenerateCerts(fs)
			def := cert.DefaultLoaderConfig
			caPath := path.Join(def.CertsDir, def.CACertPath)
			ca := MustSucceed(xfs.ReadFile(fs, caPath))
			Expect(xfs.WriteFile(fs, caPath, bytes.TrimRight(ca, "\n"))).To(Succeed())
			l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
			Expect(countPEMBlocks(MustSucceed(l.TrustAnchorsPEM()))).To(Equal(3))
		})

		It("Should return an error when no certificates exist", func() {
			l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
			Expect(l.TrustAnchorsPEM()).Error().To(MatchError(validate.ErrValidation))
		})
	})

	It("Should load files that start with a byte order mark", func() {
		testutil.GenerateCerts(fs)
		cfg := cert.DefaultLoaderConfig
		for _, name := range []string{cfg.CACertPath, cfg.NodeCertPath, cfg.NodeKeyPath} {
			file := path.Join(cfg.CertsDir, name)
			data := MustSucceed(xfs.ReadFile(fs, file))
			Expect(xfs.WriteFile(fs, file, append([]byte("\ufeff"), data...))).
				To(Succeed())
		}
		l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
		Expect(l.LoadCAs()).To(HaveLen(1))
		Expect(l.LoadNodeTLS()).ToNot(BeNil())
	})

	DescribeTable("Should name the file of a pair that is missing",
		func(name, expected string, load func(*cert.Loader) error) {
			testutil.GenerateCerts(fs)
			Expect(fs.Remove(path.Join(cert.DefaultLoaderConfig.CertsDir, name))).
				To(Succeed())
			l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
			Expect(load(l)).To(And(
				MatchError(os.ErrNotExist),
				MatchError(ContainSubstring(expected)),
			))
		},
		Entry("CA certificate", "ca.crt", "CA certificate not found", loadCA),
		Entry("CA key", "ca.key", "CA private key not found", loadCA),
		Entry("node certificate", "node.crt", "node certificate not found", loadNode),
		Entry("node key", "node.key", "node private key not found", loadNode),
	)

	Describe("ErrInvalid", func() {
		// MatchError uses the standard errors.Is, which does not see a mark.
		beInvalid := MatchError(
			func(err error) bool { return errors.Is(err, cert.ErrInvalid) },
			"cert.ErrInvalid",
		)

		It("Should match when a file is missing", func() {
			l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
			Expect(l.LoadCAs()).Error().To(And(MatchError(os.ErrNotExist), beInvalid))
			Expect(l.LoadNodeTLS()).Error().
				To(And(MatchError(os.ErrNotExist), beInvalid))
		})

		It("Should match when a file is damaged", func() {
			testutil.GenerateCerts(fs)
			cfg := cert.DefaultLoaderConfig
			damaged := []byte(
				"-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n",
			)
			for _, name := range []string{cfg.CACertPath, cfg.NodeCertPath} {
				f := MustSucceed(fs.Open(
					path.Join(cfg.CertsDir, name),
					os.O_CREATE|os.O_TRUNC|os.O_WRONLY,
				))
				Expect(f.Write(damaged)).To(Equal(len(damaged)))
				Expect(f.Close()).To(Succeed())
			}
			l := MustSucceed(cert.NewLoader(cert.LoaderConfig{FS: fs}))
			Expect(l.LoadCAs()).Error().To(beInvalid)
			Expect(l.LoadNodeTLS()).Error().To(beInvalid)
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:    fs,
				Hosts: []string{"localhost"},
			}))
			Expect(f.CreateAll()).To(beInvalid)
		})
	})
})
