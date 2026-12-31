// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package cert generates and loads the TLS certificates of the Core. It makes
// self-signed CA and node certificates and reads the certificates and keys that the
// Core serves.
package cert

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/samber/lo"
	"github.com/synnaxlabs/x/config"
	xpem "github.com/synnaxlabs/x/encoding/pem"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// nextSuffix names the files a replacement is written to before it is renamed over the
// pair in use, so a failed signature or write never destroys the pair on disk.
const nextSuffix = ".next"

// FactoryConfig is the configuration for creating a new Factory.
type FactoryConfig struct {
	// AllowKeyReuse allows the CA key to be reused if it already exists.
	//
	// [OPTIONAL] - Defaults to false.
	AllowKeyReuse *bool
	// LoaderConfig sets where the Factory writes the certificates and keys.
	//
	// [OPTIONAL] - Defaults to DefaultLoaderConfig.
	LoaderConfig
	// Hosts is the hostnames and IP addresses, without ports, that the node certificate
	// covers.
	//
	// [OPTIONAL]
	Hosts []string
	// KeySize is the size of the private key to generate. It sizes RSA keys only.
	//
	// [OPTIONAL] - Defaults to 3072.
	KeySize int
	// KeyAlgorithm is the algorithm the generated private keys use.
	//
	// [OPTIONAL] - Defaults to RSA.
	KeyAlgorithm KeyAlgorithm
	// Now is the clock that dates the certificates.
	//
	// [OPTIONAL] - Defaults to time.Now.
	Now func() time.Time
}

var _ config.Config[FactoryConfig] = FactoryConfig{}

// DefaultFactoryConfig returns the default configuration for a Factory.
func DefaultFactoryConfig() FactoryConfig {
	return FactoryConfig{
		LoaderConfig:  DefaultLoaderConfig,
		KeySize:       3072,
		KeyAlgorithm:  KeyAlgorithmRSA,
		AllowKeyReuse: new(false),
		Now:           time.Now,
	}
}

// Override implements [config.Config].
func (f FactoryConfig) Override(other FactoryConfig) FactoryConfig {
	f.KeySize = override.Numeric(f.KeySize, other.KeySize)
	f.KeyAlgorithm = override.String(f.KeyAlgorithm, other.KeyAlgorithm)
	f.Hosts = override.Slice(f.Hosts, other.Hosts)
	f.AllowKeyReuse = override.Nil(f.AllowKeyReuse, other.AllowKeyReuse)
	f.Now = override.Nil(f.Now, other.Now)
	f.LoaderConfig = f.LoaderConfig.Override(other.LoaderConfig)
	return f
}

// Validate implements [config.Config].
func (f FactoryConfig) Validate() error {
	v := validate.New()
	v.Positive("key_size", f.KeySize)
	v.Exec(f.KeyAlgorithm.validate)
	v.NotNil("allow_key_reuse", f.AllowKeyReuse)
	v.NotNil("now", f.Now)
	v.Exec(f.LoaderConfig.Validate)
	return v.Error()
}

// Factory generates self-signed certificates.
type Factory struct {
	// Loader reads back the certificates and keys the Factory writes.
	Loader Loader
	cfg    FactoryConfig
	// caMu serializes CreateCAPairIfMissing, which the listeners of the Core call at
	// once.
	caMu sync.Mutex
}

// NewFactory creates a new Factory.
func NewFactory(configs ...FactoryConfig) (*Factory, error) {
	cfg, err := config.New(DefaultFactoryConfig(), configs...)
	if err != nil {
		return nil, err
	}
	loader, err := NewLoader(cfg.LoaderConfig)
	if err != nil {
		return nil, err
	}
	cfg.LoaderConfig = loader.cfg
	cfg.FS = loader.cfg.FS
	return &Factory{cfg: cfg, Loader: *loader}, nil
}

// Config returns the configuration the Factory was built with. The returned copy is
// inert: changing it does not change what the Factory generates.
func (f *Factory) Config() FactoryConfig { return f.cfg }

// CreateCAPair creates a new CA certificate and its private key.
func (f *Factory) CreateCAPair() error {
	key, err := f.caKey()
	if err != nil {
		return err
	}
	b, err := f.signCACert(key)
	if err != nil {
		return err
	}
	return f.writePEM(f.cfg.CACertPath, true, xpem.FromCertBytes(b))
}

func (f *Factory) signCACert(key crypto.Signer) ([]byte, error) {
	now := f.cfg.Now()
	base, err := newBasex509(now)
	if err != nil {
		return nil, err
	}
	base.NotAfter = now.AddDate(caYears, 0, 0)
	base.BasicConstraintsValid = true
	base.IsCA = true
	base.MaxPathLen = 1
	base.KeyUsage |= x509.KeyUsageCertSign
	base.KeyUsage |= x509.KeyUsageContentCommitment
	base.SignatureAlgorithm = signatureAlgorithm(key)
	return x509.CreateCertificate(rand.Reader, base, base, key.Public(), key)
}

// caKey generates the CA private key and writes it to CAKeyPath, or reads back the key
// already there when AllowKeyReuse permits it.
func (f *Factory) caKey() (crypto.Signer, error) {
	certExists, err := f.cfg.FS.Exists(f.cfg.CACertPath)
	if err != nil {
		return nil, err
	}
	keyExists, err := f.cfg.FS.Exists(f.cfg.CAKeyPath)
	if err != nil {
		return nil, err
	}
	if !certExists && !keyExists {
		key, err := f.cfg.KeyAlgorithm.GenerateKey(f.cfg.KeySize)
		if err != nil {
			return nil, err
		}
		p, err := xpem.FromPrivateKey(key)
		if err != nil {
			return nil, err
		}
		if err = f.writePEM(f.cfg.CAKeyPath, false, p); err != nil {
			return nil, err
		}
		return key, nil
	}
	if !*f.cfg.AllowKeyReuse {
		return nil, errors.Newf(
			"CA key %s already exists, but reuse is not allowed",
			f.cfg.CAKeyPath,
		)
	}
	return f.readCAKey()
}

func (f *Factory) readCAKey() (crypto.Signer, error) {
	p, err := f.readPEM(f.cfg.CAKeyPath)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errors.Newf("CA key %s contains no PEM data", f.cfg.CAKeyPath)
	}
	key, err := xpem.ToPrivateKey(p)
	if err != nil {
		return nil, err
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, errors.Newf("CA key %s cannot sign certificates", f.cfg.CAKeyPath)
	}
	return signer, nil
}

// CreateCAPairIfMissing creates the CA certificate and its private key if the
// certificate does not exist. An existing certificate is left untouched, even without
// its key. When AllowKeyReuse is set, a new certificate is signed with the existing
// key. Otherwise an existing key is replaced, with a warning. It is safe to call from
// many goroutines at once.
func (f *Factory) CreateCAPairIfMissing() error {
	f.caMu.Lock()
	defer f.caMu.Unlock()
	exists, err := f.cfg.FS.Exists(f.cfg.CACertPath)
	if err != nil || exists {
		return err
	}
	keyExists, err := f.cfg.FS.Exists(f.cfg.CAKeyPath)
	if err != nil {
		return err
	}
	if keyExists && *f.cfg.AllowKeyReuse {
		key, rErr := f.readCAKey()
		if rErr != nil {
			return rErr
		}
		b, sErr := f.signCACert(key)
		if sErr != nil {
			return sErr
		}
		return f.writePEM(f.cfg.CACertPath, true, xpem.FromCertBytes(b))
	}
	if keyExists {
		f.cfg.L.Warn(
			"replacing CA key: the CA certificate is missing and key reuse is not allowed",
			zap.String("key", f.cfg.CAKeyPath),
		)
	}
	return f.replacePair(f.cfg.CACertPath, f.cfg.CAKeyPath, f.writeCAPair)
}

func (f *Factory) writeCAPair(certPath, keyPath string) error {
	key, err := f.cfg.KeyAlgorithm.GenerateKey(f.cfg.KeySize)
	if err != nil {
		return err
	}
	b, err := f.signCACert(key)
	if err != nil {
		return err
	}
	return f.writeKeyAndCert(certPath, keyPath, key, b)
}

func (f *Factory) pairExists(certPath, keyPath string) (bool, error) {
	certExists, err := f.cfg.FS.Exists(certPath)
	if err != nil || !certExists {
		return false, err
	}
	return f.cfg.FS.Exists(keyPath)
}

// CreateAll creates everything a Core needs to serve securely: the CA pair if it does
// not exist, and the node pair if CreateNodePairIfStale finds it stale. Callers that do
// not own the files on disk must not use it. Each error wraps ErrInvalid.
func (f *Factory) CreateAll() error {
	if err := f.CreateCAPairIfMissing(); err != nil {
		return errors.Mark(err, ErrInvalid)
	}
	return errors.Mark(f.CreateNodePairIfStale(), ErrInvalid)
}

// CreateMissing creates the CA pair and the node pair where neither file of a pair
// exists. It never changes a file on disk, so a caller that does not own the files can
// use it. When only one file of a pair exists, it creates nothing and returns an error
// that names both files. Each error wraps ErrInvalid.
func (f *Factory) CreateMissing() error {
	return errors.Mark(f.createMissing(), ErrInvalid)
}

func (f *Factory) createMissing() error {
	if err := f.CheckCAPair(); err != nil {
		return err
	}
	exists, err := f.wholePair(f.cfg.NodeCertPath, f.cfg.NodeKeyPath)
	if err != nil {
		return err
	}
	if err = f.CreateCAPairIfMissing(); err != nil || exists {
		return err
	}
	return f.replaceNodePair(f.cfg.Hosts)
}

// CheckCAPair returns an error that wraps ErrInvalid and names both files when only one
// of the CA certificate and its private key exists.
func (f *Factory) CheckCAPair() error {
	_, err := f.wholePair(f.cfg.CACertPath, f.cfg.CAKeyPath)
	return errors.Mark(err, ErrInvalid)
}

// wholePair returns whether both files exist, and an error when only one does.
func (f *Factory) wholePair(certPath, keyPath string) (bool, error) {
	certExists, err := f.cfg.FS.Exists(certPath)
	if err != nil {
		return false, err
	}
	keyExists, err := f.cfg.FS.Exists(keyPath)
	if err != nil || certExists == keyExists {
		return certExists && keyExists, err
	}
	has, lacks := certPath, keyPath
	if keyExists {
		has, lacks = keyPath, certPath
	}
	return false, errors.Newf(
		"%s has %s but not %s. Put %s back, or move %s to another folder",
		f.cfg.CertsDir, has, lacks, lacks, has,
	)
}

// CreateNodePairIfStale creates the node certificate and its private key if either does
// not exist, and replaces them when the existing certificate is not a leaf the CA
// signed or does not cover every host in Hosts. It also renews a certificate that a
// Factory made and that ends within RenewBefore, for the hosts of the old certificate
// too. When it cannot, for example because the CA key is absent or the CA ends first,
// it keeps the old pair and logs a warning. Any other certificate is left untouched.
// Callers that do not own
// the files on disk must not use it.
func (f *Factory) CreateNodePairIfStale() error {
	exists, err := f.pairExists(f.cfg.NodeCertPath, f.cfg.NodeKeyPath)
	if err != nil {
		return err
	}
	if !exists {
		return f.replaceNodePair(f.cfg.Hosts)
	}
	c, _, err := f.Loader.LoadNodePair()
	if err != nil {
		return err
	}
	cas, err := f.Loader.LoadCAs()
	if err != nil {
		return err
	}
	if err = checkIssuedBy(c, cas); err != nil {
		f.cfg.L.Warn(
			"replacing node certificate and key: they do not chain to the CA",
			zap.Error(err),
			zap.String("cert", f.cfg.AbsoluteNodeCertPath()),
			zap.String("key", f.cfg.AbsoluteNodeKeyPath()),
		)
		if rErr := f.replaceNodePair(f.cfg.Hosts); rErr != nil {
			return errors.Wrapf(
				rErr,
				"node certificate %s does not chain to the CA (%v), and replacing it "+
					"failed. Restore the CA key at %s, or replace the node certificate "+
					"and key by hand",
				f.cfg.AbsoluteNodeCertPath(),
				err,
				f.cfg.AbsoluteCAKeyPath(),
			)
		}
		return nil
	}
	uncovered := f.uncoveredHosts(c)
	if len(uncovered) == 0 {
		f.renewNodePair(c)
		return nil
	}
	f.cfg.L.Info(
		"replacing node certificate and key: they do not cover every configured listener",
		zap.Strings("uncovered_hosts", uncovered),
		zap.String("cert", f.cfg.AbsoluteNodeCertPath()),
		zap.String("key", f.cfg.AbsoluteNodeKeyPath()),
	)
	return f.replaceNodePair(f.cfg.Hosts)
}

// renewNodePair replaces the node pair when a Factory made its certificate c and c ends
// soon.
func (f *Factory) renewNodePair(c *x509.Certificate) {
	if c.Subject.String() != nodeSubject.String() ||
		f.cfg.Now().Before(c.NotAfter.Add(-RenewBefore)) {
		return
	}
	fields := []zap.Field{
		zap.Time("expires", c.NotAfter),
		zap.String("cert", f.cfg.AbsoluteNodeCertPath()),
	}
	ca, err := f.signNodePairAgain(c)
	if err != nil {
		f.cfg.L.Warn(
			"failed to renew the node certificate, the Core keeps the one that it has",
			append(fields, zap.Error(err))...,
		)
		return
	}
	if ca.NotAfter.Before(f.cfg.Now().Add(nodeLifetime)) {
		f.cfg.L.Warn(
			"renewed the node certificate and key, but the CA expires before the new "+
				"certificate. Replace the CA before then",
			append(fields, zap.Time("ca_expires", ca.NotAfter))...,
		)
		return
	}
	f.cfg.L.Info("renewed the node certificate and key", fields...)
}

// signNodePairAgain replaces the node pair for the hosts of c too, and returns the CA.
func (f *Factory) signNodePairAgain(c *x509.Certificate) (*x509.Certificate, error) {
	ca, _, err := f.Loader.LoadCAPair()
	if err != nil {
		return nil, err
	}
	if err = c.CheckSignatureFrom(ca); err != nil {
		return nil, errors.Wrap(err, "the CA key did not sign the certificate")
	}
	// No client accepts a certificate after its CA ends, so a new one gives no time.
	if !ca.NotAfter.After(c.NotAfter) {
		return nil, errors.Newf(
			"the CA expires at %s, so a new certificate does not help. Replace the CA",
			ca.NotAfter.Format(time.RFC3339),
		)
	}
	return ca, f.replaceNodePair(lo.Uniq(slices.Concat(
		f.cfg.Hosts,
		c.DNSNames,
		lo.Map(c.IPAddresses, func(ip net.IP, _ int) string { return ip.String() }),
	)))
}

// checkIssuedBy returns an error unless one of cas signed c and c is not self-issued.
// OpenSSL reads a leaf whose subject matches its issuer as self-signed and rejects it,
// even when a trusted CA signed it.
func checkIssuedBy(c *x509.Certificate, cas []*x509.Certificate) error {
	if bytes.Equal(c.RawSubject, c.RawIssuer) {
		return errors.Newf("certificate subject %s matches its issuer", c.Subject)
	}
	for _, ca := range cas {
		if c.CheckSignatureFrom(ca) == nil {
			return nil
		}
	}
	return errors.New("no CA certificate signed the certificate")
}

func (f *Factory) replaceNodePair(hosts []string) error {
	return f.replacePair(
		f.cfg.NodeCertPath,
		f.cfg.NodeKeyPath,
		func(certPath, keyPath string) error {
			return f.writeNodePair(certPath, keyPath, hosts)
		},
	)
}

// replacePair writes a new pair beside the current one with write, then renames it over
// the current one.
func (f *Factory) replacePair(
	certPath, keyPath string,
	write func(certPath, keyPath string) error,
) error {
	nextCert, nextKey := certPath+nextSuffix, keyPath+nextSuffix
	if err := xfs.Remove(f.cfg.FS, nextCert); err != nil {
		return err
	}
	if err := xfs.Remove(f.cfg.FS, nextKey); err != nil {
		return err
	}
	if err := write(nextCert, nextKey); err != nil {
		return err
	}
	if err := xfs.Replace(f.cfg.FS, nextKey, keyPath); err != nil {
		return err
	}
	return xfs.Replace(f.cfg.FS, nextCert, certPath)
}

// uncoveredHosts returns the hosts in Hosts that c is not valid for, using the same
// matcher a client applies during a handshake.
func (f *Factory) uncoveredHosts(c *x509.Certificate) []string {
	var uncovered []string
	for _, h := range f.cfg.Hosts {
		if c.VerifyHostname(h) != nil {
			uncovered = append(uncovered, h)
		}
	}
	return uncovered
}

// CreateNodePair creates a new node certificate and its private key.
func (f *Factory) CreateNodePair() error {
	return f.writeNodePair(f.cfg.NodeCertPath, f.cfg.NodeKeyPath, f.cfg.Hosts)
}

// writeNodePair generates a key, signs a certificate for hosts with the CA, and writes
// both to the given paths. The CA follows in the file of the certificate, so a Core
// that serves the file sends both.
func (f *Factory) writeNodePair(certPath, keyPath string, hosts []string) error {
	ca, caPrivate, err := f.Loader.LoadCAPair()
	if err != nil {
		return err
	}
	nodeKey, err := f.cfg.KeyAlgorithm.GenerateKey(f.cfg.KeySize)
	if err != nil {
		return err
	}
	b, err := f.signNodeCert(ca, caPrivate, nodeKey, hosts)
	if err != nil {
		return err
	}
	return f.writeKeyAndCert(certPath, keyPath, nodeKey, b, ca.Raw)
}

// writeKeyAndCert writes the key, and the certificates in the order given to one file.
func (f *Factory) writeKeyAndCert(
	certPath, keyPath string,
	key crypto.Signer,
	certs ...[]byte,
) error {
	keyP, err := xpem.FromPrivateKey(key)
	if err != nil {
		return err
	}
	if err = f.writePEM(keyPath, false, keyP); err != nil {
		return err
	}
	return f.writePEM(certPath, false, lo.Map(
		certs,
		func(b []byte, _ int) *pem.Block { return xpem.FromCertBytes(b) },
	)...)
}

// SignNodeCert signs an in-memory node certificate for the given hosts using the CA,
// without touching the filesystem. The caller supplies the hosts because they vary per
// listener. The chain of the certificate ends with the CA, so a client that has never
// seen the Core can read it.
func (f *Factory) SignNodeCert(hosts []string) (*tls.Certificate, error) {
	// A missing CA fails before the key, which takes much longer to make.
	ca, caPrivate, err := f.Loader.LoadCAPair()
	if err != nil {
		return nil, err
	}
	nodeKey, err := f.cfg.KeyAlgorithm.GenerateKey(f.cfg.KeySize)
	if err != nil {
		return nil, err
	}
	b, err := f.signNodeCert(ca, caPrivate, nodeKey, hosts)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(b)
	if err != nil {
		return nil, err
	}
	return &tls.Certificate{
		Certificate: [][]byte{b, ca.Raw},
		PrivateKey:  nodeKey,
		Leaf:        leaf,
	}, nil
}

func (f *Factory) signNodeCert(
	ca *x509.Certificate,
	caPrivate crypto.PrivateKey,
	nodeKey crypto.Signer,
	hosts []string,
) ([]byte, error) {
	if len(hosts) == 0 {
		return nil, errors.Wrap(validate.ErrValidation, "no hosts provided")
	}
	now := f.cfg.Now()
	base, err := newBasex509(now)
	if err != nil {
		return nil, err
	}
	base.NotAfter = now.Add(nodeLifetime)
	base.Subject = nodeSubject
	base.SignatureAlgorithm = signatureAlgorithm(caPrivate)
	base.ExtKeyUsage = []x509.ExtKeyUsage{
		x509.ExtKeyUsageServerAuth,
		x509.ExtKeyUsageClientAuth,
	}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			base.IPAddresses = append(base.IPAddresses, ip)
		} else {
			base.DNSNames = append(base.DNSNames, h)
		}
	}
	return x509.CreateCertificate(rand.Reader, base, ca, nodeKey.Public(), caPrivate)
}

func (f *Factory) readPEM(p string) (*pem.Block, error) {
	var b *pem.Block
	if err := f.withFile(p, f.readFlag(), func(file xfs.File) (err error) {
		b, err = xpem.Read(file)
		return err
	}); err != nil {
		return nil, err
	}
	return b, nil
}

func (f *Factory) writePEM(p string, multi bool, blocks ...*pem.Block) error {
	var existing []*pem.Block
	if err := f.withFile(p, f.writeFlag(), func(file xfs.File) (err error) {
		if existing, err = xpem.ReadMany(file); err != nil || len(existing) > 0 {
			return err
		}
		return xpem.Write(file, blocks...)
	}); err != nil || len(existing) == 0 {
		return err
	}
	if !multi {
		return errors.Newf(
			"file %s already contains a PEM block, and multi is false",
			p,
		)
	}
	return f.replacePEM(p, slices.Concat(existing, blocks))
}

// replacePEM writes blocks beside p and renames them over p, so a failed write leaves
// the blocks p already holds.
func (f *Factory) replacePEM(p string, blocks []*pem.Block) error {
	next := p + nextSuffix
	if err := xfs.Remove(f.cfg.FS, next); err != nil {
		return err
	}
	if err := f.withFile(next, f.writeFlag(), func(file xfs.File) error {
		if err := xpem.Write(file, blocks...); err != nil {
			return err
		}
		return file.Sync()
	}); err != nil {
		return err
	}
	return xfs.Replace(f.cfg.FS, next, p)
}

func (f *Factory) withFile(p string, flag int, fn func(fs xfs.File) error) (err error) {
	file, err := f.cfg.FS.Open(p, flag)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Combine(err, file.Close())
	}()
	err = fn(file)
	return err
}

func (f *Factory) writeFlag() int {
	if *f.cfg.AllowKeyReuse {
		return os.O_CREATE | os.O_RDWR
	}
	return os.O_CREATE | os.O_RDWR | os.O_EXCL
}

func (f *Factory) readFlag() int { return os.O_RDONLY }
