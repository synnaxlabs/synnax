// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package file_test

import (
	"crypto/tls"
	"crypto/x509"
	"io"
	"os"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/file"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func leafOf(c *tls.Certificate) *x509.Certificate {
	GinkgoHelper()
	return MustSucceed(x509.ParseCertificate(c.Certificate[0]))
}

func copyFile(fs xfs.FS, from, to string) {
	GinkgoHelper()
	src := MustSucceed(fs.Open(from, os.O_RDONLY))
	data := MustSucceed(io.ReadAll(src))
	Expect(src.Close()).To(Succeed())
	dst := MustSucceed(fs.Open(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC))
	MustSucceed(dst.Write(data))
	Expect(dst.Close()).To(Succeed())
}

func createNodePairIn(fs xfs.FS, dir, host string) {
	GinkgoHelper()
	f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
		FS:       fs,
		CertsDir: dir,
		KeySize:  testutil.SmallKeySize,
		Hosts:    []string{host},
	}))
	Expect(f.CreateCAPair()).To(Succeed())
	Expect(f.CreateNodePair()).To(Succeed())
}

var _ = Describe("File", func() {
	var fs xfs.FS
	BeforeEach(func() { fs = xfs.NewMem() })

	It("Should serve the certificate from disk, and the CA after it", func() {
		testutil.GenerateCerts(fs)
		src := MustSucceed(file.NewSource(
			alamos.Instrumentation{},
			fs,
			"/usr/local/synnax/certs/node.crt",
			"/usr/local/synnax/certs/node.key",
		))
		c := MustSucceed(src.GetCertificate(&tls.ClientHelloInfo{}))
		Expect(c.Certificate).To(HaveLen(2))
	})

	It("Should serve a certificate after a byte order mark", func() {
		createNodePairIn(fs, "a", "hostA")
		for _, name := range []string{"node.crt", "node.key"} {
			data := MustSucceed(xfs.ReadFile(fs, "a/"+name))
			Expect(xfs.WriteFile(fs, name, append([]byte("\ufeff"), data...))).
				To(Succeed())
		}
		src := MustSucceed(
			file.NewSource(alamos.Instrumentation{}, fs, "node.crt", "node.key"),
		)
		leaf := leafOf(MustSucceed(src.GetCertificate(&tls.ClientHelloInfo{})))
		Expect(leaf.DNSNames).To(ContainElement("hostA"))
	})

	It("Should require both a cert and a key", func() {
		Expect(file.NewSource(alamos.Instrumentation{}, fs, "node.crt", "")).
			Error().To(MatchError(ContainSubstring("requires both a cert and a key")))
	})

	Describe("Files that do not load", func() {
		var (
			src  cert.Source
			logs *observer.ObservedLogs
		)
		BeforeEach(func() {
			createNodePairIn(fs, "a", "hostA")
			createNodePairIn(fs, "b", "hostB")
			copyFile(fs, "a/node.crt", "node.crt")
			copyFile(fs, "a/node.key", "node.key")
			var ins alamos.Instrumentation
			ins, logs = ObservedInstrumentation(zap.WarnLevel)
			src = MustSucceed(file.NewSource(ins, fs, "node.crt", "node.key"))
		})
		host := func() string {
			GinkgoHelper()
			return leafOf(MustSucceed(src.GetCertificate(&tls.ClientHelloInfo{}))).
				DNSNames[0]
		}

		It("Should keep the last pair until both files match", func() {
			Expect(host()).To(Equal("hostA"))
			copyFile(fs, "b/node.crt", "node.crt")
			Expect(host()).To(Equal("hostA"))
			copyFile(fs, "b/node.key", "node.key")
			Expect(host()).To(Equal("hostB"))
		})

		It("Should report why it keeps the last pair until the files load", func() {
			reloader, ok := src.(cert.Reloader)
			Expect(ok).To(BeTrue())
			Expect(host()).To(Equal("hostA"))
			Expect(reloader.ReloadError()).To(Succeed())
			copyFile(fs, "b/node.crt", "node.crt")
			Expect(host()).To(Equal("hostA"))
			Expect(reloader.ReloadError()).
				To(MatchError(ContainSubstring("does not match")))
			copyFile(fs, "b/node.key", "node.key")
			Expect(host()).To(Equal("hostB"))
			Expect(reloader.ReloadError()).To(Succeed())
		})

		It("Should keep the last pair while a file is missing", func() {
			Expect(host()).To(Equal("hostA"))
			for _, name := range []string{"node.key", "node.crt"} {
				Expect(fs.Remove(name)).To(Succeed())
				Expect(host()).To(Equal("hostA"))
			}
		})

		It("Should log one warning for each change", func() {
			Expect(host()).To(Equal("hostA"))
			copyFile(fs, "b/node.crt", "node.crt")
			Expect(host()).To(Equal("hostA"))
			Expect(host()).To(Equal("hostA"))
			Expect(logs.All()).To(HaveLen(1))
			Expect(logs.All()[0].Message).To(ContainSubstring("failed to load"))
			Expect(logs.All()[0].ContextMap()).To(And(
				HaveKeyWithValue("cert", "node.crt"),
				HaveKey("expires"),
				HaveKeyWithValue("error", ContainSubstring("does not match")),
			))
			Expect(fs.Remove("node.key")).To(Succeed())
			Expect(host()).To(Equal("hostA"))
			Expect(host()).To(Equal("hostA"))
			Expect(logs.All()).To(HaveLen(2))
		})

		It("Should fail when no pair loaded before", func() {
			copyFile(fs, "b/node.crt", "node.crt")
			Expect(src.GetCertificate(&tls.ClientHelloInfo{})).
				Error().To(MatchError(ContainSubstring("does not match")))
			Expect(logs.All()).To(BeEmpty())
		})
	})

	It("Should reload the certificate when the files change", func() {
		createNodePairIn(fs, "a", "hostA")
		createNodePairIn(fs, "b", "hostB")
		copyFile(fs, "a/node.crt", "node.crt")
		copyFile(fs, "a/node.key", "node.key")
		src := MustSucceed(
			file.NewSource(alamos.Instrumentation{}, fs, "node.crt", "node.key"),
		)
		first := leafOf(MustSucceed(src.GetCertificate(&tls.ClientHelloInfo{})))
		Expect(first.DNSNames).To(ContainElement("hostA"))

		copyFile(fs, "b/node.crt", "node.crt")
		copyFile(fs, "b/node.key", "node.key")
		second := leafOf(MustSucceed(src.GetCertificate(&tls.ClientHelloInfo{})))
		Expect(second.DNSNames).To(ContainElement("hostB"))
	})
})
