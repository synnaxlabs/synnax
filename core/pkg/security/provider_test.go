// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package security_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/security"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/synnax/pkg/security/cert/file"
	"github.com/synnaxlabs/synnax/pkg/security/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

// errSource is a cert.Source whose certificate load always fails.
type errSource struct{}

func (errSource) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return nil, errors.New("source failed")
}

// staticSource is a cert.Source serving a fixed certificate.
type staticSource struct{ c tls.Certificate }

func (s staticSource) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return &s.c, nil
}

// generateChain builds a three-tier chain: a self-signed root, an intermediate it
// signs, and a leaf for host the intermediate signs. It returns the root PEM, the
// leaf-plus-intermediate chain PEM, and the leaf key PEM.
func generateChain(host string) (rootPEM, chainPEM, keyPEM []byte) {
	GinkgoHelper()
	template := func(serial int64, cn string, ca bool) *x509.Certificate {
		return &x509.Certificate{
			SerialNumber:          big.NewInt(serial),
			Subject:               pkix.Name{CommonName: cn},
			NotBefore:             time.Now().Add(-time.Hour),
			NotAfter:              time.Now().Add(time.Hour),
			IsCA:                  ca,
			BasicConstraintsValid: true,
			KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		}
	}
	newKey := func() *rsa.PrivateKey {
		GinkgoHelper()
		key, ok := MustSucceed(
			cert.KeyAlgorithmRSA.GenerateKey(testutil.SmallKeySize),
		).(*rsa.PrivateKey)
		Expect(ok).To(BeTrue())
		return key
	}
	rootKey := newKey()
	rootT := template(1, "Test Root", true)
	rootDER := MustSucceed(
		x509.CreateCertificate(rand.Reader, rootT, rootT, &rootKey.PublicKey, rootKey),
	)
	root := MustSucceed(x509.ParseCertificate(rootDER))
	interKey := newKey()
	interT := template(2, "Test Intermediate", true)
	interDER := MustSucceed(
		x509.CreateCertificate(rand.Reader, interT, root, &interKey.PublicKey, rootKey),
	)
	inter := MustSucceed(x509.ParseCertificate(interDER))
	leafKey := newKey()
	leafT := template(3, "Test Leaf", false)
	leafT.DNSNames = []string{host}
	leafDER := MustSucceed(
		x509.CreateCertificate(rand.Reader, leafT, inter, &leafKey.PublicKey, interKey),
	)
	encode := func(der []byte) []byte {
		return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	}
	rootPEM = encode(rootDER)
	chainPEM = append(encode(leafDER), encode(interDER)...)
	keyPEM = pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(leafKey),
	})
	return rootPEM, chainPEM, keyPEM
}

// writeFile writes data to path on fs, creating the file.
func writeFile(fs xfs.FS, path string, data []byte) {
	GinkgoHelper()
	f := MustSucceed(fs.Open(path, os.O_CREATE|os.O_WRONLY))
	MustSucceed(f.Write(data))
	Expect(f.Close()).To(Succeed())
}

// invalidCert matches cert.ErrInvalid. MatchError uses the standard errors.Is, which
// does not see a mark.
func invalidCert(err error) bool { return errors.Is(err, cert.ErrInvalid) }

var _ = Describe("OtelProvider", func() {
	Describe("Secure", func() {
		Describe("TLS Properties", func() {
			It("Should load and return the correct TLS configuration", func() {
				fs := xfs.NewMem()
				testutil.GenerateCerts(fs)
				prov := MustSucceed(security.NewProvider(security.ProviderConfig{
					FS:       fs,
					Insecure: new(false),
				}))
				src := MustSucceed(file.NewSource(
					alamos.Instrumentation{},
					fs,
					"/usr/local/synnax/certs/node.crt",
					"/usr/local/synnax/certs/node.key",
				))
				config := prov.TLSConfigFor(src)
				Expect(config).ToNot(BeNil())
				Expect(config.GetCertificate).ToNot(BeNil())
				c := MustSucceed(config.GetCertificate(&tls.ClientHelloInfo{}))
				Expect(c.Certificate).To(HaveLen(2))
				Expect(config.RootCAs).ToNot(BeNil())
				Expect(config.ClientAuth).To(Equal(tls.NoClientCert))
				Expect(config.MinVersion).To(Equal(uint16(tls.VersionTLS13)))
				Expect(config.ClientCAs).ToNot(BeNil())
			})
			It("Should not need a node certificate", func() {
				prov := MustSucceed(security.NewProvider(security.ProviderConfig{
					FS:       xfs.NewMem(),
					Insecure: new(false),
				}))
				Expect(prov.TLSConfigFor(errSource{})).ToNot(BeNil())
			})
		})
		Describe("VerifyCertHost", func() {
			It("Should accept a certificate valid for the host", func() {
				fs := xfs.NewMem()
				testutil.GenerateCerts(fs)
				prov := MustSucceed(security.NewProvider(security.ProviderConfig{
					FS:       fs,
					Insecure: new(false),
				}))
				src := MustSucceed(file.NewSource(
					alamos.Instrumentation{},
					fs,
					"/usr/local/synnax/certs/node.crt",
					"/usr/local/synnax/certs/node.key",
				))
				Expect(prov.VerifyCertHost(src, "localhost")).To(Succeed())
			})
			It("Should reject a certificate that is not valid for the host", func() {
				fs := xfs.NewMem()
				testutil.GenerateCerts(fs)
				prov := MustSucceed(security.NewProvider(security.ProviderConfig{
					FS:       fs,
					Insecure: new(false),
				}))
				src := MustSucceed(file.NewSource(
					alamos.Instrumentation{},
					fs,
					"/usr/local/synnax/certs/node.crt",
					"/usr/local/synnax/certs/node.key",
				))
				Expect(prov.VerifyCertHost(src, "other-host")).To(And(
					MatchError(ContainSubstring("not other-host")),
					MatchError(invalidCert, "cert.ErrInvalid"),
				))
			})
			It("Should accept a certificate an unrelated CA signed", func() {
				fs := xfs.NewMem()
				testutil.GenerateCerts(fs)
				prov := MustSucceed(security.NewProvider(security.ProviderConfig{
					FS:       fs,
					Insecure: new(false),
				}))
				foreignFS := xfs.NewMem()
				testutil.GenerateCerts(foreignFS)
				foreign := MustSucceed(file.NewSource(
					alamos.Instrumentation{},
					foreignFS,
					"/usr/local/synnax/certs/node.crt",
					"/usr/local/synnax/certs/node.key",
				))
				Expect(prov.VerifyCertHost(foreign, "localhost")).To(Succeed())
			})
			It("Should surface a certificate source failure", func() {
				fs := xfs.NewMem()
				testutil.GenerateCerts(fs)
				prov := MustSucceed(security.NewProvider(security.ProviderConfig{
					FS:       fs,
					Insecure: new(false),
				}))
				Expect(prov.VerifyCertHost(errSource{}, "localhost")).
					To(MatchError(ContainSubstring("source failed")))
			})
			It("Should fail on a leaf certificate that does not parse", func() {
				fs := xfs.NewMem()
				testutil.GenerateCerts(fs)
				prov := MustSucceed(security.NewProvider(security.ProviderConfig{
					FS:       fs,
					Insecure: new(false),
				}))
				src := staticSource{c: tls.Certificate{Certificate: [][]byte{{0x01}}}}
				Expect(prov.VerifyCertHost(src, "localhost")).
					To(MatchError(ContainSubstring("x509")))
			})
			It(
				"Should fail on an intermediate certificate that does not parse",
				func() {
					fs := xfs.NewMem()
					testutil.GenerateCerts(fs)
					prov := MustSucceed(security.NewProvider(security.ProviderConfig{
						FS:       fs,
						Insecure: new(false),
					}))
					rootPEM, _, _ := generateChain("localhost")
					block, _ := pem.Decode(rootPEM)
					src := staticSource{c: tls.Certificate{
						Certificate: [][]byte{block.Bytes, {0x01}},
					}}
					Expect(prov.VerifyCertHost(src, "localhost")).
						To(MatchError(ContainSubstring("x509")))
				},
			)
		})
		Describe("VerifyCertTrustAnchors", func() {
			It("Should accept a certificate the Core CA signed", func() {
				fs := xfs.NewMem()
				testutil.GenerateCerts(fs)
				prov := MustSucceed(security.NewProvider(security.ProviderConfig{
					FS:       fs,
					Insecure: new(false),
				}))
				src := MustSucceed(file.NewSource(
					alamos.Instrumentation{},
					fs,
					"/usr/local/synnax/certs/node.crt",
					"/usr/local/synnax/certs/node.key",
				))
				Expect(prov.VerifyCertTrustAnchors(src)).To(Succeed())
			})
			It("Should accept the node certificate when its CA is absent", func() {
				fs := xfs.NewMem()
				testutil.GenerateCerts(fs)
				prov := MustSucceed(security.NewProvider(security.ProviderConfig{
					FS: fs, CACertPath: "absent.crt",
					Insecure: new(false),
				}))
				src := MustSucceed(file.NewSource(
					alamos.Instrumentation{},
					fs,
					"/usr/local/synnax/certs/node.crt",
					"/usr/local/synnax/certs/node.key",
				))
				Expect(prov.VerifyCertTrustAnchors(src)).To(Succeed())
			})
			It("Should reject a certificate outside the trust anchors", func() {
				fs := xfs.NewMem()
				testutil.GenerateCerts(fs)
				prov := MustSucceed(security.NewProvider(security.ProviderConfig{
					FS:       fs,
					Insecure: new(false),
				}))
				foreignFS := xfs.NewMem()
				testutil.GenerateCerts(foreignFS)
				foreign := MustSucceed(file.NewSource(
					alamos.Instrumentation{},
					foreignFS,
					"/usr/local/synnax/certs/node.crt",
					"/usr/local/synnax/certs/node.key",
				))
				Expect(prov.VerifyCertTrustAnchors(foreign)).To(And(
					MatchError(ContainSubstring(
						"certificate signed by unknown authority",
					)),
					MatchError(invalidCert, "cert.ErrInvalid"),
				))
			})
			It("Should verify a chain through a presented intermediate", func() {
				fs := xfs.NewMem()
				testutil.GenerateCerts(fs)
				rootPEM, chainPEM, keyPEM := generateChain("localhost")
				writeFile(fs, "/usr/local/synnax/certs/root.crt", rootPEM)
				writeFile(fs, "/usr/local/synnax/certs/chain.crt", chainPEM)
				writeFile(fs, "/usr/local/synnax/certs/chain.key", keyPEM)
				prov := MustSucceed(security.NewProvider(security.ProviderConfig{
					FS: fs, CACertPath: "root.crt",
					Insecure: new(false),
				}))
				src := MustSucceed(file.NewSource(
					alamos.Instrumentation{},
					fs,
					"/usr/local/synnax/certs/chain.crt",
					"/usr/local/synnax/certs/chain.key",
				))
				Expect(prov.VerifyCertTrustAnchors(src)).To(Succeed())
			})
			DescribeTable("Should accept a chain that uses ML-DSA",
				func(caAlgorithm, nodeAlgorithm cert.KeyAlgorithm) {
					fs := xfs.NewMem()
					newFactory := func(a cert.KeyAlgorithm) *cert.Factory {
						GinkgoHelper()
						return MustSucceed(cert.NewFactory(cert.FactoryConfig{
							FS:           fs,
							KeySize:      testutil.SmallKeySize,
							KeyAlgorithm: a,
							Hosts:        []string{"localhost"},
						}))
					}
					Expect(newFactory(caAlgorithm).CreateCAPair()).To(Succeed())
					Expect(newFactory(nodeAlgorithm).CreateNodePair()).To(Succeed())
					prov := MustSucceed(security.NewProvider(security.ProviderConfig{
						FS:       fs,
						Insecure: new(false),
					}))
					src := MustSucceed(file.NewSource(
						alamos.Instrumentation{},
						fs,
						"/usr/local/synnax/certs/node.crt",
						"/usr/local/synnax/certs/node.key",
					))
					Expect(prov.VerifyCertTrustAnchors(src)).To(Succeed())
				},
				Entry(
					"ML-DSA key and signature",
					cert.KeyAlgorithmMLDSA65,
					cert.KeyAlgorithmMLDSA65,
				),
				Entry(
					"RSA key signed by an ML-DSA CA",
					cert.KeyAlgorithmMLDSA65,
					cert.KeyAlgorithmRSA,
				),
				Entry(
					"ML-DSA key signed by an RSA CA",
					cert.KeyAlgorithmRSA,
					cert.KeyAlgorithmMLDSA65,
				),
			)
			It("Should surface a certificate source failure", func() {
				fs := xfs.NewMem()
				testutil.GenerateCerts(fs)
				prov := MustSucceed(security.NewProvider(security.ProviderConfig{
					FS:       fs,
					Insecure: new(false),
				}))
				Expect(prov.VerifyCertTrustAnchors(errSource{})).
					To(MatchError(ContainSubstring("source failed")))
			})
		})
	})
	Describe("Insecure", func() {
		Describe("TLS Properties", func() {
			It("Should return an empty TLS configuration", func() {
				prov := MustSucceed(security.NewProvider(security.ProviderConfig{
					Insecure: new(true),
				}))
				Expect(prov.TLSConfigFor(nil)).To(BeNil())
			})
		})
		Describe("Certificate Verification", func() {
			It("Should be a no-op", func() {
				prov := MustSucceed(security.NewProvider(security.ProviderConfig{
					Insecure: new(true),
				}))
				Expect(prov.VerifyCertHost(nil, "")).To(Succeed())
				Expect(prov.VerifyCertTrustAnchors(nil)).To(Succeed())
				prov.WarnCertificate(nil)
			})
		})
	})
})
