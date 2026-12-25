// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package auto_test

import (
	"crypto/tls"
	"crypto/x509"
	"net"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/auto"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Auto", func() {
	const day = 24 * time.Hour
	var (
		fs    xfs.FS
		ca    *cert.Factory
		now   time.Time
		hosts []string
	)
	BeforeEach(func() {
		fs = xfs.NewMem()
		now = time.Now()
		hosts = []string{"core-pc", "192.0.2.10"}
		ca = MustSucceed(cert.NewFactory(cert.FactoryConfig{
			FS:      fs,
			KeySize: testutil.SmallKeySize,
			Now:     func() time.Time { return now },
		}))
	})
	open := func() cert.Source {
		GinkgoHelper()
		return MustSucceed(auto.NewSource(auto.Config{
			CA:    ca,
			Host:  "console.example.com",
			Hosts: func() ([]string, error) { return hosts, nil },
		}))
	}
	// get returns the certificate that src presents to a client that says nothing.
	get := func(src cert.Source) *tls.Certificate {
		GinkgoHelper()
		return MustSucceed(src.GetCertificate(&tls.ClientHelloInfo{}))
	}
	expectCovered := func(c *tls.Certificate, hosts ...string) {
		GinkgoHelper()
		for _, h := range hosts {
			Expect(c.Leaf.VerifyHostname(h)).To(Succeed())
		}
	}

	DescribeTable(
		"Should refuse a configuration",
		func(cfg func() auto.Config, message string) {
			Expect(auto.NewSource(cfg())).Error().To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(message)),
			))
		},
		Entry("with no CA", func() auto.Config {
			return auto.Config{Host: "localhost"}
		}, "ca: must be non-nil"),
		Entry("with no host", func() auto.Config {
			return auto.Config{CA: ca}
		}, "host: required"),
	)

	Describe("The hosts of the certificate", func() {
		It(
			"Should cover the listener host, the loopback interfaces, and this computer",
			func() {
				expectCovered(
					get(open()),
					"console.example.com",
					"localhost",
					"127.0.0.1",
					"::1",
					"core-pc",
					"192.0.2.10",
				)
			},
		)

		It("Should read the names and addresses of this computer by default", func() {
			c := get(
				MustSucceed(auto.NewSource(auto.Config{CA: ca, Host: "localhost"})),
			)
			for _, a := range MustSucceed(net.InterfaceAddrs()) {
				ipNet, ok := a.(*net.IPNet)
				Expect(ok).To(BeTrue())
				expectCovered(c, ipNet.IP.String())
			}
			name := MustSucceed(os.Hostname())
			label, _, _ := strings.Cut(name, ".")
			expectCovered(c, name, label, label+".local")
		})

		DescribeTable("Should leave out a name that no DNS record can have",
			func(name string) {
				hosts = []string{name, "core-pc"}
				leaf := get(open()).Leaf
				Expect(leaf.DNSNames).To(
					ConsistOf("console.example.com", "localhost", "core-pc"),
				)
			},
			Entry("with a letter outside ASCII", "b\u00fcro-pc"),
			Entry("with a space", "core pc"),
			Entry("with a symbol", "core$pc"),
			Entry("with an empty label", "core..pc"),
			Entry("with no letters", ""),
			Entry("with a label that is too long", strings.Repeat("a", 64)),
		)

		It("Should sign with what it knows when it cannot read each address", func() {
			src := MustSucceed(auto.NewSource(auto.Config{
				CA:   ca,
				Host: "localhost",
				Hosts: func() ([]string, error) {
					return []string{"core-pc"}, errors.New("no interfaces")
				},
			}))
			expectCovered(get(src), "localhost", "core-pc")
		})
	})

	Describe("The chain of the certificate", func() {
		It("Should end with the CA, which a client can trust alone", func() {
			c := get(open())
			Expect(c.Certificate).To(HaveLen(2))
			onDisk, _ := MustSucceed2(ca.Loader.LoadCAPair())
			Expect(c.Certificate[1]).To(Equal(onDisk.Raw))
			roots := x509.NewCertPool()
			roots.AddCert(MustSucceed(x509.ParseCertificate(c.Certificate[1])))
			MustSucceed(c.Leaf.Verify(
				x509.VerifyOptions{Roots: roots, DNSName: "console.example.com"},
			))
		})
	})

	Describe("A new certificate", func() {
		// expectSameCA expects a new certificate that the CA of the old one signed.
		expectSameCA := func(next, prev *tls.Certificate) {
			GinkgoHelper()
			Expect(next.Certificate[0]).ToNot(Equal(prev.Certificate[0]))
			Expect(next.Certificate[1]).To(Equal(prev.Certificate[1]))
		}
		It("Should not come while the current one is good", func() {
			src := open()
			first := get(src)
			hosts = []string{"another-pc"}
			now = now.Add(300 * day)
			Expect(get(src)).To(BeIdenticalTo(first))
		})

		It("Should come before the current one ends", func() {
			src := open()
			first := get(src)
			now = now.Add(306 * day)
			next := get(src)
			expectSameCA(next, first)
			Expect(
				next.Leaf.NotAfter,
			).To(BeTemporally("~", now.Add(365*day), time.Second))
			Expect(get(src)).To(BeIdenticalTo(next))
		})

		It("Should wait for an hour after the CA could not sign it", func() {
			src := open()
			first := get(src)
			key := ca.Config().CAKeyPath
			Expect(ca.Config().FS.Rename(key, "moved.key")).To(Succeed())
			now = now.Add(306 * day)
			Expect(get(src)).To(BeIdenticalTo(first))
			Expect(ca.Config().FS.Rename("moved.key", key)).To(Succeed())
			now = now.Add(59 * time.Minute)
			Expect(get(src)).To(BeIdenticalTo(first))
			now = now.Add(time.Minute)
			expectSameCA(get(src), first)
		})
	})

	It("Should return the error of the first signature", func() {
		Expect(ca.CreateCAPair()).To(Succeed())
		Expect(ca.Config().FS.Remove(ca.Config().CAKeyPath)).To(Succeed())
		Expect(open().GetCertificate(&tls.ClientHelloInfo{})).Error().
			To(MatchError(os.ErrNotExist))
	})
})
