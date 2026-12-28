// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package host speaks to the host of a Git repository, such as GitHub or GitLab. It
// reads branches and downloads packs over HTTPS and SSH, and asks the host about a
// credential. It stores nothing.
package host

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	nethttp "net/http"
	"strings"
	"time"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/sideband"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/http"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
)

var (
	// ErrCredential is returned when the host refuses the credential.
	ErrCredential = errors.New("the host refused the credential")
	// ErrRepository is returned when the host finds no repository at the address that
	// the credential can read.
	ErrRepository = errors.Wrap(query.ErrNotFound, "the host found no repository")
	// ErrBranch is returned when the repository holds other branches than the one
	// asked for.
	ErrBranch = errors.Wrap(query.ErrNotFound, "the repository has no such branch")
	// ErrCommit is returned when the host does not give the commit asked for, because
	// it does not have it or gives only commits at the head of a branch.
	ErrCommit = errors.Wrap(query.ErrNotFound, "the host does not give the commit")
	// ErrUnsupported is returned when the host shows its branches but refuses the way
	// that this package asks for a pack.
	ErrUnsupported = errors.New("the host refused the fetch")
	// ErrSilent is returned when the host sends nothing for too long.
	ErrSilent = errors.New("the host does not answer")
	// ErrCertificate is returned when the client does not trust the certificate of the
	// host.
	ErrCertificate = errors.New("the certificate of the host is not trusted")
)

// protocol is the fetch half of the Git protocol over one transport.
type protocol interface {
	AdvertisedReferencesContext(ctx context.Context) (*packp.AdvRefs, error)
	UploadPack(
		ctx context.Context,
		req *packp.UploadPackRequest,
	) (*packp.UploadPackResponse, error)
	io.Closer
}

// Session is a connection to one repository. It ends with the context that opened it,
// and is not safe for concurrent use.
type Session struct {
	protocol protocol
	refs     *packp.AdvRefs
}

// newSession reads the branches of the repository that p connects to. It closes p when
// that fails.
func newSession(ctx context.Context, p protocol) (*Session, error) {
	refs, err := p.AdvertisedReferencesContext(ctx)
	if errors.Is(err, transport.ErrEmptyRemoteRepository) {
		return &Session{protocol: p, refs: packp.NewAdvRefs()}, nil
	}
	if err != nil {
		return nil, errors.Combine(explain(ctx, err), p.Close())
	}
	return &Session{protocol: p, refs: refs}, nil
}

// Head returns the hash of the commit at the head of branch. It returns "" when the
// repository holds no commit yet, and ErrBranch when it holds only other branches.
func (s *Session) Head(branch string) (string, error) {
	if len(s.refs.References) == 0 {
		return "", nil
	}
	hash, ok := s.refs.References[plumbing.NewBranchReferenceName(branch).String()]
	if !ok {
		return "", errors.Wrapf(ErrBranch, "%q", branch)
	}
	return hash.String(), nil
}

// Pack downloads the commit with hash want and each object that it reaches, as a Git
// pack. It leaves out what the commits in haves reach, so the caller must hold all of
// that. The caller closes the pack before it closes the session.
func (s *Session) Pack(
	ctx context.Context,
	want string,
	haves []string,
) (io.ReadCloser, error) {
	req := packp.NewUploadPackRequestFromCapabilities(s.refs.Capabilities)
	req.Wants = []plumbing.Hash{plumbing.NewHash(want)}
	for _, h := range haves {
		req.Haves = append(req.Haves, plumbing.NewHash(h))
	}
	if s.refs.Capabilities.Supports(capability.NoProgress) {
		if err := req.Capabilities.Set(capability.NoProgress); err != nil {
			return nil, err
		}
	}
	res, err := s.protocol.UploadPack(ctx, req)
	if err != nil {
		err = explain(ctx, err)
		if answer, ok := errors.AsType[*http.Err](err); ok &&
			answer.StatusCode() == nethttp.StatusBadRequest {
			err = errors.Wrap(ErrUnsupported, err.Error())
		}
		return nil, err
	}
	p := pack{ctx: ctx, Reader: res, Closer: res}
	switch {
	case req.Capabilities.Supports(capability.Sideband64k):
		p.Reader = sideband.NewDemuxer(sideband.Sideband64k, res)
	case req.Capabilities.Supports(capability.Sideband):
		p.Reader = sideband.NewDemuxer(sideband.Sideband, res)
	}
	return p, nil
}

// Close closes the session.
func (s *Session) Close() error { return s.protocol.Close() }

// pack reads a pack from the host and explains the errors of its connection.
type pack struct {
	ctx context.Context
	io.Reader
	io.Closer
}

func (p pack) Read(b []byte) (int, error) {
	n, err := p.Reader.Read(b)
	if err == nil || errors.Is(err, io.EOF) {
		return n, err
	}
	return n, explain(p.ctx, err)
}

// explain returns err with the error of this package that names its cause, if one does.
func explain(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}
	// This type of go-git hides its cause from errors.Is.
	if hidden, ok := errors.AsType[*plumbing.UnexpectedError](err); ok {
		err = hidden.Err
	}
	if line, ok := errors.AsType[*pktline.ErrorLine](err); ok &&
		strings.Contains(line.Text, "not our ref") {
		return errors.Wrap(ErrCommit, line.Text)
	}
	switch {
	case errors.Is(err, transport.ErrAuthenticationRequired),
		errors.Is(err, transport.ErrAuthorizationFailed):
		return ErrCredential
	case errors.Is(err, transport.ErrRepositoryNotFound):
		return ErrRepository
	}
	if c, ok := errors.AsType[x509.CertificateInvalidError](err); ok &&
		c.Reason == x509.Expired {
		// The text of err holds the current time, so it is never the same twice.
		return errors.Wrapf(
			ErrCertificate,
			"it is valid from %s to %s",
			c.Cert.NotBefore.Format(time.RFC3339),
			c.Cert.NotAfter.Format(time.RFC3339),
		)
	}
	if c, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return errors.Wrap(ErrCertificate, c.Err.Error())
	}
	if timeout, ok := errors.AsType[net.Error](err); ok && timeout.Timeout() {
		return errors.Wrap(ErrSilent, err.Error())
	}
	return err
}
