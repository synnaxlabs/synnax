// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate_test

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"strings"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Writer", func() {
	var e *env
	BeforeEach(func(ctx SpecContext) { e = newEnv(ctx, telem.Hour) })

	Describe("Create", func() {
		It("Should refuse a key that exists", func(ctx SpecContext) {
			pemText := newCertificate(newKey(), "plant", 24*time.Hour)
			c := e.create(ctx, stored("Plant", pemText), nil)
			again := certificate.Certificate{Variant: certificate.StoredCertificate{
				Base: certificate.Base{Key: c.Base().Key, Name: "Other"},
				Pem:  pemText,
			}}
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Create(ctx, &again, nil)
			})).To(MatchError(validate.ErrValidation))
			Expect(e.retrieve(ctx, c.Base().Key).Base().Name).To(Equal("Plant"))
		})
		It("Should read the details of a stored certificate", func(ctx SpecContext) {
			pemText := newCertificate(newKey(), "plant", 24*time.Hour)
			c := e.create(ctx, stored("Plant", pemText), nil)
			block, _ := pem.Decode([]byte(pemText))
			sum1, sum256 := sha1.Sum(block.Bytes), sha256.Sum256(block.Bytes)
			s := storedOf(e.retrieve(ctx, c.Base().Key))
			Expect(s.Details).To(Equal(certificate.Details{
				Subject:   "CN=plant",
				Issuer:    "CN=plant",
				NotBefore: telem.NewTimeStamp(start.Add(-time.Hour)),
				NotAfter:  telem.NewTimeStamp(start.Add(24 * time.Hour)),
				Sha1:      hex.EncodeToString(sum1[:]),
				Sha256:    hex.EncodeToString(sum256[:]),
			}))
			Expect(s.PrivateKey).To(BeNil())
		})
		It("Should keep only the certificate blocks of the PEM", func(ctx SpecContext) {
			leaf := newCertificate(newKey(), "leaf", time.Hour)
			ca := newCertificate(newKey(), "ca", time.Hour)
			c := e.create(ctx, stored("Plant", "Bag Attributes\n"+leaf+"\n"+ca), nil)
			s := storedOf(e.retrieve(ctx, c.Base().Key))
			Expect(s.Pem).To(Equal(leaf + ca))
			Expect(s.Details.Subject).To(Equal("CN=leaf"))
		})
		It(
			"Should read the leaf of a PEM after a byte order mark",
			func(ctx SpecContext) {
				leaf := newCertificate(newKey(), "leaf", time.Hour)
				ca := newCertificate(newKey(), "ca", time.Hour)
				c := e.create(ctx, stored("Plant", "\uFEFF"+leaf+ca), nil)
				s := storedOf(e.retrieve(ctx, c.Base().Key))
				Expect(s.Pem).To(Equal(leaf + ca))
				Expect(s.Details.Subject).To(Equal("CN=leaf"))
			},
		)
		It("Should save a matching private key as a secret", func(ctx SpecContext) {
			key := newKey()
			c := e.create(
				ctx,
				stored("Plant", newCertificate(key, "a", time.Hour)),
				encodeKey(key),
			)
			secretKey := storedOf(c).PrivateKey
			Expect(secretKey).ToNot(BeNil())
			var s secret.Secret
			Expect(e.secrets.NewRetrieve().
				Where(secret.MatchKeys(*secretKey)).
				Entry(&s).
				Exec(ctx, e.db)).To(Succeed())
			Expect(s.Base().Name).To(Equal("Plant private key"))
			Expect(e.resolveKey(ctx, c)).To(Equal(encodeKey(key)))
		})
		It(
			"Should save a private key PEM after a byte order mark without the mark",
			func(ctx SpecContext) {
				key := newKey()
				bom := append([]byte("\uFEFF"), encodeKey(key)...)
				c := e.create(
					ctx,
					stored("Plant", newCertificate(key, "a", time.Hour)),
					bom,
				)
				Expect(e.resolveKey(ctx, c)).To(Equal(encodeKey(key)))
			},
		)
		DescribeTable("Should accept each PEM private key form",
			func(ctx SpecContext, encode func(*ecdsa.PrivateKey) []byte) {
				key := newKey()
				c := e.create(
					ctx,
					stored("Plant", newCertificate(key, "a", time.Hour)),
					encode(key),
				)
				Expect(e.resolveKey(ctx, c)).To(Equal(encode(key)))
			},
			Entry("PKCS #8", encodeKey),
			Entry("SEC 1", encodeSEC1Key),
			Entry("SEC 1 after EC PARAMETERS", func(key *ecdsa.PrivateKey) []byte {
				GinkgoHelper()
				params := pem.EncodeToMemory(&pem.Block{
					Type:  "EC PARAMETERS",
					Bytes: MustSucceed(asn1.Marshal(oidP256)),
				})
				return append(params, encodeSEC1Key(key)...)
			}),
		)
		It("Should match the private key of a certificate whose names Go refuses",
			func(ctx SpecContext) {
				key := newKey()
				spki := MustSucceed(x509.MarshalPKIXPublicKey(&key.PublicKey))
				pemText := string(pem.EncodeToMemory(&pem.Block{
					Type:  "CERTIFICATE",
					Bytes: newRefusedCertificate(plcName(), spki),
				}))
				c := e.create(ctx, stored("PLC", pemText), encodeKey(key))
				Expect(storedOf(c).Details.Subject).To(Equal("CN=PLC_01"))
				Expect(e.resolveKey(ctx, c)).To(Equal(encodeKey(key)))
			})

		It("Should accept a PKCS #1 RSA private key", func(ctx SpecContext) {
			key := MustSucceed(rsa.GenerateKey(rand.Reader, 2048))
			tmpl := &x509.Certificate{
				SerialNumber: big.NewInt(1),
				Subject:      pkix.Name{CommonName: "rsa"},
				NotBefore:    time.Now().Add(-time.Hour),
				NotAfter:     time.Now().Add(time.Hour),
			}
			der := MustSucceed(
				x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key),
			)
			certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
			keyPEM := pem.EncodeToMemory(&pem.Block{
				Type:  "RSA PRIVATE KEY",
				Bytes: x509.MarshalPKCS1PrivateKey(key),
			})
			c := e.create(ctx, stored("RSA", string(certPEM)), keyPEM)
			Expect(e.resolveKey(ctx, c)).To(Equal(keyPEM))
		})
		// cutEnd returns pemText without its last 60 bytes, so with no END line. A line
		// break keeps the next block on its own line.
		cutEnd := func(pemText string) string { return pemText[:len(pemText)-60] + "\n" }
		DescribeTable("Should refuse a chain that holds a broken block",
			func(ctx SpecContext, chain func(a, b, c string) string) {
				text := chain(
					newCertificate(newKey(), "a", time.Hour),
					newCertificate(newKey(), "b", time.Hour),
					newCertificate(newKey(), "c", time.Hour),
				)
				cert := stored("Plant", text)
				Expect(e.write(ctx, func(w certificate.Writer) error {
					return w.Create(ctx, &cert, nil)
				})).To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring(
						"pem: is damaged or incomplete. Copy the whole certificate again.",
					)),
				))
			},
			Entry("first", func(a, b, c string) string { return cutEnd(a) + b + c }),
			Entry("in the middle", func(a, b, c string) string {
				return a + cutEnd(b) + c
			}),
			Entry("last", func(a, b, c string) string { return a + b + cutEnd(c) }),
			Entry("first, with the next block on its last line",
				func(a, b, c string) string { return a[:len(a)-60] + b + c },
			),
			Entry("first, cut in its BEGIN line", func(_, b, c string) string {
				return "-----BEGIN CERT\n" + b + c
			}),
			Entry("first, with no BEGIN line", func(a, b, c string) string {
				return a[len("-----BEGIN CERTIFICATE-----\n"):] + b + c
			}),
			Entry("first, with no line break after its END line",
				func(a, b, c string) string {
					return strings.TrimSuffix(a, "\n") + b + c
				},
			),
			Entry("first, with CRLF line breaks", func(a, b, c string) string {
				return strings.ReplaceAll(cutEnd(a)+b+c, "\n", "\r\n")
			}),
		)
		It("Should refuse a private key cut before its end in a chain", func(
			ctx SpecContext,
		) {
			c := stored(
				"Plant",
				cutEnd(string(encodeKey(newKey())))+
					newCertificate(newKey(), "a", time.Hour),
			)
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Create(ctx, &c, nil)
			})).To(MatchError(ContainSubstring(
				"pem: contains a private key. Remove it, and keep only certificates.",
			)))
		})
		DescribeTable("Should accept a whole chain with other text",
			func(ctx SpecContext, change func(leaf, ca string) string) {
				leaf := newCertificate(newKey(), "leaf", time.Hour)
				ca := newCertificate(newKey(), "ca", time.Hour)
				c := e.create(ctx, stored("Plant", change(leaf, ca)), nil)
				Expect(storedOf(c).Pem).To(Equal(leaf + ca))
				Expect(storedOf(c).Details.Subject).To(Equal("CN=leaf"))
			},
			Entry("comments around the blocks", func(leaf, ca string) string {
				return "Bag Attributes\n    localKeyID: 01\n" + leaf +
					"\n# -----BEGIN CERTIFICATE----- starts the CA\n" + ca + "end\n"
			}),
			Entry("CRLF line breaks", func(leaf, ca string) string {
				return strings.ReplaceAll(leaf+ca, "\n", "\r\n")
			}),
			Entry("no line break at the end", func(leaf, ca string) string {
				return strings.TrimSuffix(leaf+ca, "\n")
			}),
			Entry("a byte order mark before each block", func(leaf, ca string) string {
				return "\uFEFF" + leaf + "\uFEFF" + ca
			}),
		)
		DescribeTable("Should refuse a whole private key beside a broken block",
			func(ctx SpecContext, text func(key string) string) {
				key := newKey()
				c := stored("Plant", newCertificate(key, "a", time.Hour))
				Expect(e.write(ctx, func(w certificate.Writer) error {
					return w.Create(ctx, &c, []byte(text(string(encodeKey(key)))))
				})).To(MatchError(ContainSubstring(
					"private_key_pem: is damaged or incomplete. " +
						"Copy the whole private key again.",
				)))
			},
			Entry("a cut private key before it", func(key string) string {
				return cutEnd(string(encodeKey(newKey()))) + key
			}),
			Entry("a cut private key after it", func(key string) string {
				return key + cutEnd(string(encodeKey(newKey())))
			}),
			Entry("a cut certificate after it", func(key string) string {
				return key + cutEnd(newCertificate(newKey(), "a", time.Hour))
			}),
		)
		It("Should ignore a private key secret the caller sets", func(ctx SpecContext) {
			planted := uuid.New()
			c := stored("Plant", newCertificate(newKey(), "a", time.Hour))
			variant := storedOf(c)
			variant.PrivateKey = &planted
			c.Variant = variant
			c = e.create(ctx, c, nil)
			Expect(storedOf(c).PrivateKey).To(BeNil())
		})
		DescribeTable(
			"Should reject an invalid stored certificate",
			func(
				ctx SpecContext,
				pemText func() string,
				privateKey func() []byte,
				msg string,
			) {
				c := stored("Plant", pemText())
				Expect(e.write(ctx, func(w certificate.Writer) error {
					return w.Create(ctx, &c, privateKey())
				})).
					To(MatchError(ContainSubstring(msg)))
			},
			Entry(
				"text with no certificate",
				func() string { return "not a certificate" },
				func() []byte { return nil },
				"pem: must be PEM text that starts with -----BEGIN CERTIFICATE-----",
			),
			Entry(
				"a certificate cut before its end",
				func() string { return newCertificate(newKey(), "a", time.Hour)[:200] },
				func() []byte { return nil },
				"pem: is damaged or incomplete. Copy the whole certificate again.",
			),
			Entry(
				"a private key block",
				func() string {
					key := newKey()
					return newCertificate(key, "a", time.Hour) + string(encodeKey(key))
				},
				func() []byte { return nil },
				"pem: contains a private key. Remove it, and keep only certificates.",
			),
			Entry(
				"a block that is not a certificate",
				func() string {
					return newCertificate(newKey(), "a", time.Hour) +
						string(pem.EncodeToMemory(&pem.Block{Type: "X509 CRL"}))
				},
				func() []byte { return nil },
				"pem: contains a block of type X509 CRL. "+
					"Remove it, and keep only certificates.",
			),
			Entry(
				"a block that does not parse",
				func() string {
					return string(pem.EncodeToMemory(&pem.Block{
						Type:  "CERTIFICATE",
						Bytes: []byte("garbage"),
					}))
				},
				func() []byte { return nil },
				"pem: is damaged or incomplete. Copy the whole certificate again.",
			),
			Entry(
				"a private key for another certificate",
				func() string { return newCertificate(newKey(), "a", time.Hour) },
				func() []byte { return encodeKey(newKey()) },
				"private_key_pem: does not match the certificate",
			),
			Entry(
				"a private key for a certificate whose key Go cannot read",
				func() string {
					return string(pem.EncodeToMemory(&pem.Block{
						Type:  "CERTIFICATE",
						Bytes: newRefusedCertificate(plcName(), unreadableKey()),
					}))
				},
				func() []byte { return encodeKey(newKey()) },
				"private_key_pem: does not match the certificate",
			),
			Entry(
				"a private key that is not PEM",
				func() string { return newCertificate(newKey(), "a", time.Hour) },
				func() []byte { return []byte("not a key") },
				"private_key_pem: must be PEM text with a line such as "+
					"-----BEGIN PRIVATE KEY-----",
			),
			Entry(
				"a certificate in place of a private key",
				func() string { return newCertificate(newKey(), "a", time.Hour) },
				func() []byte {
					return []byte(newCertificate(newKey(), "b", time.Hour))
				},
				"private_key_pem: must be PEM text with a line such as "+
					"-----BEGIN PRIVATE KEY-----",
			),
			Entry(
				"a private key of a type Synnax cannot read",
				func() string { return newCertificate(newKey(), "a", time.Hour) },
				func() []byte {
					return pem.EncodeToMemory(&pem.Block{
						Type:  "OPENSSH PRIVATE KEY",
						Bytes: []byte("key"),
					})
				},
				"private_key_pem: is not a supported type. Use an RSA, ECDSA, Ed25519, "+
					"or seed-only ML-DSA key in PKCS #8 format.",
			),
			Entry(
				"a private key cut before its end",
				func() string { return newCertificate(newKey(), "a", time.Hour) },
				func() []byte {
					return encodeKey(newKey())[:60]
				},
				"private_key_pem: is damaged or incomplete. Copy the whole private key again.",
			),
			Entry(
				"a private key with a part of its content missing",
				func() string { return newCertificate(newKey(), "a", time.Hour) },
				func() []byte {
					return pem.EncodeToMemory(&pem.Block{
						Type:  "PRIVATE KEY",
						Bytes: MustSucceed(x509.MarshalPKCS8PrivateKey(newKey()))[:40],
					})
				},
				"private_key_pem: is damaged or incomplete. Copy the whole private key again.",
			),
			Entry(
				"a PKCS #8 private key with a password",
				func() string { return newCertificate(newKey(), "a", time.Hour) },
				func() []byte {
					return pem.EncodeToMemory(&pem.Block{
						Type:  "ENCRYPTED PRIVATE KEY",
						Bytes: []byte("key"),
					})
				},
				"private_key_pem: has a password. Remove the password from the key first.",
			),
			Entry(
				"a PKCS #1 private key with a password",
				func() string { return newCertificate(newKey(), "a", time.Hour) },
				func() []byte {
					return pem.EncodeToMemory(&pem.Block{
						Type: "RSA PRIVATE KEY",
						Headers: map[string]string{
							"Proc-Type": "4,ENCRYPTED",
							"DEK-Info":  "AES-256-CBC,00",
						},
						Bytes: []byte("key"),
					})
				},
				"private_key_pem: has a password. Remove the password from the key first.",
			),
			Entry(
				"a whole private key of an algorithm Go does not know",
				func() string { return newCertificate(newKey(), "a", time.Hour) },
				func() []byte {
					return pem.EncodeToMemory(&pem.Block{
						Type: "PRIVATE KEY",
						Bytes: MustSucceed(asn1.Marshal(struct {
							Version    int
							Algorithm  pkix.AlgorithmIdentifier
							PrivateKey []byte
						}{
							Algorithm: pkix.AlgorithmIdentifier{
								Algorithm: asn1.ObjectIdentifier{
									1,
									2,
									840,
									10040,
									4,
									1,
								},
							},
							PrivateKey: []byte("key"),
						})),
					})
				},
				"private_key_pem: is not a supported type",
			),
			Entry(
				"a private key that cannot sign",
				func() string { return newCertificate(newKey(), "a", time.Hour) },
				func() []byte {
					return pem.EncodeToMemory(&pem.Block{
						Type: "PRIVATE KEY",
						Bytes: MustSucceed(x509.MarshalPKCS8PrivateKey(
							MustSucceed(ecdh.X25519().GenerateKey(rand.Reader)),
						)),
					})
				},
				"private_key_pem: is not a supported type",
			),
		)
		It("Should reject a certificate with no name", func(ctx SpecContext) {
			c := stored("", newCertificate(newKey(), "a", time.Hour))
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Create(ctx, &c, nil)
			})).
				To(MatchError(ContainSubstring("name: required")))
		})
		It("Should reject a certificate with no source", func(ctx SpecContext) {
			c := certificate.Certificate{}
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Create(ctx, &c, nil)
			})).
				To(MatchError(ContainSubstring("source: required")))
		})
		It("Should refuse a file certificate on a rack that does not exist", func(
			ctx SpecContext,
		) {
			c := file("Plant", 9)
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Create(ctx, &c, nil)
			})).To(MatchError(ContainSubstring("rack: rack 9 does not exist")))
		})
		It("Should refuse a file certificate with no rack", func(ctx SpecContext) {
			c := file("Plant", 0)
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Create(ctx, &c, nil)
			})).To(MatchError(ContainSubstring("rack: must be non-zero")))
		})
		DescribeTable("Should reject an invalid file certificate",
			func(
				ctx SpecContext,
				path string,
				keyFile *string,
				privateKey []byte,
				msg string,
			) {
				c := certificate.Certificate{Variant: certificate.FileCertificate{
					Base:           certificate.Base{Name: "Plant"},
					Path:           path,
					Rack:           coreRack,
					PrivateKeyFile: keyFile,
				}}
				Expect(e.write(ctx, func(w certificate.Writer) error {
					return w.Create(ctx, &c, privateKey)
				})).
					To(MatchError(ContainSubstring(msg)))
			},
			Entry("no path", "", nil, nil, "path: required"),
			Entry(
				"a private key",
				"/c.pem",
				nil,
				[]byte("key"),
				"private_key_pem: must be empty for a file certificate",
			),
			Entry(
				"an empty private key file",
				"/c.pem",
				new(""),
				nil,
				"private_key_file: required",
			),
			Entry(
				"a private key file that is a path",
				"/c.pem",
				new("/etc/ssl/private/other.key"),
				nil,
				"private_key_file: must be a filename, not a path",
			),
		)
	})

	Describe("Refresh", func() {
		It("Should save the details and the expiry status of a file certificate",
			func(ctx SpecContext) {
				c := e.create(ctx, file("Plant", coreRack), nil)
				details := certificate.Details{
					Subject:  "CN=plant",
					NotAfter: telem.NewTimeStamp(start.Add(time.Hour)),
				}
				Expect(e.write(ctx, func(w certificate.Writer) error {
					return w.Refresh(ctx, c.Base().Key, details)
				})).To(Succeed())
				Expect(fileOf(e.retrieve(ctx, c.Base().Key)).Details).
					To(Equal(&details))
				Expect(e.expiry(ctx, c.Base().Key).Message).
					To(Equal("Certificate expires soon"))
			},
		)
		It("Should refuse a stored certificate", func(ctx SpecContext) {
			pemText := newCertificate(newKey(), "plant", 24*time.Hour)
			c := e.create(ctx, stored("Plant", pemText), nil)
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Refresh(ctx, c.Base().Key, certificate.Details{})
			})).To(MatchError(ContainSubstring("so the Core reads its details")))
		})
		It("Should return a not found error for a missing key", func(ctx SpecContext) {
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Refresh(ctx, uuid.New(), certificate.Details{})
			})).To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Rename", func() {
		It("Should rename the certificate", func(ctx SpecContext) {
			c := e.create(
				ctx,
				stored("Before", newCertificate(newKey(), "a", time.Hour)),
				nil,
			)
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Rename(ctx, c.Base().Key, "After")
			})).To(Succeed())
			Expect(e.retrieve(ctx, c.Base().Key).Base().Name).To(Equal("After"))
			Expect(e.expiry(ctx, c.Base().Key).Name).To(Equal("After"))
		})
		It("Should rename the private key secret", func(ctx SpecContext) {
			key := newKey()
			c := e.create(
				ctx,
				stored("Before", newCertificate(key, "a", time.Hour)),
				encodeKey(key),
			)
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Rename(ctx, c.Base().Key, "After")
			})).To(Succeed())
			Expect(e.keyName(ctx, c)).To(Equal("After private key"))
		})
		It("Should number the private key secret when another secret has its name",
			func(ctx SpecContext) {
				Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
					return e.secrets.NewWriter(tx).Create(ctx, &secret.Secret{
						Variant: secret.StoredSecret{
							Base: secret.Base{Name: "After private key"},
						},
					}, []byte("abc"))
				})).To(Succeed())
				key := newKey()
				c := e.create(
					ctx,
					stored("Before", newCertificate(key, "a", time.Hour)),
					encodeKey(key),
				)
				Expect(e.write(ctx, func(w certificate.Writer) error {
					return w.Rename(ctx, c.Base().Key, "After")
				})).To(Succeed())
				Expect(e.keyName(ctx, c)).To(Equal("After private key (1)"))
			},
		)
		It("Should rename the private key secret of a certificate with a number",
			func(ctx SpecContext) {
				c := e.createNumbered(ctx, "Before")
				Expect(e.write(ctx, func(w certificate.Writer) error {
					return w.Rename(ctx, c.Base().Key, "After")
				})).To(Succeed())
				Expect(e.keyName(ctx, c)).To(Equal("After private key"))
			},
		)
		It("Should reject an empty name", func(ctx SpecContext) {
			c := e.create(
				ctx,
				stored("Before", newCertificate(newKey(), "a", time.Hour)),
				nil,
			)
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Rename(ctx, c.Base().Key, "")
			})).
				To(MatchError(ContainSubstring("name: required")))
		})
		It("Should return not found for a missing certificate", func(ctx SpecContext) {
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Rename(ctx, uuid.New(), "A")
			})).
				To(MatchError(query.ErrNotFound))
		})
	})

	Describe("Status", func() {
		// warn writes a warning that c owns, as the OPC UA migration does.
		warn := func(ctx SpecContext, c certificate.Certificate) {
			GinkgoHelper()
			st := status.Status[any]{
				Owner:   new(c.ResourceID()),
				Name:    c.Base().Name,
				Time:    telem.Now(),
				Variant: status.VariantWarning,
				Message: "Private key file renamed",
			}
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return e.status.NewWriter(tx).Set(ctx, &st)
			})).To(Succeed())
		}
		It("Should keep the status of a certificate with no details on rename, under "+
			"the new name", func(ctx SpecContext) {
			c := e.create(ctx, file("Plant", coreRack), nil)
			warn(ctx, c)
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Rename(ctx, c.Base().Key, "Line")
			})).To(Succeed())
			st := e.expiry(ctx, c.Base().Key)
			Expect(st.Message).To(Equal("Private key file renamed"))
			Expect(st.Name).To(Equal("Line"))
		})
		It("Should rename a certificate with no details and no status", func(
			ctx SpecContext,
		) {
			c := e.create(ctx, file("Plant", coreRack), nil)
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Rename(ctx, c.Base().Key, "Line")
			})).To(Succeed())
			Expect(e.retrieve(ctx, c.Base().Key).Base().Name).To(Equal("Line"))
		})
	})

	Describe("Delete", func() {
		It(
			"Should delete the certificate, its key, and its status",
			func(ctx SpecContext) {
				key := newKey()
				c := e.create(
					ctx,
					stored("Plant", newCertificate(key, "a", time.Hour)),
					encodeKey(key),
				)
				secretKey := *storedOf(c).PrivateKey
				Expect(e.write(ctx, func(w certificate.Writer) error {
					return w.Delete(ctx, c.Base().Key)
				})).To(Succeed())
				Expect(e.svc.NewRetrieve().
					Where(certificate.MatchKeys(c.Base().Key)).
					Exec(ctx, e.db)).To(MatchError(query.ErrNotFound))
				Expect(e.secrets.NewRetrieve().
					Where(secret.MatchKeys(secretKey)).
					Exec(ctx, e.db)).To(MatchError(query.ErrNotFound))
				var found []status.Status[any]
				Expect(e.status.NewRetrieve[any]().
					Where(status.MatchOwners[any](c.ResourceID())).
					Entries(&found).
					Exec(ctx, e.db)).To(Succeed())
				Expect(found).To(BeEmpty())
			},
		)
		It("Should delete the key of a certificate with a number", func(
			ctx SpecContext,
		) {
			c := e.createNumbered(ctx, "Plant")
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Delete(ctx, c.Base().Key)
			})).To(Succeed())
			Expect(e.secrets.NewRetrieve().
				Where(secret.MatchKeys(*storedOf(c).PrivateKey)).
				Exec(ctx, e.db)).To(MatchError(query.ErrNotFound))
		})
		It("Should delete the key that two certificates share with both", func(
			ctx SpecContext,
		) {
			key := newKey()
			c := e.create(
				ctx,
				stored("Plant", newCertificate(key, "a", time.Hour)),
				encodeKey(key),
			)
			other := e.share(ctx, c, "Plant (1)")
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Delete(ctx, c.Base().Key, other.Base().Key)
			})).To(Succeed())
			Expect(e.secrets.NewRetrieve().
				Where(secret.MatchKeys(*storedOf(c).PrivateKey)).
				Exec(ctx, e.db)).To(MatchError(query.ErrNotFound))
		})
		It("Should delete the file certificates of a rack that is deleted", func(
			ctx SpecContext,
		) {
			c := file("Plant", otherRack)
			variant := fileOf(c)
			variant.Details = &certificate.Details{
				NotAfter: telem.NewTimeStamp(start.Add(time.Hour)),
			}
			c.Variant = variant
			c = e.create(ctx, c, nil)
			kept := e.create(ctx, file("Core", coreRack), nil)
			Expect(e.racks.NewDelete().
				Where(gorp.MatchKeys[rack.Key, *rack.Rack](otherRack)).
				Exec(ctx, e.db)).To(Succeed())
			Expect(e.svc.NewRetrieve().
				Where(certificate.MatchKeys(c.Base().Key)).
				Exec(ctx, e.db)).To(MatchError(query.ErrNotFound))
			var found []status.Status[any]
			Expect(e.status.NewRetrieve[any]().
				Where(status.MatchOwners[any](c.ResourceID())).
				Entries(&found).
				Exec(ctx, e.db)).To(Succeed())
			Expect(found).To(BeEmpty())
			Expect(e.retrieve(ctx, kept.Base().Key).Base().Name).To(Equal("Core"))
		})
		It("Should succeed for a missing certificate", func(ctx SpecContext) {
			Expect(e.write(ctx, func(w certificate.Writer) error {
				return w.Delete(ctx, uuid.New())
			})).To(Succeed())
		})
		It("Should keep the secret service from deleting a key in use",
			func(ctx SpecContext) {
				key := newKey()
				c := e.create(
					ctx,
					stored("Plant", newCertificate(key, "a", time.Hour)),
					encodeKey(key),
				)
				secretKey := *storedOf(c).PrivateKey
				Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
					return e.secrets.NewWriter(tx).Delete(ctx, secretKey)
				})).To(
					MatchError(gorp.RestrictError{
						Target:    gorp.NewTarget("secret", secretKey),
						Holder:    gorp.NewTarget("certificate", c.Base().Key),
						Reference: "private_key",
					}),
				)
			},
		)
	})
})
