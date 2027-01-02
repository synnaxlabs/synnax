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
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	xpem "github.com/synnaxlabs/x/encoding/pem"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func writePEM(fs xfs.FS, p string, b *pem.Block) {
	GinkgoHelper()
	file := MustSucceed(fs.Open(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC))
	Expect(xpem.Write(file, b)).To(Succeed())
	Expect(file.Close()).To(Succeed())
}

var _ = Describe("Factory", func() {
	var fs xfs.FS
	BeforeEach(func() {
		fs = xfs.NewMem()
	})
	Describe("CA Generation", func() {
		It("Should generate a CA and a key", func() {
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:      fs,
				KeySize: testutil.SmallKeySize,
			}))
			Expect(f.CreateCAPair()).To(Succeed())
			c, k := MustSucceed2(f.Loader.LoadCAPair())
			Expect(c).ToNot(BeNil())
			Expect(k).ToNot(BeNil())
			cas := MustSucceed(f.Loader.LoadCAs())
			Expect(cas).To(HaveLen(1))
		})
		It("Should not allow key reuse by default", func() {
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:      fs,
				KeySize: testutil.SmallKeySize,
			}))
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(
				f.CreateCAPair(),
			).To(MatchError(ContainSubstring(
				"already exists, but reuse is not allowed",
			)))
		})
		It("Should reuse the CA and key if they already exist", func() {
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:            fs,
				AllowKeyReuse: new(true),
				KeySize:       testutil.SmallKeySize,
			}))
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateCAPair()).To(Succeed())
		})
		It(
			"Should add one certificate to a CA file on disk when it reuses the key",
			func() {
				f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
					CertsDir:      filepath.Join(GinkgoT().TempDir(), "certs"),
					AllowKeyReuse: new(true),
					KeySize:       testutil.SmallKeySize,
				}))
				Expect(f.CreateCAPair()).To(Succeed())
				first := MustSucceed(f.Loader.LoadCAs())
				Expect(f.CreateCAPair()).To(Succeed())
				cas := MustSucceed(f.Loader.LoadCAs())
				Expect(cas).To(HaveLen(2))
				Expect(cas[0].Equal(first[0])).To(BeTrue())
			},
		)
		It("Should keep the existing CA certificates when a reuse write fails", func() {
			faulty := fstestutil.WrapFaultyFS(fs)
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:            faulty,
				AllowKeyReuse: new(true),
				KeySize:       testutil.SmallKeySize,
			}))
			Expect(f.CreateCAPair()).To(Succeed())
			first := MustSucceed(f.Loader.LoadCAs())
			faulty.SetOptions(fstestutil.WithFailWrite(), fstestutil.WithFailWriteAt())
			Expect(f.CreateCAPair()).To(MatchError(fstestutil.ErrFault))
			faulty.SetOptions()
			cas := MustSucceed(f.Loader.LoadCAs())
			Expect(cas).To(HaveLen(1))
			Expect(cas[0].Equal(first[0])).To(BeTrue())
			Expect(faulty.OpenFiles()).To(BeZero())
		})
		It("Should reuse the key when the CA certificate is missing", func() {
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:            fs,
				AllowKeyReuse: new(true),
				KeySize:       testutil.SmallKeySize,
			}))
			Expect(f.CreateCAPair()).To(Succeed())
			_, before := MustSucceed2(f.Loader.LoadCAPair())
			cfg := f.Config()
			Expect(cfg.FS.Remove(cfg.CACertPath)).To(Succeed())
			Expect(f.CreateCAPair()).To(Succeed())
			_, after := MustSucceed2(f.Loader.LoadCAPair())
			Expect(after).To(Equal(before))
		})
		It("Should return an error when the reused CA key has no PEM data", func() {
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:            fs,
				AllowKeyReuse: new(true),
				KeySize:       testutil.SmallKeySize,
			}))
			cfg := f.Config()
			file := MustSucceed(cfg.FS.Open(cfg.CAKeyPath, os.O_CREATE|os.O_WRONLY))
			Expect(file.Close()).To(Succeed())
			Expect(f.CreateCAPair()).To(MatchError(ContainSubstring(
				"contains no PEM data",
			)))
			Expect(f.CreateCAPairIfMissing()).To(MatchError(ContainSubstring(
				"contains no PEM data",
			)))
		})
		It("Should not replace a CA key without its certificate by default", func() {
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:      fs,
				KeySize: testutil.SmallKeySize,
			}))
			Expect(f.CreateCAPair()).To(Succeed())
			cfg := f.Config()
			Expect(cfg.FS.Remove(cfg.CACertPath)).To(Succeed())
			Expect(f.CreateCAPair()).To(MatchError(ContainSubstring(
				"already exists, but reuse is not allowed",
			)))
		})
	})
	Describe("Permissions", func() {
		It("Should keep the certificates directory and private keys private", func() {
			if runtime.GOOS == "windows" {
				Skip("Windows does not use Unix permission bits")
			}
			dir := filepath.Join(GinkgoT().TempDir(), "certs")
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				CertsDir: dir,
				KeySize:  testutil.SmallKeySize,
				Hosts:    []string{"localhost"},
			}))
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePair()).To(Succeed())
			Expect(MustSucceed(os.Stat(dir)).Mode().Perm()).To(Equal(xfs.UserRWX))
			for _, key := range []string{"ca.key", "node.key"} {
				info := MustSucceed(os.Stat(filepath.Join(dir, key)))
				Expect(info.Mode().Perm()).To(Equal(xfs.UserRW))
			}
		})
	})
	Describe("Validity", func() {
		var (
			now time.Time
			f   *cert.Factory
		)
		BeforeEach(func() {
			now = time.Date(2030, time.March, 1, 12, 0, 0, 0, time.UTC)
			f = MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:      fs,
				KeySize: testutil.SmallKeySize,
				Hosts:   []string{"localhost"},
				Now:     func() time.Time { return now },
			}))
		})
		DescribeTable("Should make a CA that is valid for 20 years",
			func(create func() error) {
				Expect(create()).To(Succeed())
				ca, _ := MustSucceed2(f.Loader.LoadCAPair())
				Expect(ca.NotBefore).To(Equal(now.AddDate(0, 0, -1)))
				Expect(ca.NotAfter).To(Equal(now.AddDate(20, 0, 0)))
			},
			Entry("for a person", func() error { return f.CreateCAPair() }),
			Entry("for the Core", func() error { return f.CreateCAPairIfMissing() }),
		)
		It("Should make a node certificate that is valid for a year", func() {
			Expect(f.CreateAll()).To(Succeed())
			onDisk, _ := MustSucceed2(f.Loader.LoadNodePair())
			inMemory := MustSucceed(f.SignNodeCert([]string{"localhost"})).Leaf
			for _, c := range []*x509.Certificate{onDisk, inMemory} {
				Expect(c.NotBefore).To(Equal(now.AddDate(0, 0, -1)))
				Expect(c.NotAfter).To(Equal(now.AddDate(1, 0, 0)))
			}
		})
		It("Should keep the date of a CA that exists", func() {
			Expect(f.CreateCAPairIfMissing()).To(Succeed())
			first, _ := MustSucceed2(f.Loader.LoadCAPair())
			now = now.AddDate(10, 0, 0)
			Expect(f.CreateCAPairIfMissing()).To(Succeed())
			ca, _ := MustSucceed2(f.Loader.LoadCAPair())
			Expect(ca.Raw).To(Equal(first.Raw))
		})
	})

	Describe("CreateCAPairIfMissing", func() {
		DescribeTable("Should create the pair when the certificate is missing",
			func(reuse bool) {
				f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
					FS:            fs,
					AllowKeyReuse: new(reuse),
					KeySize:       testutil.SmallKeySize,
				}))
				Expect(f.CreateCAPairIfMissing()).To(Succeed())
				cfg := f.Config()
				_, before := MustSucceed2(f.Loader.LoadCAPair())
				Expect(cfg.FS.Remove(cfg.CACertPath)).To(Succeed())
				Expect(f.CreateCAPairIfMissing()).To(Succeed())
				_, after := MustSucceed2(f.Loader.LoadCAPair())
				Expect(reflect.DeepEqual(after, before)).To(Equal(reuse))
			},
			Entry("without key reuse", false),
			Entry("with key reuse", true),
		)
		It("Should leave a certificate without its key untouched", func() {
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:      fs,
				KeySize: testutil.SmallKeySize,
			}))
			Expect(f.CreateCAPairIfMissing()).To(Succeed())
			cfg := f.Config()
			Expect(cfg.FS.Remove(cfg.CAKeyPath)).To(Succeed())
			Expect(f.CreateCAPairIfMissing()).To(Succeed())
			Expect(cfg.FS.Exists(cfg.CAKeyPath)).To(BeFalse())
		})
		It("Should leave an existing pair untouched", func() {
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:      fs,
				KeySize: testutil.SmallKeySize,
			}))
			Expect(f.CreateCAPairIfMissing()).To(Succeed())
			before, _ := MustSucceed2(f.Loader.LoadCAPair())
			Expect(f.CreateCAPairIfMissing()).To(Succeed())
			after, _ := MustSucceed2(f.Loader.LoadCAPair())
			Expect(after.Equal(before)).To(BeTrue())
		})
		It("Should create one pair when called from many goroutines at once", func() {
			for range 10 {
				f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
					FS:      MustSucceed(xfs.Default.Sub(GinkgoT().TempDir())),
					KeySize: testutil.SmallKeySize,
				}))
				var wg sync.WaitGroup
				for range 8 {
					wg.Go(func() {
						defer GinkgoRecover()
						Expect(f.CreateCAPairIfMissing()).To(Succeed())
					})
				}
				wg.Wait()
				Expect(f.Loader.LoadCAPair()).Error().ToNot(HaveOccurred())
				Expect(f.Loader.LoadCAs()).To(HaveLen(1))
			}
		})
	})
	Describe("Node Generation", func() {
		It("Should generate a node certificate and a key", func() {
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:      fs,
				Hosts:   []string{"synnaxlabs.com"},
				KeySize: testutil.SmallKeySize,
			}))
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePair()).To(Succeed())
			c, k := MustSucceed2(f.Loader.LoadNodePair())
			Expect(c).ToNot(BeNil())
			Expect(k).ToNot(BeNil())
			tlsC := MustSucceed(f.Loader.LoadNodeTLS())
			Expect(tlsC).ToNot(BeNil())
		})
		DescribeTable("Should write the CA after the node certificate",
			func(create func(*cert.Factory) error) {
				f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
					FS:      fs,
					Hosts:   []string{"synnaxlabs.com"},
					KeySize: testutil.SmallKeySize,
				}))
				Expect(f.CreateCAPairIfMissing()).To(Succeed())
				Expect(create(f)).To(Succeed())
				node, _ := MustSucceed2(f.Loader.LoadNodePair())
				ca, _ := MustSucceed2(f.Loader.LoadCAPair())
				Expect(MustSucceed(f.Loader.LoadNodeTLS()).Certificate).
					To(Equal([][]byte{node.Raw, ca.Raw}))
			},
			Entry("for a person", (*cert.Factory).CreateNodePair),
			Entry("for the Core", (*cert.Factory).CreateNodePairIfStale),
		)
		It("Should write an IP SAN for each IPv4 and IPv6 host", func() {
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:      fs,
				Hosts:   []string{"::1", "10.0.0.5", "synnaxlabs.com"},
				KeySize: testutil.SmallKeySize,
			}))
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePair()).To(Succeed())
			c, _ := MustSucceed2(f.Loader.LoadNodePair())
			Expect(c.DNSNames).To(ConsistOf("synnaxlabs.com"))
			Expect(c.IPAddresses).To(HaveLen(2))
			Expect(c.IPAddresses[0].Equal(net.ParseIP("::1"))).To(BeTrue())
			Expect(c.IPAddresses[1].Equal(net.ParseIP("10.0.0.5"))).To(BeTrue())
			Expect(c.VerifyHostname("::1")).To(Succeed())
		})
		It("Should fail to generate a node cert and key if no CA is present", func() {
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:      fs,
				KeySize: testutil.SmallKeySize,
			}))
			Expect(f.CreateNodePair()).
				Error().To(MatchError(ContainSubstring("CA certificate not found")))
		})
		It("Should fail is no hosts are provided", func() {
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:      fs,
				KeySize: testutil.SmallKeySize,
			}))
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePair()).
				Error().To(MatchError(ContainSubstring("no hosts provided")))
		})
	})
	Describe("CreateMissing", func() {
		var dir string
		BeforeEach(func() { dir = GinkgoT().TempDir() })
		newFactory := func(dir string, hosts ...string) *cert.Factory {
			GinkgoHelper()
			return MustSucceed(cert.NewFactory(cert.FactoryConfig{
				CertsDir: dir,
				Hosts:    hosts,
				KeySize:  testutil.SmallKeySize,
			}))
		}
		It("Should create both pairs when no file exists", func() {
			f := newFactory(dir, "localhost")
			Expect(f.CreateMissing()).To(Succeed())
			Expect(testutil.ReadDir(dir)).To(HaveLen(4))
			node, _ := MustSucceed2(f.Loader.LoadNodePair())
			ca, _ := MustSucceed2(f.Loader.LoadCAPair())
			Expect(node.CheckSignatureFrom(ca)).To(Succeed())
			Expect(node.VerifyHostname("localhost")).To(Succeed())
		})
		It("Should leave both pairs untouched when each file exists", func() {
			Expect(newFactory(dir, "core.example.com").CreateAll()).To(Succeed())
			before := testutil.ReadDir(dir)
			Expect(newFactory(dir, "localhost").CreateMissing()).To(Succeed())
			Expect(testutil.ReadDir(dir)).To(Equal(before))
		})
		It("Should create only the CA pair beside a node pair", func() {
			testutil.WriteForeignNodePair(dir)
			before := testutil.ReadDir(dir)
			f := newFactory(dir, "localhost")
			Expect(f.CreateMissing()).To(Succeed())
			after := testutil.ReadDir(dir)
			Expect(after).To(HaveLen(4))
			Expect(after).To(HaveKeyWithValue("node.crt", before["node.crt"]))
			Expect(after).To(HaveKeyWithValue("node.key", before["node.key"]))
			MustSucceed2(f.Loader.LoadCAPair())
		})
		DescribeTable("Should change nothing when a pair has only one file",
			func(gone, left string) {
				f := newFactory(dir, "localhost")
				Expect(f.CreateMissing()).To(Succeed())
				Expect(os.Remove(filepath.Join(dir, gone))).To(Succeed())
				before := testutil.ReadDir(dir)
				Expect(f.CreateMissing()).To(And(
					MatchError(
						func(err error) bool { return errors.Is(err, cert.ErrInvalid) },
						"cert.ErrInvalid",
					),
					MatchError(ContainSubstring("has "+left+" but not "+gone)),
				))
				Expect(testutil.ReadDir(dir)).To(Equal(before))
			},
			Entry("the CA certificate", "ca.key", "ca.crt"),
			Entry("the CA key", "ca.crt", "ca.key"),
			Entry("the node certificate", "node.key", "node.crt"),
			Entry("the node key", "node.crt", "node.key"),
		)
	})

	Describe("CreateNodePairIfStale", func() {
		newFactory := func(hosts ...string) *cert.Factory {
			GinkgoHelper()
			return MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:      fs,
				Hosts:   hosts,
				KeySize: testutil.SmallKeySize,
			}))
		}
		serialOf := func(f *cert.Factory) string {
			GinkgoHelper()
			c, _ := MustSucceed2(f.Loader.LoadNodePair())
			return c.SerialNumber.String()
		}
		It("Should create the pair when it does not exist", func() {
			f := newFactory("synnaxlabs.com")
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			c, _ := MustSucceed2(f.Loader.LoadNodePair())
			Expect(c.DNSNames).To(ConsistOf("synnaxlabs.com"))
		})
		It("Should create the pair when only the node key exists", func() {
			f := newFactory("synnaxlabs.com")
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			Expect(fs.Remove(f.Config().AbsoluteNodeCertPath())).To(Succeed())
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			c, _ := MustSucceed2(f.Loader.LoadNodePair())
			Expect(c.DNSNames).To(ConsistOf("synnaxlabs.com"))
		})
		It("Should create the pair when only the node certificate exists", func() {
			f := newFactory("synnaxlabs.com")
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			Expect(fs.Remove(f.Config().AbsoluteNodeKeyPath())).To(Succeed())
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			MustSucceed(f.Loader.LoadNodeTLS())
		})
		It("Should fail on a node certificate it cannot parse", func() {
			f := newFactory("synnaxlabs.com")
			Expect(f.CreateCAPair()).To(Succeed())
			for _, p := range []string{
				f.Config().AbsoluteNodeCertPath(),
				f.Config().AbsoluteNodeKeyPath(),
			} {
				file := MustSucceed(fs.Open(p, os.O_CREATE|os.O_WRONLY))
				MustSucceed(file.Write([]byte("not a certificate")))
				Expect(file.Close()).To(Succeed())
			}
			Expect(f.CreateNodePairIfStale()).
				To(MatchError(ContainSubstring("PEM")))
		})

		It("Should leave a certificate covering every host untouched", func() {
			f := newFactory("synnaxlabs.com")
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			before := serialOf(f)
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			Expect(serialOf(f)).To(Equal(before))
		})
		It("Should replace a certificate missing a configured host", func() {
			f := newFactory("synnaxlabs.com")
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			before := serialOf(f)
			grown := newFactory("synnaxlabs.com", "docs.synnaxlabs.com")
			Expect(grown.CreateNodePairIfStale()).To(Succeed())
			Expect(serialOf(grown)).ToNot(Equal(before))
			c, _ := MustSucceed2(grown.Loader.LoadNodePair())
			Expect(c.DNSNames).To(ConsistOf("synnaxlabs.com", "docs.synnaxlabs.com"))
		})
		It(
			"Should replace a certificate covering none of the configured hosts",
			func() {
				f := newFactory("old.synnaxlabs.com")
				Expect(f.CreateCAPair()).To(Succeed())
				Expect(f.CreateNodePairIfStale()).To(Succeed())
				moved := newFactory("new.synnaxlabs.com")
				Expect(moved.CreateNodePairIfStale()).To(Succeed())
				c, _ := MustSucceed2(moved.Loader.LoadNodePair())
				Expect(c.DNSNames).To(ConsistOf("new.synnaxlabs.com"))
			},
		)
		It("Should keep the existing pair when signing fails", func() {
			f := newFactory("old.synnaxlabs.com")
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			before := serialOf(f)
			Expect(fs.Remove("/usr/local/synnax/certs/ca.key")).To(Succeed())
			moved := newFactory("new.synnaxlabs.com")
			Expect(
				moved.CreateNodePairIfStale(),
			).To(MatchError(ContainSubstring("CA private key not found")))
			Expect(serialOf(f)).To(Equal(before))
			c, _ := MustSucceed2(f.Loader.LoadNodePair())
			Expect(c.DNSNames).To(ConsistOf("old.synnaxlabs.com"))
		})
		It("Should replace the pair despite a leftover from a failed attempt", func() {
			f := newFactory("old.synnaxlabs.com")
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			Expect(fs.Remove("/usr/local/synnax/certs/ca.key")).To(Succeed())
			moved := newFactory("new.synnaxlabs.com")
			Expect(
				moved.CreateNodePairIfStale(),
			).To(MatchError(ContainSubstring("CA private key not found")))
			Expect(fs.Remove("/usr/local/synnax/certs/ca.crt")).To(Succeed())
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(moved.CreateNodePairIfStale()).To(Succeed())
			c, _ := MustSucceed2(moved.Loader.LoadNodePair())
			Expect(c.DNSNames).To(ConsistOf("new.synnaxlabs.com"))
		})
		It("Should keep the certificate chaining to the unchanged CA", func() {
			f := newFactory("synnaxlabs.com")
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			caBefore, _ := MustSucceed2(f.Loader.LoadCAPair())
			grown := newFactory("synnaxlabs.com", "docs.synnaxlabs.com")
			Expect(grown.CreateNodePairIfStale()).To(Succeed())
			caAfter, _ := MustSucceed2(grown.Loader.LoadCAPair())
			Expect(caAfter.SerialNumber).To(Equal(caBefore.SerialNumber))
			c, _ := MustSucceed2(grown.Loader.LoadNodePair())
			Expect(c.AuthorityKeyId).To(Equal(caAfter.SubjectKeyId))
		})
		It("Should replace a certificate whose subject matches the CA's", func() {
			f := newFactory("synnaxlabs.com")
			Expect(f.CreateCAPair()).To(Succeed())
			ca, caKey := MustSucceed2(f.Loader.LoadCAPair())
			nodeKey := MustSucceed(
				f.Config().KeyAlgorithm.GenerateKey(testutil.SmallKeySize),
			)
			b := MustSucceed(x509.CreateCertificate(rand.Reader, &x509.Certificate{
				SerialNumber: big.NewInt(1),
				Subject:      pkix.Name{CommonName: "Synnax CA"},
				NotBefore:    time.Now().Add(-time.Hour),
				NotAfter:     time.Now().Add(time.Hour),
				KeyUsage:     x509.KeyUsageDigitalSignature,
				ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
				DNSNames:     []string{"synnaxlabs.com"},
			}, ca, nodeKey.Public(), caKey))
			writePEM(fs, f.Config().AbsoluteNodeCertPath(), xpem.FromCertBytes(b))
			writePEM(
				fs,
				f.Config().AbsoluteNodeKeyPath(),
				MustSucceed(xpem.FromPrivateKey(nodeKey)),
			)
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			c, _ := MustSucceed2(f.Loader.LoadNodePair())
			Expect(c.Subject.String()).ToNot(Equal(ca.Subject.String()))
			Expect(c.CheckSignatureFrom(ca)).To(Succeed())
		})
		It(
			"Should fail when it cannot replace a certificate another CA signed",
			func() {
				f := newFactory("synnaxlabs.com")
				Expect(f.CreateCAPair()).To(Succeed())
				Expect(f.CreateNodePairIfStale()).To(Succeed())
				before := serialOf(f)
				Expect(fs.Remove(f.Config().AbsoluteCAKeyPath())).To(Succeed())
				Expect(fs.Remove("/usr/local/synnax/certs/ca.crt")).To(Succeed())
				Expect(f.CreateCAPair()).To(Succeed())
				Expect(fs.Remove(f.Config().AbsoluteCAKeyPath())).To(Succeed())
				Expect(f.CreateNodePairIfStale()).To(MatchError(And(
					ContainSubstring("does not chain to the CA"),
					ContainSubstring("Restore the CA key"),
				)))
				Expect(serialOf(f)).To(Equal(before))
			},
		)
		It("Should replace a certificate another CA signed", func() {
			f := newFactory("synnaxlabs.com")
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			Expect(fs.Remove(f.Config().AbsoluteCAKeyPath())).To(Succeed())
			Expect(fs.Remove("/usr/local/synnax/certs/ca.crt")).To(Succeed())
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			ca, _ := MustSucceed2(f.Loader.LoadCAPair())
			c, _ := MustSucceed2(f.Loader.LoadNodePair())
			Expect(c.CheckSignatureFrom(ca)).To(Succeed())
		})
		Describe("A certificate that ends soon", func() {
			// The Core starts again some days after it made the pair.
			var (
				first *cert.Factory
				logs  *observer.ObservedLogs
			)
			restartAfter := func(days int, hosts ...string) *cert.Factory {
				GinkgoHelper()
				var ins alamos.Instrumentation
				ins, logs = ObservedInstrumentation(zap.InfoLevel)
				return MustSucceed(cert.NewFactory(cert.FactoryConfig{
					Instrumentation: ins,
					FS:              fs,
					Hosts:           hosts,
					KeySize:         testutil.SmallKeySize,
					Now:             func() time.Time { return time.Now().AddDate(0, 0, days) },
				}))
			}
			expectKept := func(f *cert.Factory, reason string) {
				GinkgoHelper()
				before, _ := MustSucceed2(first.Loader.LoadNodePair())
				Expect(f.CreateNodePairIfStale()).To(Succeed())
				Expect(serialOf(f)).To(Equal(before.SerialNumber.String()))
				Expect(logs.All()).To(HaveLen(1))
				Expect(logs.All()[0].Level).To(Equal(zap.WarnLevel))
				Expect(logs.All()[0].ContextMap()).To(And(
					HaveKeyWithValue("expires", BeTemporally("==", before.NotAfter)),
					HaveKeyWithValue("error", ContainSubstring(reason)),
				))
			}
			BeforeEach(func() {
				first = newFactory("synnaxlabs.com", "10.0.0.5")
				Expect(first.CreateAll()).To(Succeed())
			})

			DescribeTable("Should renew it for each host that it covers",
				func(days int) {
					ca, _ := MustSucceed2(first.Loader.LoadCAPair())
					f := restartAfter(days, "synnaxlabs.com")
					before := serialOf(f)
					Expect(f.CreateNodePairIfStale()).To(Succeed())
					Expect(serialOf(f)).ToNot(Equal(before))
					served := MustSucceed(f.Loader.LoadNodeTLS())
					// A Console that a person paired finds the same CA in the chain.
					Expect(served.Certificate[1]).To(Equal(ca.Raw))
					// The embedded Driver and the other clients trust the CA.
					roots := x509.NewCertPool()
					roots.AddCert(ca)
					for _, host := range []string{"synnaxlabs.com", "10.0.0.5"} {
						Expect(served.Leaf.Verify(x509.VerifyOptions{
							Roots:       roots,
							DNSName:     host,
							CurrentTime: f.Config().Now(),
						})).To(HaveLen(1))
					}
					Expect(f.CreateNodePairIfStale()).To(Succeed())
					Expect(logs.All()).To(HaveLen(1))
				},
				Entry("before its end", 306),
				Entry("after its end", 400),
			)
			It("Should keep it until then", func() {
				before := serialOf(first)
				Expect(restartAfter(304, "synnaxlabs.com").CreateNodePairIfStale()).
					To(Succeed())
				Expect(serialOf(first)).To(Equal(before))
				Expect(logs.All()).To(BeEmpty())
			})
			It("Should keep it and warn when the CA key is absent", func() {
				Expect(fs.Remove(first.Config().AbsoluteCAKeyPath())).To(Succeed())
				expectKept(restartAfter(306, "synnaxlabs.com"), "ca.key")
			})
			It("Should keep it and warn when the CA key belongs to another CA", func() {
				caPath := "/usr/local/synnax/certs/ca.crt"
				old := MustSucceed(xfs.ReadFile(fs, caPath))
				Expect(fs.Remove(caPath)).To(Succeed())
				Expect(fs.Remove(first.Config().AbsoluteCAKeyPath())).To(Succeed())
				Expect(first.CreateCAPair()).To(Succeed())
				both := append(MustSucceed(xfs.ReadFile(fs, caPath)), old...)
				Expect(xfs.WriteFile(fs, caPath, both)).To(Succeed())
				expectKept(restartAfter(306, "synnaxlabs.com"), "did not sign")
			})
			// A CA from a version before 0.63 is valid for one year.
			signWithCAThatEnds := func(notAfter time.Time) {
				GinkgoHelper()
				cfg := first.Config()
				key := MustSucceed(cfg.KeyAlgorithm.GenerateKey(testutil.SmallKeySize))
				tmpl := &x509.Certificate{
					SerialNumber:          big.NewInt(1),
					Subject:               pkix.Name{CommonName: "Synnax CA"},
					NotBefore:             time.Now().Add(-time.Hour),
					NotAfter:              notAfter,
					KeyUsage:              x509.KeyUsageCertSign,
					BasicConstraintsValid: true,
					IsCA:                  true,
				}
				ca := MustSucceed(
					x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key),
				)
				writePEM(fs, "/usr/local/synnax/certs/ca.crt", xpem.FromCertBytes(ca))
				writePEM(
					fs,
					cfg.AbsoluteCAKeyPath(),
					MustSucceed(xpem.FromPrivateKey(key)),
				)
				Expect(fs.Remove(cfg.AbsoluteNodeCertPath())).To(Succeed())
				Expect(fs.Remove(cfg.AbsoluteNodeKeyPath())).To(Succeed())
				Expect(first.CreateNodePair()).To(Succeed())
			}
			It("Should keep it and warn when the CA does not outlive it", func() {
				signWithCAThatEnds(time.Now().AddDate(0, 0, 364))
				expectKept(restartAfter(306, "synnaxlabs.com"), "Replace the CA")
			})
			It("Should renew it and warn when the CA ends before the new one", func() {
				caEnd := time.Now().AddDate(0, 0, 400)
				signWithCAThatEnds(caEnd)
				f := restartAfter(306, "synnaxlabs.com")
				before := serialOf(f)
				Expect(f.CreateNodePairIfStale()).To(Succeed())
				Expect(serialOf(f)).ToNot(Equal(before))
				Expect(logs.All()).To(HaveLen(1))
				Expect(logs.All()[0].Level).To(Equal(zap.WarnLevel))
				Expect(logs.All()[0].Message).To(ContainSubstring("Replace the CA"))
				Expect(logs.All()[0].ContextMap()).To(HaveKeyWithValue(
					"ca_expires", BeTemporally("~", caEnd, time.Second),
				))
			})
			It("Should keep a certificate that an operator signed with the CA", func() {
				ca, caKey := MustSucceed2(first.Loader.LoadCAPair())
				key := MustSucceed(
					first.Config().KeyAlgorithm.GenerateKey(testutil.SmallKeySize),
				)
				b := MustSucceed(x509.CreateCertificate(rand.Reader, &x509.Certificate{
					SerialNumber: big.NewInt(7),
					Subject:      pkix.Name{CommonName: "synnaxlabs.com"},
					NotBefore:    time.Now().Add(-time.Hour),
					NotAfter:     time.Now().Add(time.Hour),
					DNSNames:     []string{"synnaxlabs.com"},
				}, ca, key.Public(), caKey))
				cfg := first.Config()
				writePEM(fs, cfg.AbsoluteNodeCertPath(), xpem.FromCertBytes(b))
				writePEM(
					fs,
					cfg.AbsoluteNodeKeyPath(),
					MustSucceed(xpem.FromPrivateKey(key)),
				)
				Expect(restartAfter(0, "synnaxlabs.com").CreateNodePairIfStale()).
					To(Succeed())
				Expect(serialOf(first)).To(Equal("7"))
			})
		})
		It("Should keep a chaining certificate when the CA key is absent", func() {
			f := newFactory("synnaxlabs.com")
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			before := serialOf(f)
			Expect(fs.Remove(f.Config().AbsoluteCAKeyPath())).To(Succeed())
			Expect(f.CreateNodePairIfStale()).To(Succeed())
			Expect(serialOf(f)).To(Equal(before))
		})
	})

	Describe("Chain Verification", func() {
		// A leaf whose subject matches its issuer's carries no authority key
		// identifier, and every verifier outside Go reads it as self-signed and stops
		// at depth zero.
		expectChainsToCA := func(f *cert.Factory, leaf *x509.Certificate) {
			GinkgoHelper()
			ca, _ := MustSucceed2(f.Loader.LoadCAPair())
			Expect(leaf.Subject.String()).ToNot(Equal(ca.Subject.String()))
			Expect(leaf.AuthorityKeyId).To(Equal(ca.SubjectKeyId))
			Expect(leaf.AuthorityKeyId).ToNot(BeEmpty())
			roots := x509.NewCertPool()
			roots.AddCert(ca)
			Expect(leaf.Verify(x509.VerifyOptions{
				Roots:     roots,
				DNSName:   "synnaxlabs.com",
				KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			})).Error().ToNot(HaveOccurred())
		}
		It("Should chain a node certificate on disk to the CA", func() {
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:      fs,
				Hosts:   []string{"synnaxlabs.com"},
				KeySize: testutil.SmallKeySize,
			}))
			Expect(f.CreateCAPair()).To(Succeed())
			Expect(f.CreateNodePair()).To(Succeed())
			c, _ := MustSucceed2(f.Loader.LoadNodePair())
			expectChainsToCA(f, c)
		})
		It("Should chain an in-memory node certificate to the CA", func() {
			f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
				FS:      fs,
				KeySize: testutil.SmallKeySize,
			}))
			Expect(f.CreateCAPair()).To(Succeed())
			tlsC := MustSucceed(f.SignNodeCert([]string{"synnaxlabs.com"}))
			expectChainsToCA(f, MustSucceed(x509.ParseCertificate(tlsC.Certificate[0])))
		})
		// Each node key is RSA, so these entries also show that the CA key decides.
		DescribeTable("Should sign with the algorithm that fits an existing CA key",
			func(
				newKey func() (crypto.Signer, error),
				caAlgo, expected x509.SignatureAlgorithm,
			) {
				f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
					FS:      fs,
					Hosts:   []string{"synnaxlabs.com"},
					KeySize: testutil.SmallKeySize,
				}))
				key := MustSucceed(newKey())
				tmpl := &x509.Certificate{
					SerialNumber:          big.NewInt(1),
					Subject:               pkix.Name{CommonName: "Synnax CA"},
					NotBefore:             time.Now().Add(-time.Hour),
					NotAfter:              time.Now().Add(time.Hour),
					KeyUsage:              x509.KeyUsageCertSign,
					BasicConstraintsValid: true,
					IsCA:                  true,
					SignatureAlgorithm:    caAlgo,
				}
				ca := MustSucceed(
					x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key),
				)
				cfg := f.Config()
				writePEM(cfg.FS, cfg.CACertPath, xpem.FromCertBytes(ca))
				writePEM(
					cfg.FS,
					cfg.CAKeyPath,
					MustSucceed(xpem.FromPrivateKey(key)),
				)
				Expect(f.CreateAll()).To(Succeed())
				after, _ := MustSucceed2(f.Loader.LoadCAPair())
				Expect(after.Raw).To(Equal(ca))
				onDisk, _ := MustSucceed2(f.Loader.LoadNodePair())
				inMemory := MustSucceed(f.SignNodeCert([]string{"synnaxlabs.com"})).Leaf
				for _, c := range []*x509.Certificate{onDisk, inMemory} {
					Expect(c.PublicKeyAlgorithm).To(Equal(x509.RSA))
					Expect(c.SignatureAlgorithm).To(Equal(expected))
					expectChainsToCA(f, c)
				}
			},
			Entry("RSA, signed with SHA-256 by an earlier version",
				func() (crypto.Signer, error) {
					return rsa.GenerateKey(rand.Reader, 2048)
				}, x509.SHA256WithRSA, x509.SHA384WithRSA),
			Entry("ECDSA P-256", func() (crypto.Signer, error) {
				return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			}, x509.ECDSAWithSHA256, x509.ECDSAWithSHA256),
			Entry("ECDSA P-384", func() (crypto.Signer, error) {
				return ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
			}, x509.ECDSAWithSHA384, x509.ECDSAWithSHA384),
			Entry("ECDSA P-521", func() (crypto.Signer, error) {
				return ecdsa.GenerateKey(elliptic.P521(), rand.Reader)
			}, x509.ECDSAWithSHA512, x509.ECDSAWithSHA512),
			Entry("Ed25519", func() (crypto.Signer, error) {
				_, key, err := ed25519.GenerateKey(rand.Reader)
				return key, err
			}, x509.PureEd25519, x509.PureEd25519),
		)
	})
})

func rsaBits(k any) int {
	GinkgoHelper()
	rsaKey, ok := k.(*rsa.PrivateKey)
	Expect(ok).To(BeTrue())
	return rsaKey.N.BitLen()
}

var _ = Describe("DefaultFactoryConfig", func() {
	It("Should return a new value on each call", func() {
		first := cert.DefaultFactoryConfig()
		*first.AllowKeyReuse = true
		Expect(*cert.DefaultFactoryConfig().AllowKeyReuse).To(BeFalse())
	})
	It("Should make RSA-3072 keys for a new CA and node certificate", func() {
		f := MustSucceed(cert.NewFactory(cert.FactoryConfig{
			FS:    xfs.NewMem(),
			Hosts: []string{"synnaxlabs.com"},
		}))
		Expect(f.Config().KeyAlgorithm).To(Equal(cert.KeyAlgorithmRSA))
		Expect(f.Config().KeySize).To(Equal(3072))
		Expect(f.CreateAll()).To(Succeed())
		_, caKey := MustSucceed2(f.Loader.LoadCAPair())
		Expect(rsaBits(caKey)).To(Equal(3072))
		_, nodeKey := MustSucceed2(f.Loader.LoadNodePair())
		Expect(rsaBits(nodeKey)).To(Equal(3072))
	})
	It("Should make an RSA-3072 key for an in-memory node certificate", func() {
		f := MustSucceed(cert.NewFactory(cert.FactoryConfig{FS: xfs.NewMem()}))
		Expect(f.CreateCAPair()).To(Succeed())
		tlsC := MustSucceed(f.SignNodeCert([]string{"synnaxlabs.com"}))
		Expect(rsaBits(tlsC.PrivateKey)).To(Equal(3072))
	})
	It("Should keep and serve existing RSA-2048 certificate files", func() {
		fs := xfs.NewMem()
		hosts := []string{"synnaxlabs.com"}
		old := MustSucceed(cert.NewFactory(cert.FactoryConfig{
			FS:      fs,
			Hosts:   hosts,
			KeySize: 2048,
		}))
		Expect(old.CreateAll()).To(Succeed())
		caBefore, _ := MustSucceed2(old.Loader.LoadCAPair())
		nodeBefore, _ := MustSucceed2(old.Loader.LoadNodePair())
		f := MustSucceed(cert.NewFactory(cert.FactoryConfig{FS: fs, Hosts: hosts}))
		Expect(f.CreateAll()).To(Succeed())
		caAfter, caKey := MustSucceed2(f.Loader.LoadCAPair())
		Expect(caAfter.Equal(caBefore)).To(BeTrue())
		Expect(rsaBits(caKey)).To(Equal(2048))
		nodeAfter, nodeKey := MustSucceed2(f.Loader.LoadNodePair())
		Expect(nodeAfter.Equal(nodeBefore)).To(BeTrue())
		Expect(rsaBits(nodeKey)).To(Equal(2048))
		tlsC := MustSucceed(f.Loader.LoadNodeTLS())
		Expect(rsaBits(tlsC.PrivateKey)).To(Equal(2048))
	})
})
