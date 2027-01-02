// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package certificate_test

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	certfile "github.com/synnaxlabs/synnax/pkg/security/cert/file"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	v0 "github.com/synnaxlabs/synnax/pkg/service/certificate/versions/v0"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/secret/grant"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/filter"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"golang.org/x/crypto/cryptobyte"
	casn1 "golang.org/x/crypto/cryptobyte/asn1"
)

var start = time.Date(2026, time.November, 3, 12, 0, 0, 0, time.UTC)

// coreRack is the Core's rack in each env, and otherRack is another rack.
const (
	coreRack  rack.Key = 1
	otherRack rack.Key = 2
)

// env is a certificate service and the services it needs, on one in-memory DB, with a
// clock that each spec controls. The DB holds coreRack and otherRack.
type env struct {
	db      *gorp.DB
	racks   *gorp.Table[rack.Key, *rack.Rack]
	secrets *secret.Service
	status  *status.Service
	svc     *certificate.Service
	stop    func()
	now     atomic.Int64
}

func newEnv(
	ctx SpecContext,
	interval telem.TimeSpan,
	cfgs ...certificate.ServiceConfig,
) *env {
	GinkgoHelper()
	e := newStore(ctx)
	e.open(ctx, interval, cfgs...)
	return e
}

// newStore returns an env with the services that a certificate service needs, and no
// certificate service. Each of secretCfgs overrides the config of the secret service.
func newStore(ctx SpecContext, secretCfgs ...secret.ServiceConfig) *env {
	GinkgoHelper()
	e := &env{}
	e.now.Store(int64(telem.NewTimeStamp(start)))
	e.db = DeferClose(gorp.Wrap(memkv.New()))
	StartRun(e.db.Run)
	e.status = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: e.db}))
	e.racks = MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[rack.Key, *rack.Rack]{
		DB:   e.db,
		Name: "rack",
	}))
	for _, k := range []rack.Key{coreRack, otherRack} {
		Expect(e.racks.NewCreate().
			Entry(&rack.Rack{Key: k, Name: "Rack"}).
			Exec(ctx, e.db)).To(Succeed())
	}
	grants := MustOpen(grant.OpenService(ctx, grant.ServiceConfig{DB: e.db}))
	e.secrets = MustOpen(secret.OpenService(ctx, append([]secret.ServiceConfig{{
		DB:            e.db,
		Grant:         grants,
		Now:           e.clock,
		EncryptionKey: secret.NewEncryptionKey(),
		Rack:          coreRack,
	}}, secretCfgs...)...))
	return e
}

// open opens and runs the certificate service of e, which updates expiry statuses each
// interval. Each of cfgs overrides the default config.
func (e *env) open(
	ctx SpecContext,
	interval telem.TimeSpan,
	cfgs ...certificate.ServiceConfig,
) {
	GinkgoHelper()
	e.svc = MustOpen(certificate.OpenService(ctx, append([]certificate.ServiceConfig{{
		DB:                  e.db,
		Secret:              e.secrets,
		Status:              e.status,
		Now:                 e.clock,
		HostKey:             1,
		ExpiryCheckInterval: interval,
		Rack:                coreRack,
	}}, cfgs...)...))
	e.stop = StartRun(e.svc.Run)
}

func (e *env) clock() telem.TimeStamp { return telem.TimeStamp(e.now.Load()) }

func (e *env) advance(span telem.TimeSpan) { e.now.Add(int64(span)) }

// own returns the statuses of the certificates that node 1 presents, by key.
func (e *env) own(ctx SpecContext) map[status.Key]status.Status[any] {
	GinkgoHelper()
	var found []status.Status[any]
	Expect(e.status.NewRetrieve[any]().
		WherePrefix("node:1:certificate:").
		Entries(&found).
		Exec(ctx, e.db)).To(Succeed())
	return lo.SliceToMap(
		found,
		func(s status.Status[any]) (status.Key, status.Status[any]) {
			return s.Key, s
		},
	)
}

// setOwn writes a "Certificate valid" status with key, as a check of the certificates
// that node 1 presents writes it.
func (e *env) setOwn(ctx SpecContext, key status.Key) {
	GinkgoHelper()
	Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
		return e.status.NewWriter(tx).Set(ctx, &status.Status[any]{
			Key:     key,
			Name:    "Certificate",
			Time:    telem.Now(),
			Variant: status.VariantSuccess,
			Message: "Certificate valid",
		})
	})).To(Succeed())
}

// writeListener writes a certificate that expires after lifetime, and its key, to
// node.crt and node.key in dir. A file source reloads them when modified changes.
func writeListener(dir string, lifetime time.Duration, modified time.Time) {
	GinkgoHelper()
	key := newKey()
	for name, data := range map[string][]byte{
		"node.crt": []byte(newCertificate(key, "localhost", lifetime)),
		"node.key": encodeKey(key),
	} {
		path := filepath.Join(dir, name)
		Expect(os.WriteFile(path, data, 0o600)).To(Succeed())
		Expect(os.Chtimes(path, modified, modified)).To(Succeed())
	}
}

// fingerprint returns the SHA-256 fingerprint of the PEM certificate, in hex.
func fingerprint(pemText string) string {
	GinkgoHelper()
	block, _ := pem.Decode([]byte(pemText))
	sum := sha256.Sum256(block.Bytes)
	return hex.EncodeToString(sum[:])
}

func newKey() *ecdsa.PrivateKey {
	GinkgoHelper()
	return newCurveKey(elliptic.P256())
}

func newCurveKey(curve elliptic.Curve) *ecdsa.PrivateKey {
	GinkgoHelper()
	return MustSucceed(ecdsa.GenerateKey(curve, rand.Reader))
}

// newCA returns a self-signed CA certificate for key, valid for a year from the start
// of each spec, and its PEM.
func newCA(key crypto.Signer) (*x509.Certificate, string) {
	GinkgoHelper()
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "CA"},
		NotBefore:             start.Add(-time.Hour),
		NotAfter:              start.Add(365 * 24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der := MustSucceed(
		x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key),
	)
	return MustSucceed(x509.ParseCertificate(der)),
		string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

// newChain returns a PEM chain, leaf first, of a certificate for leafKey that ca
// issues with caKey, and ca.
func newChain(
	ca *x509.Certificate,
	caPEM string,
	caKey crypto.Signer,
	leafKey crypto.Signer,
) string {
	GinkgoHelper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		NotBefore:    start.Add(-time.Hour),
		NotAfter:     start.Add(365 * 24 * time.Hour),
	}
	der := MustSucceed(
		x509.CreateCertificate(rand.Reader, tmpl, ca, leafKey.Public(), caKey),
	)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})) +
		caPEM
}

var (
	oidBasicConstraints = asn1.ObjectIdentifier{2, 5, 29, 19}
	oidSubjectKeyID     = asn1.ObjectIdentifier{2, 5, 29, 14}
	oidECDSAWithSHA256  = asn1.ObjectIdentifier{1, 2, 840, 10045, 4, 3, 2}
	oidSHA256WithRSA    = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 11}
	// caConstraints is the DER of basic constraints that mark a CA.
	caConstraints = []byte{0x30, 0x03, 0x01, 0x01, 0xff}
)

// extensions returns a builder of an extension list that holds each extension of
// values, by OID, in order.
func extensions(
	ids []asn1.ObjectIdentifier,
	values [][]byte,
) func(*cryptobyte.Builder) {
	return func(b *cryptobyte.Builder) {
		b.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
			for i, id := range ids {
				b.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
					b.AddASN1ObjectIdentifier(id)
					b.AddASN1OctetString(values[i])
				})
			}
		})
	}
}

// refusedShape sets the parts of a certificate from newRefusedCA that a spec varies.
type refusedShape struct {
	// extensions adds the extension list. Nil adds basic constraints that mark a CA.
	extensions func(*cryptobyte.Builder)
	// algorithm is the signature algorithm. Nil is ECDSA with SHA-256.
	algorithm asn1.ObjectIdentifier
	// signature replaces the signature of the issuer when it is not nil.
	signature []byte
	// unsigned leaves out the signature algorithm and the signature.
	unsigned bool
}

// newRefusedCA returns a certificate for key, issued by issuer with issuerKey, with a
// negative serial number, which x509.ParseCertificate refuses. Raw holds its DER, and
// Subject and PublicKey let x509.CreateCertificate use it as a parent.
func newRefusedCA(
	issuer *x509.Certificate,
	issuerKey *ecdsa.PrivateKey,
	key *ecdsa.PrivateKey,
	shape refusedShape,
) *x509.Certificate {
	GinkgoHelper()
	if shape.extensions == nil {
		shape.extensions = extensions(
			[]asn1.ObjectIdentifier{oidBasicConstraints},
			[][]byte{caConstraints},
		)
	}
	if shape.algorithm == nil {
		shape.algorithm = oidECDSAWithSHA256
	}
	subject := pkix.Name{CommonName: "Intermediate"}
	rawSubject := MustSucceed(asn1.Marshal(subject.ToRDNSequence()))
	spki := MustSucceed(x509.MarshalPKIXPublicKey(&key.PublicKey))
	var tbs cryptobyte.Builder
	tbs.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddASN1(
			casn1.Tag(0).Constructed().ContextSpecific(),
			func(b *cryptobyte.Builder) { b.AddASN1Int64(2) },
		)
		b.AddASN1Int64(-1)
		b.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddASN1ObjectIdentifier(shape.algorithm)
		})
		b.AddBytes(issuer.RawSubject)
		b.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddASN1UTCTime(start.Add(-time.Hour))
			b.AddASN1UTCTime(start.Add(365 * 24 * time.Hour))
		})
		b.AddBytes(rawSubject)
		b.AddBytes(spki)
		b.AddASN1(casn1.Tag(3).Constructed().ContextSpecific(), shape.extensions)
	})
	tbsDER := MustSucceed(tbs.Bytes())
	digest := sha256.Sum256(tbsDER)
	signature := shape.signature
	if signature == nil {
		signature = MustSucceed(ecdsa.SignASN1(rand.Reader, issuerKey, digest[:]))
	}
	var cert cryptobyte.Builder
	cert.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
		b.AddBytes(tbsDER)
		if shape.unsigned {
			return
		}
		b.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
			b.AddASN1ObjectIdentifier(shape.algorithm)
		})
		b.AddASN1BitString(signature)
	})
	return &x509.Certificate{
		Raw:        MustSucceed(cert.Bytes()),
		RawSubject: rawSubject,
		Subject:    subject,
		PublicKey:  &key.PublicKey,
	}
}

// emptySource presents a certificate with no chain.
type emptySource struct{}

func (emptySource) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	return &tls.Certificate{}, nil
}

// p256Warning is the description that a valid certificate whose chain holds a CA with
// a P-256 key gets before March 15, 2027.
const p256Warning = "The certificate chain holds a CA with an ECDSA P-256 key. " +
	"Chrome stops trusting these CAs on March 15, 2027. Before then, get a " +
	"certificate from a CA that does not use a P-256 key. Google has not said if " +
	"this applies to a CA that your organization installs on its computers."

// newCertificate returns a PEM certificate for key, signed by key, that expires after
// lifetime from the start of each spec.
func newCertificate(key *ecdsa.PrivateKey, name string, lifetime time.Duration) string {
	GinkgoHelper()
	return newCertificateBetween(key, name, start.Add(-time.Hour), start.Add(lifetime))
}

// newCertificateBetween returns a PEM certificate for key, signed by key, that is valid
// from notBefore to notAfter.
func newCertificateBetween(
	key *ecdsa.PrivateKey,
	name string,
	notBefore, notAfter time.Time,
) string {
	GinkgoHelper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
	}
	der := MustSucceed(
		x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key),
	)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func encodeKey(key *ecdsa.PrivateKey) []byte {
	GinkgoHelper()
	der := MustSucceed(x509.MarshalPKCS8PrivateKey(key))
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func encodeSEC1Key(key *ecdsa.PrivateKey) []byte {
	GinkgoHelper()
	der := MustSucceed(x509.MarshalECPrivateKey(key))
	return pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
}

// oidP256 names the P-256 curve, as openssl writes it in an EC PARAMETERS block.
var oidP256 = asn1.ObjectIdentifier{1, 2, 840, 10045, 3, 1, 7}

func stored(name, pemText string) certificate.Certificate {
	return certificate.Certificate{Variant: certificate.StoredCertificate{
		Base: certificate.Base{Name: name},
		Pem:  pemText,
	}}
}

// file returns a file certificate named name, on the rack r.
func file(name string, r rack.Key) certificate.Certificate {
	return certificate.Certificate{Variant: certificate.FileCertificate{
		Base: certificate.Base{Name: name},
		Path: "/etc/plant/cert.pem",
		Rack: r,
	}}
}

// fileOf returns the file variant of c.
func fileOf(c certificate.Certificate) certificate.FileCertificate {
	GinkgoHelper()
	f, ok := c.Variant.(certificate.FileCertificate)
	Expect(ok).To(BeTrue())
	return f
}

// storedOf returns the stored variant of c.
func storedOf(c certificate.Certificate) certificate.StoredCertificate {
	GinkgoHelper()
	s, ok := c.Variant.(certificate.StoredCertificate)
	Expect(ok).To(BeTrue())
	return s
}

func (e *env) create(
	ctx SpecContext,
	c certificate.Certificate,
	privateKey []byte,
) certificate.Certificate {
	GinkgoHelper()
	Expect(e.write(ctx, func(w certificate.Writer) error {
		return w.Create(ctx, &c, privateKey)
	})).To(Succeed())
	return c
}

// write runs fn with a writer on a new transaction.
func (e *env) write(ctx context.Context, fn func(certificate.Writer) error) error {
	return e.db.WithTx(ctx, func(tx gorp.Tx) error { return fn(e.svc.NewWriter(tx)) })
}

func (e *env) retrieve(ctx SpecContext, key certificate.Key) certificate.Certificate {
	GinkgoHelper()
	var c certificate.Certificate
	Expect(e.svc.NewRetrieve().
		Where(certificate.MatchKeys(key)).
		Entry(&c).
		Exec(ctx, e.db)).To(Succeed())
	return c
}

func (e *env) expiry(ctx SpecContext, key certificate.Key) status.Status[any] {
	GinkgoHelper()
	var s status.Status[any]
	Expect(e.status.NewRetrieve[any]().
		Where(status.MatchOwners[any](certificate.ResourceID(key))).
		Entry(&s).
		Exec(ctx, e.db)).To(Succeed())
	return s
}

// resolveKey reads the private key secret of c.
func (e *env) resolveKey(ctx SpecContext, c certificate.Certificate) []byte {
	GinkgoHelper()
	key := *storedOf(c).PrivateKey
	return MustSucceed(e.secrets.Reveal(ctx, e.db, key))[key]
}

// createNumbered creates two certificates with the given name and a private key, and
// returns the second one, whose name has a number.
func (e *env) createNumbered(ctx SpecContext, name string) certificate.Certificate {
	GinkgoHelper()
	var c certificate.Certificate
	for range 2 {
		key := newKey()
		c = stored(name, newCertificate(key, "a", time.Hour))
		Expect(e.write(ctx, func(w certificate.Writer) error {
			return w.WithRenameIfTaken(true).Create(ctx, &c, encodeKey(key))
		})).To(Succeed())
	}
	Expect(c.Base().Name).To(Equal(name + " (1)"))
	Expect(e.keyName(ctx, c)).To(Equal(name + " private key (1)"))
	return c
}

// share creates a certificate with the given name that uses the private key secret of
// c.
func (e *env) share(
	ctx SpecContext,
	c certificate.Certificate,
	name string,
) certificate.Certificate {
	GinkgoHelper()
	other := storedOf(c)
	other.Key, other.Name = uuid.New(), name
	shared := certificate.Certificate{Variant: other}
	Expect(gorp.WrapWriter[certificate.Key, *certificate.Certificate](e.db).
		Set(ctx, &shared)).To(Succeed())
	return shared
}

// keyName returns the name of the private key secret of c.
func (e *env) keyName(ctx SpecContext, c certificate.Certificate) string {
	GinkgoHelper()
	var s secret.Secret
	Expect(e.secrets.NewRetrieve().
		Where(secret.MatchKeys(*storedOf(c).PrivateKey)).
		Entry(&s).
		Exec(ctx, e.db)).To(Succeed())
	return s.Base().Name
}

var _ = Describe("Service", func() {
	It("Should require the secret and status services, the host key, and the rack",
		func(ctx SpecContext) {
			Expect(certificate.OpenService(ctx, certificate.ServiceConfig{})).Error().
				To(SatisfyAll(
					MatchError(ContainSubstring("secret: must be non-nil")),
					MatchError(ContainSubstring("status: must be non-nil")),
					MatchError(ContainSubstring("host_key: must be non-zero")),
					MatchError(ContainSubstring("rack: must be non-zero")),
				))
		})
	It("Should move each stored v0 file certificate to the Core's rack", func(
		ctx SpecContext,
	) {
		e := newStore(ctx)
		old := MustSucceed(gorp.OpenTable(
			ctx,
			gorp.TableConfig[v0.Key, *v0.Certificate]{DB: e.db, Name: "certificate"},
		))
		base := v0.Base{Key: uuid.New(), Name: "Plant"}
		Expect(gorp.NewCreate[v0.Key, *v0.Certificate]().
			Entry(&v0.Certificate{Variant: v0.FileCertificate{
				Base:            base,
				CertificatePath: "/c.pem",
			}}).
			Exec(ctx, e.db)).To(Succeed())
		Expect(old.Close()).To(Succeed())
		e.open(ctx, telem.Hour)
		Expect(e.retrieve(ctx, base.Key)).To(Equal(certificate.Certificate{
			Variant: certificate.FileCertificate{
				Base: certificate.Base{Key: base.Key, Name: base.Name},
				Path: "/c.pem",
				Rack: coreRack,
			},
		}))
	})

	Describe("Run", func() {
		It("Should return an error when called twice", func(ctx SpecContext) {
			e := newEnv(ctx, telem.Hour)
			Expect(e.svc.Run(ctx)).To(MatchError(ContainSubstring("run called twice")))
		})
		It("Should not close while Run runs", func(ctx SpecContext) {
			e := newEnv(ctx, telem.Hour)
			Expect(e.svc.Close()).
				To(MatchError(ContainSubstring("close called while Run runs")))
		})
		It("Should return an error when called after Close", func(ctx SpecContext) {
			e := newEnv(ctx, telem.Hour)
			e.stop()
			Expect(e.svc.Close()).To(Succeed())
			Expect(e.svc.Run(ctx)).
				To(MatchError(ContainSubstring("run called after close")))
		})
	})

	Describe("NewRetrieve", func() {
		It("Should search certificates by name", func(ctx SpecContext) {
			e := newEnv(ctx, telem.Hour)
			key := newKey()
			e.create(
				ctx,
				stored("Plant server", newCertificate(key, "a", 24*time.Hour)),
				nil,
			)
			e.create(
				ctx,
				stored("Broker CA", newCertificate(key, "b", 24*time.Hour)),
				nil,
			)
			var found []certificate.Certificate
			Eventually(func(g Gomega) {
				g.Expect(e.svc.NewRetrieve().
					Search("broker").
					Entries(&found).
					Exec(ctx, e.db)).To(Succeed())
				g.Expect(found).To(HaveLen(1))
			}).Should(Succeed())
			Expect(found[0].Base().Name).To(Equal("Broker CA"))
		})
		matching := func(
			ctx SpecContext,
			e *env,
			w certificate.Where,
		) []certificate.Key {
			GinkgoHelper()
			var found []certificate.Certificate
			Expect(e.svc.NewRetrieve().
				Where(MustSucceed(certificate.MatchWhere(w))).
				Entries(&found).
				Exec(ctx, e.db)).To(Succeed())
			keys := make([]certificate.Key, len(found))
			for i, c := range found {
				keys[i] = c.Base().Key
			}
			return keys
		}
		It("Should match certificates by source and by the rack of a file", func(
			ctx SpecContext,
		) {
			e := newEnv(ctx, telem.Hour)
			s := e.create(
				ctx,
				stored("Plant", newCertificate(newKey(), "a", time.Hour)),
				nil,
			)
			core := e.create(ctx, file("Core", coreRack), nil)
			other := e.create(ctx, file("Other", otherRack), nil)
			src := secret.SourceStored
			Expect(matching(ctx, e, certificate.Where{
				Source: &filter.Set[secret.Source]{Eq: &src},
			})).To(Equal([]certificate.Key{s.Base().Key}))
			Expect(matching(ctx, e, certificate.Where{Racks: []rack.Key{otherRack}})).
				To(Equal([]certificate.Key{other.Base().Key}))
			Expect(matching(ctx, e, certificate.Where{
				Racks: []rack.Key{coreRack, otherRack},
			})).To(ConsistOf(core.Base().Key, other.Base().Key))
		})
		It("Should match certificates by whether they have a private key", func(
			ctx SpecContext,
		) {
			e := newEnv(ctx, telem.Hour)
			key := newKey()
			keyedStored := e.create(
				ctx,
				stored("Keyed", newCertificate(key, "a", time.Hour)),
				encodeKey(key),
			)
			bareStored := e.create(
				ctx,
				stored("Bare", newCertificate(newKey(), "b", time.Hour)),
				nil,
			)
			keyedFile := file("Keyed file", coreRack)
			variant := fileOf(keyedFile)
			variant.PrivateKeyFile = new("client.pem")
			keyedFile.Variant = variant
			keyedFile = e.create(ctx, keyedFile, nil)
			bareFile := e.create(ctx, file("Bare file", coreRack), nil)
			Expect(matching(ctx, e, certificate.Where{Keyed: new(true)})).
				To(ConsistOf(keyedStored.Base().Key, keyedFile.Base().Key))
			Expect(matching(ctx, e, certificate.Where{Keyed: new(false)})).
				To(ConsistOf(bareStored.Base().Key, bareFile.Base().Key))
		})
	})

	Describe("Resources", func() {
		It("Should name each certificate by its name", func(ctx SpecContext) {
			e := newEnv(ctx, telem.Hour)
			c := e.create(
				ctx,
				stored("Plant", newCertificate(newKey(), "a", time.Hour)),
				nil,
			)
			Expect(
				e.svc.Resources().Retrieve(ctx, e.db, []resource.ID{c.ResourceID()}),
			).
				To(Equal([]resource.Resource{{ID: c.ResourceID(), Name: "Plant"}}))
		})
		It("Should list the certificate as a use of its private key",
			func(ctx SpecContext) {
				e := newEnv(ctx, telem.Hour)
				key := newKey()
				c := e.create(
					ctx,
					stored("Plant", newCertificate(key, "a", time.Hour)),
					encodeKey(key),
				)
				secretKey := *storedOf(c).PrivateKey
				Expect(e.secrets.Uses(ctx, e.db, secretKey)).
					To(Equal([]resource.ID{c.ResourceID()}))
			},
		)
		It("Should list no uses for a certificate that only its status reports on",
			func(ctx SpecContext) {
				e := newEnv(ctx, telem.Hour)
				c := e.create(
					ctx,
					stored("Plant", newCertificate(newKey(), "a", time.Hour)),
					nil,
				)
				Expect(
					e.expiry(ctx, c.Base().Key).Owner,
				).To(HaveValue(Equal(c.ResourceID())))
				Expect(e.svc.Uses(ctx, e.db, c.Base().Key)).To(BeEmpty())
			},
		)
		It("Should convert between keys and resource IDs", func() {
			c := certificate.Certificate{Variant: certificate.FileCertificate{
				Base: certificate.Base{Key: uuid.New()},
			}}
			key := c.Base().Key
			Expect(certificate.ResourceID(key)).To(Equal(c.ResourceID()))
			Expect(certificate.ResourceIDs([]certificate.Key{key})).
				To(Equal([]resource.ID{c.ResourceID()}))
		})
	})

	Describe("Changes", func() {
		It(
			"Should return the create, rename, and delete that a commit makes",
			func(ctx SpecContext) {
				e := newEnv(ctx, telem.Hour)
				pemText := newCertificate(newKey(), "a", time.Hour)
				renamed := e.create(ctx, stored("Before", pemText), nil)
				deleted := e.create(ctx, stored("Deleted", pemText), nil)
				var changes []gorp.EntryChange[certificate.Key, *certificate.Certificate]
				DeferCleanup(
					e.db.Observe().OnChange(func(ctx context.Context, c gorp.Commit) {
						for ch := range e.svc.Changes(c) {
							changes = append(changes, ch)
						}
					}),
				)
				created := stored("Created", pemText)
				Expect(e.write(ctx, func(w certificate.Writer) error {
					if err := w.Create(ctx, &created, nil); err != nil {
						return err
					}
					if err := w.Rename(ctx, renamed.Base().Key, "After"); err != nil {
						return err
					}
					return w.Delete(ctx, deleted.Base().Key)
				})).To(Succeed())
				kinds := make(map[certificate.Key]gorp.ChangeKind, len(changes))
				names := make(map[certificate.Key]string, len(changes))
				for _, ch := range changes {
					kinds[ch.Key] = ch.Kind
					if ch.Kind != gorp.ChangeDelete {
						names[ch.Key] = ch.Value.Base().Name
					}
				}
				Expect(kinds).To(Equal(map[certificate.Key]gorp.ChangeKind{
					created.Base().Key: gorp.ChangeCreate,
					renamed.Base().Key: gorp.ChangeUpdate,
					deleted.Base().Key: gorp.ChangeDelete,
				}))
				Expect(names[created.Base().Key]).To(Equal("Created"))
				Expect(names[renamed.Base().Key]).To(Equal("After"))
			},
		)
	})

	Describe("Observe", func() {
		It("Should notify on each committed create, replace, and delete",
			func(ctx SpecContext) {
				e := newEnv(ctx, telem.Hour)
				var kinds []gorp.ChangeKind
				DeferCleanup(e.svc.Observe().OnChange(func(
					_ context.Context,
					r gorp.TxReader[certificate.Key, *certificate.Certificate],
				) {
					for ch := range r {
						kinds = append(kinds, ch.Kind)
					}
				}))
				c := e.create(
					ctx, stored("CA", newCertificate(newKey(), "a", time.Hour)), nil,
				)
				Expect(e.write(ctx, func(w certificate.Writer) error {
					_, err := w.Apply(
						ctx,
						c.Base().Key,
						certificate.NewReplacePemAction(
							certificate.ReplacePemPayload{
								Pem: newCertificate(newKey(), "b", time.Hour),
							},
						),
					)
					return err
				})).To(Succeed())
				Expect(e.write(ctx, func(w certificate.Writer) error {
					return w.Delete(ctx, c.Base().Key)
				})).To(Succeed())
				Expect(kinds).To(Equal([]gorp.ChangeKind{
					gorp.ChangeCreate, gorp.ChangeUpdate, gorp.ChangeDelete,
				}))
			},
		)
	})

	Describe("Expiry", func() {
		DescribeTable("Should write the expiry status when a certificate is created",
			func(
				ctx SpecContext,
				lifetime time.Duration,
				variant status.Variant,
				message string,
				description string,
			) {
				e := newEnv(ctx, telem.Hour)
				c := e.create(
					ctx,
					stored("Plant", newCertificate(newKey(), "a", lifetime)),
					nil,
				)
				s := e.expiry(ctx, c.Base().Key)
				Expect(s.Name).To(Equal("Plant"))
				Expect(s.Variant).To(Equal(variant))
				Expect(s.Message).To(Equal(message))
				Expect(s.Description).To(Equal(description))
			},
			Entry(
				"valid",
				365*24*time.Hour,
				status.VariantSuccess,
				"Certificate valid",
				"The certificate expires on November 3, 2027.",
			),
			Entry(
				"expiring within 30 days",
				10*24*time.Hour,
				status.VariantWarning,
				"Certificate expires soon",
				"The certificate expires on November 13, 2026. Replace it before then.",
			),
			Entry(
				"expired",
				-24*time.Hour,
				status.VariantError,
				"Certificate expired",
				"The certificate expired on November 2, 2026. "+
					"Replace it with a new certificate.",
			),
		)
		It("Should report a certificate that is not yet valid", func(ctx SpecContext) {
			e := newEnv(ctx, telem.Hour)
			c := e.create(ctx, stored("Plant", newCertificateBetween(
				newKey(),
				"a",
				start.Add(7*24*time.Hour),
				start.Add(365*24*time.Hour),
			)), nil)
			s := e.expiry(ctx, c.Base().Key)
			Expect(s.Variant).To(Equal(status.VariantWarning))
			Expect(s.Message).To(Equal("Certificate not yet valid"))
			Expect(s.Description).To(Equal(
				"The certificate becomes valid on November 10, 2026.",
			))
		})
		It("Should keep a certificate with no expiry valid", func(ctx SpecContext) {
			e := newEnv(ctx, telem.Hour)
			c := e.create(ctx, stored("Plant", newCertificateBetween(
				newKey(),
				"a",
				start.Add(-time.Hour),
				time.Date(9999, time.December, 31, 23, 59, 59, 0, time.UTC),
			)), nil)
			details := MustBeOK(c.Details())
			Expect(details.NotAfter).To(Equal(telem.TimeStampMax))
			s := e.expiry(ctx, c.Base().Key)
			Expect(s.Variant).To(Equal(status.VariantSuccess))
			Expect(s.Message).To(Equal("Certificate valid"))
			Expect(s.Description).To(Equal("The certificate does not expire."))
		})
		It(
			"Should update the status on each check after it changes",
			func(ctx SpecContext) {
				e := newEnv(ctx, 5*telem.Millisecond)
				c := e.create(
					ctx,
					stored("Plant", newCertificate(newKey(), "a", 40*24*time.Hour)),
					nil,
				)
				written := e.expiry(ctx, c.Base().Key).Time
				e.advance(telem.Day)
				Consistently(func() telem.TimeStamp {
					return e.expiry(ctx, c.Base().Key).Time
				}).WithTimeout(50 * time.Millisecond).Should(Equal(written))
				e.advance(20 * telem.Day)
				Eventually(func() status.Variant {
					return e.expiry(ctx, c.Base().Key).Variant
				}).Should(Equal(status.VariantWarning))
				e.advance(20 * telem.Day)
				Eventually(func() status.Variant {
					return e.expiry(ctx, c.Base().Key).Variant
				}).Should(Equal(status.VariantError))
			},
		)
		It("Should write no status for a file certificate without details",
			func(ctx SpecContext) {
				e := newEnv(ctx, telem.Hour)
				c := e.create(ctx, certificate.Certificate{
					Variant: certificate.FileCertificate{
						Base: certificate.Base{Name: "Plant"},
						Path: "/etc/plant/cert.pem",
						Rack: coreRack,
					},
				}, nil)
				var found []status.Status[any]
				Expect(e.status.NewRetrieve[any]().
					Where(status.MatchOwners[any](c.ResourceID())).
					Entries(&found).
					Exec(ctx, e.db)).To(Succeed())
				Expect(found).To(BeEmpty())
			},
		)
		It("Should report the expiry of a file certificate with details",
			func(ctx SpecContext) {
				e := newEnv(ctx, telem.Hour)
				c := e.create(ctx, certificate.Certificate{
					Variant: certificate.FileCertificate{
						Base: certificate.Base{Name: "Plant"},
						Path: "/etc/plant/cert.pem",
						Rack: coreRack,
						Details: &certificate.Details{
							NotAfter: telem.NewTimeStamp(start.Add(-time.Hour)),
						},
					},
				}, nil)
				Expect(
					e.expiry(ctx, c.Base().Key).Variant,
				).To(Equal(status.VariantError))
			},
		)
	})

	Describe("Expiry of the Core's certificates", func() {
		var dir string
		BeforeEach(func() { dir = GinkgoT().TempDir() })

		// listen returns a listener at localhost:9090 that presents a certificate that
		// expires after lifetime, from files that writeListener replaces.
		listen := func(lifetime time.Duration) certificate.Listener {
			GinkgoHelper()
			writeListener(dir, lifetime, time.Now())
			src := MustSucceed(certfile.NewSource(
				alamos.Instrumentation{},
				xfs.Default,
				filepath.Join(dir, "node.crt"),
				filepath.Join(dir, "node.key"),
			))
			return certificate.Listener{Address: "localhost:9090", Source: src}
		}

		It("Should report the expiry of each CA in the CA file", func(ctx SpecContext) {
			valid := newCertificate(
				newCurveKey(elliptic.P384()),
				"CA 1",
				365*24*time.Hour,
			)
			expiring := newCertificate(
				newCurveKey(elliptic.P384()),
				"CA 2",
				10*24*time.Hour,
			)
			Expect(os.WriteFile(
				filepath.Join(dir, "ca.crt"),
				[]byte(valid+expiring),
				0o600,
			)).To(Succeed())
			e := newEnv(ctx, telem.Hour, certificate.ServiceConfig{
				CA: MustSucceed(cert.NewLoader(cert.LoaderConfig{CertsDir: dir})),
			})
			Eventually(func(g Gomega) {
				own := e.own(ctx)
				g.Expect(own).To(HaveLen(2))
				v := own["node:1:certificate:ca:"+fingerprint(valid)]
				g.Expect(v.Name).To(Equal("CA certificate " + fingerprint(valid)[:8]))
				g.Expect(v.Owner).To(BeNil())
				g.Expect(v.Variant).To(Equal(status.VariantSuccess))
				g.Expect(v.Message).To(Equal("Certificate valid"))
				x := own["node:1:certificate:ca:"+fingerprint(expiring)]
				g.Expect(x.Name).
					To(Equal("CA certificate " + fingerprint(expiring)[:8]))
				g.Expect(x.Name).ToNot(Equal(v.Name))
				g.Expect(x.Variant).To(Equal(status.VariantWarning))
				g.Expect(x.Message).To(Equal("Certificate expires soon"))
				g.Expect(x.Description).To(Equal(
					"The certificate expires on November 13, 2026. Replace it before then.",
				))
			}).Should(Succeed())
		})

		It("Should report the certificate of each listener", func(ctx SpecContext) {
			e := newEnv(ctx, telem.Hour, certificate.ServiceConfig{
				Listeners: []certificate.Listener{
					listen(-24 * time.Hour),
				},
			})
			Eventually(func(g Gomega) {
				s := e.own(ctx)["node:1:certificate:localhost:9090"]
				g.Expect(s.Name).To(Equal("Certificate of localhost:9090"))
				g.Expect(s.Variant).To(Equal(status.VariantError))
				g.Expect(s.Message).To(Equal("Certificate expired"))
				g.Expect(s.Description).To(Equal(
					"The certificate expired on November 2, 2026. " +
						"Replace it with a new certificate.",
				))
			}).Should(Succeed())
		})

		It("Should warn for a CA in the CA file with a P-256 key",
			func(ctx SpecContext) {
				_, p256 := newCA(newKey())
				_, rsaCA := newCA(MustSucceed(rsa.GenerateKey(rand.Reader, 2048)))
				Expect(os.WriteFile(
					filepath.Join(dir, "ca.crt"),
					[]byte(p256+rsaCA),
					0o600,
				)).To(Succeed())
				e := newEnv(ctx, telem.Hour, certificate.ServiceConfig{
					CA: MustSucceed(cert.NewLoader(cert.LoaderConfig{CertsDir: dir})),
				})
				Eventually(func(g Gomega) {
					own := e.own(ctx)
					g.Expect(own).To(HaveLen(2))
					w := own["node:1:certificate:ca:"+fingerprint(p256)]
					g.Expect(w.Variant).To(Equal(status.VariantWarning))
					g.Expect(w.Message).To(Equal("CA uses a P-256 key"))
					g.Expect(w.Description).To(Equal(
						"The certificate expires on November 3, 2027. " + p256Warning,
					))
					r := own["node:1:certificate:ca:"+fingerprint(rsaCA)]
					g.Expect(r.Variant).To(Equal(status.VariantSuccess))
				}).Should(Succeed())
			})

		// serve returns a listener at localhost:9090 that presents chain, a PEM chain
		// whose leaf has key.
		serve := func(chain string, key crypto.Signer) certificate.Listener {
			GinkgoHelper()
			keyDER := MustSucceed(x509.MarshalPKCS8PrivateKey(key))
			for name, data := range map[string][]byte{
				"node.crt": []byte(chain),
				"node.key": pem.EncodeToMemory(
					&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER},
				),
			} {
				Expect(
					os.WriteFile(filepath.Join(dir, name), data, 0o600),
				).To(Succeed())
			}
			src := MustSucceed(certfile.NewSource(
				alamos.Instrumentation{},
				xfs.Default,
				filepath.Join(dir, "node.crt"),
				filepath.Join(dir, "node.key"),
			))
			return certificate.Listener{Address: "localhost:9090", Source: src}
		}
		// listenerStatus returns the status of the listener at localhost:9090 once
		// the check writes it.
		listenerStatus := func(ctx SpecContext, e *env) status.Status[any] {
			GinkgoHelper()
			key := "node:1:certificate:localhost:9090"
			Eventually(func() map[status.Key]status.Status[any] {
				return e.own(ctx)
			}).Should(HaveKey(key))
			return e.own(ctx)[key]
		}
		signer := func(algorithm cert.KeyAlgorithm) func() crypto.Signer {
			return func() crypto.Signer {
				return MustSucceed(algorithm.GenerateKey(2048))
			}
		}
		curveKey := func(curve elliptic.Curve) func() crypto.Signer {
			return func() crypto.Signer { return newCurveKey(curve) }
		}
		const validText = "The certificate expires on November 3, 2027."

		DescribeTable("Should warn only when a CA in a listener chain has a P-256 key",
			func(
				ctx SpecContext,
				newCAKey, newLeafKey func() crypto.Signer,
				variant status.Variant,
				message string,
				description string,
			) {
				caKey := newCAKey()
				leafKey := newLeafKey()
				ca, caPEM := newCA(caKey)
				e := newEnv(ctx, telem.Hour, certificate.ServiceConfig{
					Listeners: []certificate.Listener{
						serve(newChain(ca, caPEM, caKey, leafKey), leafKey),
					},
				})
				s := listenerStatus(ctx, e)
				Expect(s.Variant).To(Equal(variant))
				Expect(s.Message).To(Equal(message))
				Expect(s.Description).To(Equal(description))
			},
			Entry(
				"P-256 CA",
				curveKey(elliptic.P256()),
				curveKey(elliptic.P384()),
				status.VariantWarning,
				"CA uses a P-256 key",
				validText+" "+p256Warning,
			),
			Entry(
				"RSA CA",
				signer(cert.KeyAlgorithmRSA),
				curveKey(elliptic.P384()),
				status.VariantSuccess,
				"Certificate valid",
				validText,
			),
			Entry(
				"P-384 CA",
				curveKey(elliptic.P384()),
				curveKey(elliptic.P384()),
				status.VariantSuccess,
				"Certificate valid",
				validText,
			),
			Entry(
				"ML-DSA CA",
				signer(cert.KeyAlgorithmMLDSA44),
				curveKey(elliptic.P384()),
				status.VariantSuccess,
				"Certificate valid",
				validText,
			),
			Entry(
				"P-256 leaf under an RSA CA",
				signer(cert.KeyAlgorithmRSA),
				curveKey(elliptic.P256()),
				status.VariantSuccess,
				"Certificate valid",
				validText,
			),
		)

		DescribeTable("Should read the key of an issuer that the chain leaves out",
			func(ctx SpecContext, caCurve elliptic.Curve, variant status.Variant) {
				caKey := newCurveKey(caCurve)
				leafKey := newCurveKey(elliptic.P384())
				ca, _ := newCA(caKey)
				e := newEnv(ctx, telem.Hour, certificate.ServiceConfig{
					Listeners: []certificate.Listener{
						serve(newChain(ca, "", caKey, leafKey), leafKey),
					},
				})
				Expect(listenerStatus(ctx, e).Variant).To(Equal(variant))
			},
			Entry("P-256 issuer", elliptic.P256(), status.VariantWarning),
			Entry("P-384 issuer", elliptic.P384(), status.VariantSuccess),
		)

		It("Should not count a certificate that is not a CA as a CA",
			func(ctx SpecContext) {
				caKey := MustSucceed(rsa.GenerateKey(rand.Reader, 2048))
				leafKey := newCurveKey(elliptic.P384())
				ca, caPEM := newCA(caKey)
				extra := newCertificate(newKey(), "extra", 365*24*time.Hour)
				e := newEnv(ctx, telem.Hour, certificate.ServiceConfig{
					Listeners: []certificate.Listener{
						serve(newChain(ca, caPEM+extra, caKey, leafKey), leafKey),
					},
				})
				Expect(listenerStatus(ctx, e).Variant).To(Equal(status.VariantSuccess))
			})

		It("Should report the expiry of a listener whose intermediate Go refuses",
			func(ctx SpecContext) {
				caKey := newCurveKey(elliptic.P384())
				leafKey := newCurveKey(elliptic.P384())
				ca, _ := newCA(caKey)
				refused := string(pem.EncodeToMemory(
					&pem.Block{Type: "CERTIFICATE", Bytes: []byte("x")},
				))
				e := newEnv(ctx, telem.Hour, certificate.ServiceConfig{
					Listeners: []certificate.Listener{
						serve(newChain(ca, refused, caKey, leafKey), leafKey),
					},
				})
				s := listenerStatus(ctx, e)
				Expect(s.Message).To(Equal("Certificate valid"))
				Expect(s.Description).To(Equal(validText))
			})

		DescribeTable(
			"Should check an intermediate that only the fallback parser reads",
			func(
				ctx SpecContext,
				intermediateCurve, rootCurve elliptic.Curve,
				variant status.Variant,
			) {
				rootKey := newCurveKey(rootCurve)
				root, _ := newCA(rootKey)
				intermediateKey := newCurveKey(intermediateCurve)
				intermediate := newRefusedCA(
					root,
					rootKey,
					intermediateKey,
					refusedShape{},
				)
				Expect(x509.ParseCertificate(intermediate.Raw)).Error().
					To(MatchError(ContainSubstring("negative serial number")))
				leafKey := newCurveKey(elliptic.P384())
				intermediatePEM := string(pem.EncodeToMemory(
					&pem.Block{Type: "CERTIFICATE", Bytes: intermediate.Raw},
				))
				e := newEnv(ctx, telem.Hour, certificate.ServiceConfig{
					Listeners: []certificate.Listener{
						serve(
							newChain(
								intermediate,
								intermediatePEM,
								intermediateKey,
								leafKey,
							),
							leafKey,
						),
					},
				})
				Expect(listenerStatus(ctx, e).Variant).To(Equal(variant))
			},
			Entry(
				"P-256 intermediate",
				elliptic.P256(),
				elliptic.P384(),
				status.VariantWarning,
			),
			Entry(
				"P-256 root that the chain leaves out",
				elliptic.P384(),
				elliptic.P256(),
				status.VariantWarning,
			),
			Entry(
				"no P-256 CA",
				elliptic.P384(),
				elliptic.P384(),
				status.VariantSuccess,
			),
		)

		DescribeTable("Should read the parts of a refused intermediate that it can",
			func(
				ctx SpecContext,
				intermediateCurve, rootCurve elliptic.Curve,
				shape refusedShape,
				variant status.Variant,
			) {
				rootKey := newCurveKey(rootCurve)
				root, _ := newCA(rootKey)
				intermediateKey := newCurveKey(intermediateCurve)
				intermediate := newRefusedCA(root, rootKey, intermediateKey, shape)
				leafKey := newCurveKey(elliptic.P384())
				intermediatePEM := string(pem.EncodeToMemory(
					&pem.Block{Type: "CERTIFICATE", Bytes: intermediate.Raw},
				))
				e := newEnv(ctx, telem.Hour, certificate.ServiceConfig{
					Listeners: []certificate.Listener{
						serve(
							newChain(
								intermediate,
								intermediatePEM,
								intermediateKey,
								leafKey,
							),
							leafKey,
						),
					},
				})
				Expect(listenerStatus(ctx, e).Variant).To(Equal(variant))
			},
			Entry(
				"basic constraints after another extension",
				elliptic.P256(),
				elliptic.P384(),
				refusedShape{extensions: extensions(
					[]asn1.ObjectIdentifier{oidSubjectKeyID, oidBasicConstraints},
					[][]byte{{0x04, 0x01, 0x01}, caConstraints},
				)},
				status.VariantWarning,
			),
			Entry(
				"basic constraints that do not mark a CA",
				elliptic.P256(),
				elliptic.P384(),
				refusedShape{extensions: extensions(
					[]asn1.ObjectIdentifier{oidBasicConstraints},
					[][]byte{{0x30, 0x00}},
				)},
				status.VariantSuccess,
			),
			Entry(
				"no basic constraints",
				elliptic.P256(),
				elliptic.P384(),
				refusedShape{extensions: extensions(
					[]asn1.ObjectIdentifier{oidSubjectKeyID},
					[][]byte{{0x04, 0x01, 0x01}},
				)},
				status.VariantSuccess,
			),
			Entry(
				"basic constraints that do not parse",
				elliptic.P256(),
				elliptic.P384(),
				refusedShape{extensions: extensions(
					[]asn1.ObjectIdentifier{oidBasicConstraints},
					[][]byte{{0x05, 0x00}},
				)},
				status.VariantSuccess,
			),
			Entry(
				"an extension list that does not parse",
				elliptic.P256(),
				elliptic.P384(),
				refusedShape{extensions: func(b *cryptobyte.Builder) {
					b.AddASN1(casn1.SEQUENCE, func(b *cryptobyte.Builder) {
						b.AddASN1Int64(1)
					})
				}},
				status.VariantSuccess,
			),
			Entry(
				"a signature algorithm other than ECDSA",
				elliptic.P384(),
				elliptic.P256(),
				refusedShape{algorithm: oidSHA256WithRSA},
				status.VariantSuccess,
			),
			Entry(
				"an ECDSA signature that does not parse",
				elliptic.P384(),
				elliptic.P256(),
				refusedShape{signature: []byte{1, 2, 3}},
				status.VariantSuccess,
			),
			Entry(
				"no signature",
				elliptic.P384(),
				elliptic.P256(),
				refusedShape{unsigned: true},
				status.VariantSuccess,
			),
		)

		It("Should not report a listener that presents no certificate",
			func(ctx SpecContext) {
				_, caPEM := newCA(newCurveKey(elliptic.P384()))
				Expect(
					os.WriteFile(filepath.Join(dir, "ca.crt"), []byte(caPEM), 0o600),
				).To(Succeed())
				e := newEnv(ctx, telem.Hour, certificate.ServiceConfig{
					CA: MustSucceed(cert.NewLoader(cert.LoaderConfig{CertsDir: dir})),
					Listeners: []certificate.Listener{
						{Address: "localhost:9090", Source: emptySource{}},
					},
				})
				Eventually(func() []status.Key { return lo.Keys(e.own(ctx)) }).
					Should(ConsistOf("node:1:certificate:ca:" + fingerprint(caPEM)))
			})

		It("Should keep the expiry message and add the P-256 warning",
			func(ctx SpecContext) {
				caKey := newKey()
				leafKey := newCurveKey(elliptic.P384())
				ca, caPEM := newCA(caKey)
				e := newEnv(ctx, 5*telem.Millisecond, certificate.ServiceConfig{
					Listeners: []certificate.Listener{
						serve(newChain(ca, caPEM, caKey, leafKey), leafKey),
					},
				})
				e.advance(340 * telem.Day)
				Eventually(func(g Gomega) {
					s := e.own(ctx)["node:1:certificate:localhost:9090"]
					g.Expect(s.Variant).To(Equal(status.VariantWarning))
					g.Expect(s.Message).To(Equal("Certificate expires soon"))
					g.Expect(s.Description).To(Equal(
						"The certificate expires on November 3, 2027. Replace it " +
							"before then. The certificate chain holds a CA with an " +
							"ECDSA P-256 key. Chrome does not trust these CAs after " +
							"March 15, 2027. Get a certificate from a CA that does " +
							"not use a P-256 key. Google has not said if this " +
							"applies to a CA that your organization installs on " +
							"its computers.",
					))
				}).Should(Succeed())
			})

		It("Should write no status of its own without a CA or a listener",
			func(ctx SpecContext) {
				e := newEnv(ctx, 5*telem.Millisecond)
				Consistently(func() map[status.Key]status.Status[any] {
					return e.own(ctx)
				}).WithTimeout(50 * time.Millisecond).Should(BeEmpty())
			})

		It("Should write no CA status when the Core has no CA file",
			func(ctx SpecContext) {
				e := newEnv(ctx, telem.Hour, certificate.ServiceConfig{
					CA: MustSucceed(
						cert.NewLoader(cert.LoaderConfig{CertsDir: dir}),
					),
					Listeners: []certificate.Listener{
						listen(time.Hour),
					},
				})
				Eventually(func() []status.Key { return lo.Keys(e.own(ctx)) }).
					Should(ConsistOf("node:1:certificate:localhost:9090"))
			})

		It("Should report a renewed listener certificate at the next check",
			func(ctx SpecContext) {
				e := newEnv(ctx, 5*telem.Millisecond, certificate.ServiceConfig{
					Listeners: []certificate.Listener{
						listen(time.Hour),
					},
				})
				message := func() string {
					return e.own(ctx)["node:1:certificate:localhost:9090"].Message
				}
				Eventually(message).Should(Equal("Certificate expires soon"))
				writeListener(dir, 365*24*time.Hour, time.Now().Add(time.Minute))
				Eventually(message).Should(Equal("Certificate valid"))
			})

		It("Should warn while the changed files of a listener do not load",
			func(ctx SpecContext) {
				e := newEnv(ctx, 5*telem.Millisecond, certificate.ServiceConfig{
					Listeners: []certificate.Listener{
						listen(365 * 24 * time.Hour),
					},
				})
				read := func() status.Status[any] {
					return e.own(ctx)["node:1:certificate:localhost:9090"]
				}
				message := func() string { return read().Message }
				Eventually(message).Should(Equal("Certificate valid"))
				keyPath := filepath.Join(dir, "node.key")
				Expect(os.WriteFile(keyPath, encodeKey(newKey()), 0o600)).To(Succeed())
				changed := time.Now().Add(time.Minute)
				Expect(os.Chtimes(keyPath, changed, changed)).To(Succeed())
				Eventually(message).Should(Equal("Failed to load new certificate"))
				Expect(read().Variant).To(Equal(status.VariantWarning))
				Expect(read().Description).To(And(
					ContainSubstring("expires on"),
					ContainSubstring("does not match"),
				))
				// The expiry of the certificate that the listener keeps matters more.
				e.advance(340 * telem.Day)
				Eventually(message).Should(Equal("Certificate expires soon"))
				Expect(read().Description).To(ContainSubstring("does not match"))
				writeListener(dir, 2*365*24*time.Hour, time.Now().Add(2*time.Minute))
				Eventually(message).Should(Equal("Certificate valid"))
			})

		It("Should update the CA and keep the status of a listener that cannot be read",
			func(ctx SpecContext) {
				ca := newCertificate(
					newCurveKey(elliptic.P384()),
					"CA",
					40*24*time.Hour,
				)
				Expect(
					os.WriteFile(filepath.Join(dir, "ca.crt"), []byte(ca), 0o600),
				).To(Succeed())
				unreadable := MustSucceed(certfile.NewSource(
					alamos.Instrumentation{},
					xfs.Default,
					filepath.Join(dir, "missing.crt"),
					filepath.Join(dir, "missing.key"),
				))
				listenerKey := "node:1:certificate:localhost:9090"
				e := newEnv(ctx, 5*telem.Millisecond, certificate.ServiceConfig{
					CA: MustSucceed(cert.NewLoader(cert.LoaderConfig{CertsDir: dir})),
					Listeners: []certificate.Listener{
						{Address: "localhost:9090", Source: unreadable},
					},
				})
				e.setOwn(ctx, listenerKey)
				caMessage := func() string {
					return e.own(ctx)["node:1:certificate:ca:"+fingerprint(ca)].Message
				}
				Eventually(caMessage).Should(Equal("Certificate valid"))
				e.advance(20 * telem.Day)
				Eventually(caMessage).Should(Equal("Certificate expires soon"))
				Expect(e.own(ctx)[listenerKey].Message).To(Equal("Certificate valid"))
			})

		It("Should keep the CA statuses when the CA file cannot be read",
			func(ctx SpecContext) {
				Expect(os.WriteFile(
					filepath.Join(dir, "ca.crt"),
					pem.EncodeToMemory(
						&pem.Block{Type: "CERTIFICATE", Bytes: []byte("x")},
					),
					0o600,
				)).To(Succeed())
				caKey := "node:1:certificate:ca:0123"
				e := newEnv(ctx, 5*telem.Millisecond, certificate.ServiceConfig{
					CA: MustSucceed(
						cert.NewLoader(cert.LoaderConfig{CertsDir: dir}),
					),
					Listeners: []certificate.Listener{
						listen(time.Hour),
					},
				})
				e.setOwn(ctx, caKey)
				Eventually(func() []status.Key { return lo.Keys(e.own(ctx)) }).
					Should(ConsistOf(caKey, "node:1:certificate:localhost:9090"))
				Consistently(func() string { return e.own(ctx)[caKey].Message }).
					WithTimeout(50 * time.Millisecond).
					Should(Equal("Certificate valid"))
			})

		It("Should delete the status of a certificate that the Core no longer presents",
			func(ctx SpecContext) {
				e := newEnv(ctx, 5*telem.Millisecond, certificate.ServiceConfig{
					Listeners: []certificate.Listener{
						listen(time.Hour),
					},
				})
				e.setOwn(ctx, "node:1:certificate:localhost:9091")
				e.setOwn(ctx, "node:2:certificate:localhost:9091")
				Eventually(func() []status.Key { return lo.Keys(e.own(ctx)) }).
					Should(ConsistOf("node:1:certificate:localhost:9090"))
				var other status.Status[any]
				Expect(e.status.NewRetrieve[any]().
					Where(status.MatchKeys[any]("node:2:certificate:localhost:9091")).
					Entry(&other).
					Exec(ctx, e.db)).To(Succeed())
			})
	})
})

var _ = Describe("Idempotency", func() {
	It("Should record the keys of a create in the index", func(ctx SpecContext) {
		e := newEnv(ctx, telem.Hour)
		tx := DeferClose(e.db.OpenTx())
		rec := gorp.IdempotencyRecord[certificate.Key]{
			Keys: []certificate.Key{uuid.New()},
			Hash: []byte{1},
		}
		Expect(e.svc.Idempotency().Set(ctx, tx, "user", "a", rec)).To(Succeed())
		Expect(e.svc.Idempotency().Get(tx, "user", "a")).To(Equal(rec))
	})
})
