// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package file provides a certificate source that serves a PEM cert/key pair from disk,
// hot-reloading on change so rotation needs no restart.
package file

import (
	"crypto/tls"
	"io"
	"os"
	"sync"

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/security/cert"
	"github.com/synnaxlabs/x/encoding"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// SourceType is the configuration token selecting the file source.
const SourceType = "file"

// NewSource builds a file source serving the PEM pair at certPath and keyPath, reading
// them through fs. While changed files do not load, the source keeps the last pair that
// did, and logs a warning to ins once for each change. The source is a cert.Reloader.
// It
// returns validate.ErrValidation if either path is empty.
func NewSource(
	ins alamos.Instrumentation,
	fs xfs.FS,
	certPath, keyPath string,
) (cert.Source, error) {
	if certPath == "" || keyPath == "" {
		return nil, errors.Wrap(
			validate.ErrValidation,
			"file source requires both a cert and a key path",
		)
	}
	if fs == nil {
		fs = xfs.Default
	}
	return &source{ins: ins, fs: fs, certPath: certPath, keyPath: keyPath}, nil
}

var _ cert.Reloader = (*source)(nil)

// source serves a certificate from PEM files, reloading them when they change so
// certificate rotation needs no restart.
type source struct {
	ins      alamos.Instrumentation
	fs       xfs.FS
	certPath string
	keyPath  string
	mu       sync.Mutex
	cached   *tls.Certificate
	loaded   version
	// failed is the last failure that the source logged since cached loaded.
	failed failure
	// reloadErr is why cached is not the pair in the files.
	reloadErr error
}

// version holds the modification times of the files in Unix nanoseconds, which tell one
// state of the files from another.
type version struct{ cert, key int64 }

type failure struct {
	version version
	message string
}

// GetCertificate implements cert.Source.
func (s *source) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, err := s.version()
	if err == nil && s.cached != nil && v == s.loaded {
		s.failed, s.reloadErr = failure{}, nil
		return s.cached, nil
	}
	var c *tls.Certificate
	if err == nil {
		c, err = s.load()
	}
	if err == nil {
		s.cached, s.loaded, s.failed, s.reloadErr = c, v, failure{}, nil
		return c, nil
	}
	if s.cached == nil {
		return nil, err
	}
	s.reloadErr = err
	// A replacement of two files has a moment when they do not match, and a repair can
	// keep the modification times, so each handshake tries again.
	if f := (failure{version: v, message: err.Error()}); f != s.failed {
		s.failed = f
		s.ins.L.Warn(
			"failed to load the changed certificate files, the listener keeps the "+
				"certificate that it has",
			zap.String("cert", s.certPath),
			zap.String("key", s.keyPath),
			zap.Time("expires", s.cached.Leaf.NotAfter),
			zap.Error(err),
		)
	}
	return s.cached, nil
}

// ReloadError implements cert.Reloader.
func (s *source) ReloadError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reloadErr
}

func (s *source) version() (v version, err error) {
	if v.cert, err = s.modTime(s.certPath); err != nil {
		return version{}, err
	}
	if v.key, err = s.modTime(s.keyPath); err != nil {
		return version{}, err
	}
	return v, nil
}

func (s *source) modTime(path string) (int64, error) {
	info, err := s.fs.Stat(path)
	if err != nil {
		return 0, err
	}
	return info.ModTime().UnixNano(), nil
}

func (s *source) load() (*tls.Certificate, error) {
	certPEM, err := s.readAll(s.certPath)
	if err != nil {
		return nil, err
	}
	keyPEM, err := s.readAll(s.keyPath)
	if err != nil {
		return nil, err
	}
	c, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

func (s *source) readAll(path string) (b []byte, err error) {
	f, err := s.fs.Open(path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Combine(err, f.Close()) }()
	b, err = io.ReadAll(f)
	return encoding.TrimBOM(b), err
}
