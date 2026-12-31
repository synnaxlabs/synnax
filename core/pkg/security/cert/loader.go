// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cert

import (
	"crypto"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"io"
	"io/fs"
	"os"
	"path"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/x/config"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// LoaderConfig is the configuration for creating a new Loader.
type LoaderConfig struct {
	// Instrumentation is used for logging, tracing, and metrics.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	// FS is the filesystem to use.
	//
	// [OPTIONAL] - Defaults to an FS that makes owner-only files.
	FS xfs.FS
	// CertsDir is the directory where the certificates are stored.
	//
	// [OPTIONAL] - Defaults to /usr/local/synnax/certs.
	CertsDir string
	// CAKeyPath is the path to the CA private key. This is relative to CertsDir.
	//
	// [OPTIONAL] - Defaults to ca.key.
	CAKeyPath string
	// CACertPath is the path to the CA certificate. This is relative to CertsDir.
	//
	// [OPTIONAL] - Defaults to ca.crt.
	CACertPath string
	// NodeKeyPath is the path to the node private key. This is relative to CertsDir.
	//
	// [OPTIONAL] - Defaults to node.key.
	NodeKeyPath string
	// NodeCertPath is the path to the node certificate. This is relative to CertsDir.
	//
	// [OPTIONAL] - Defaults to node.crt.
	NodeCertPath string
}

var (
	_ config.Config[LoaderConfig] = LoaderConfig{}
	// DefaultLoaderConfig is the default configuration for a Loader. Its FS creates
	// the certificates directory as 0700 and the files in it as 0600.
	DefaultLoaderConfig = LoaderConfig{
		CertsDir:     "/usr/local/synnax/certs",
		CAKeyPath:    "ca.key",
		CACertPath:   "ca.crt",
		NodeKeyPath:  "node.key",
		NodeCertPath: "node.crt",
		FS:           xfs.NewDefault(xfs.UserRWX, xfs.UserRW),
	}
)

// AbsoluteCAKeyPath returns the path to the CA private key, CertsDir included.
func (lc LoaderConfig) AbsoluteCAKeyPath() string {
	return path.Join(lc.CertsDir, lc.CAKeyPath)
}

// AbsoluteNodeKeyPath returns the path to the node private key, CertsDir included.
func (lc LoaderConfig) AbsoluteNodeKeyPath() string {
	return path.Join(lc.CertsDir, lc.NodeKeyPath)
}

// AbsoluteNodeCertPath returns the path to the node certificate, CertsDir included.
func (lc LoaderConfig) AbsoluteNodeCertPath() string {
	return path.Join(lc.CertsDir, lc.NodeCertPath)
}

// Override implements [config.Config].
func (lc LoaderConfig) Override(other LoaderConfig) LoaderConfig {
	lc.CertsDir = override.String(lc.CertsDir, other.CertsDir)
	lc.CAKeyPath = override.String(lc.CAKeyPath, other.CAKeyPath)
	lc.CACertPath = override.String(lc.CACertPath, other.CACertPath)
	lc.NodeKeyPath = override.String(lc.NodeKeyPath, other.NodeKeyPath)
	lc.NodeCertPath = override.String(lc.NodeCertPath, other.NodeCertPath)
	lc.FS = override.Nil(lc.FS, other.FS)
	lc.Instrumentation = override.Zero(lc.Instrumentation, other.Instrumentation)
	return lc
}

// Validate implements [config.Config].
func (lc LoaderConfig) Validate() error {
	v := validate.New()
	v.NotEmptyString("certs_dir", lc.CertsDir)
	v.NotEmptyString("ca_key_path", lc.CAKeyPath)
	v.NotEmptyString("ca_cert_path", lc.CACertPath)
	v.NotEmptyString("node_key_path", lc.NodeKeyPath)
	v.NotEmptyString("node_cert_path", lc.NodeCertPath)
	v.NotNil("fs", lc.FS)
	return v.Error()
}

// Loader reads the certificates and keys a Core serves and signs with from the
// filesystem. It never writes; Factory creates the files it reads.
type Loader struct{ cfg LoaderConfig }

// NewLoader creates a new Loader using the given configuration. Returns an error if the
// configuration is invalid. If the directory at LoaderConfig.CertsDir does not exist,
// it is created.
func NewLoader(configs ...LoaderConfig) (*Loader, error) {
	cfg, err := config.New(DefaultLoaderConfig, configs...)
	if err != nil {
		return nil, err
	}
	if cfg.FS, err = cfg.FS.Sub(cfg.CertsDir); err != nil {
		return nil, err
	}
	return &Loader{cfg: cfg}, nil
}

// LoadCAPair loads the CA certificate and its private key. If multiple certificates are
// found in the CA certificate file, the first one is used.
func (l *Loader) LoadCAPair() (*x509.Certificate, crypto.PrivateKey, error) {
	c, k, err := l.loadX509(l.cfg.CACertPath, l.cfg.CAKeyPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, errors.Wrap(err, "CA certificate not found")
	} else if err != nil {
		return nil, nil, err
	}
	return c, k, nil
}

// LoadCAs loads every CA certificate in the CA certificate file, in file order. Bytes
// that are not a PEM block are ignored. Each error wraps ErrInvalid.
func (l *Loader) LoadCAs() (certs []*x509.Certificate, err error) {
	defer func() { err = errors.Mark(err, ErrInvalid) }()
	certBytes, err := l.readAll(l.cfg.CACertPath)
	if err != nil {
		return nil, err
	}
	for {
		var block *pem.Block
		if block, certBytes = pem.Decode(certBytes); block == nil {
			return certs, nil
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		certs = append(certs, cert)
	}
}

// LoadNodePair loads the node certificate and its private key.
func (l *Loader) LoadNodePair() (*x509.Certificate, crypto.PrivateKey, error) {
	c, k, err := l.loadX509(l.cfg.NodeCertPath, l.cfg.NodeKeyPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, errors.Wrap(err, "node certificate not found")
	} else if err != nil {
		return nil, nil, err
	}
	return c, k, nil
}

// LoadNodeTLS loads the node TLS certificate. Each error wraps ErrInvalid.
func (l *Loader) LoadNodeTLS() (*tls.Certificate, error) {
	c, err := l.loadTLS(l.cfg.NodeCertPath, l.cfg.NodeKeyPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errors.Wrap(err, "node certificate not found")
	} else if err != nil {
		return nil, err
	}
	return c, nil
}

// TrustAnchorsPEM returns the certificates a client verifies this Core against: the CA
// that signs every certificate the Core issues, and the node certificate a Core with an
// externally issued identity serves directly. Either one may be absent, and a client
// accepts a chain to any of them. It returns validate.ErrValidation if neither exists.
func (l *Loader) TrustAnchorsPEM() ([]byte, error) {
	var anchors []byte
	for _, p := range []string{l.cfg.CACertPath, l.cfg.NodeCertPath} {
		exists, err := l.cfg.FS.Exists(p)
		if err != nil {
			return nil, err
		}
		if !exists {
			continue
		}
		b, err := l.readAll(p)
		if err != nil {
			return nil, err
		}
		if len(anchors) > 0 && anchors[len(anchors)-1] != '\n' {
			anchors = append(anchors, '\n')
		}
		anchors = append(anchors, b...)
	}
	if len(anchors) == 0 {
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"no trust anchors found in %s",
			l.cfg.CertsDir,
		)
	}
	return anchors, nil
}

func (l *Loader) loadX509(
	certPath, keyPath string,
) (*x509.Certificate, crypto.PrivateKey, error) {
	c, err := l.loadTLS(certPath, keyPath)
	if err != nil {
		return nil, nil, err
	}
	certParsed, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		return nil, nil, err
	}
	return certParsed, c.PrivateKey, nil
}

func (l *Loader) loadTLS(certPath, keyPath string) (_ *tls.Certificate, err error) {
	defer func() { err = errors.Mark(err, ErrInvalid) }()
	certPEM, err := l.readAll(certPath)
	if err != nil {
		return nil, err
	}
	keyPEM, err := l.readAll(keyPath)
	if err != nil {
		return nil, err
	}
	c, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (l *Loader) readAll(name string) ([]byte, error) {
	f, err := l.cfg.FS.Open(name, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := f.Close(); err != nil {
			l.cfg.L.Error(
				"failed to close file",
				zap.String("path", name),
				zap.Error(err),
			)
		}
	}()
	data, err := io.ReadAll(f)
	// pem.Decode does not find a block after a byte order mark on the same line.
	return encoding.TrimBOM(data), err
}
