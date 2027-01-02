// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link

import (
	"context"
	"io"
	"uuid"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/version"
	"github.com/synnaxlabs/x/errors"
	xhttp "github.com/synnaxlabs/x/http"
)

// Session is a login on the other Core of a link. It can do all that the user of the
// link can do there, and it lives through a cut of the link.
//
// A call fails with ErrDown when it never left this Core, and with an error that wraps
// freighter.ErrInterrupted when the other Core may have acted on it. The error also
// wraps auth.ErrInvalidToken or auth.ErrExpiredToken once the session has ended, which
// a new route or secret of the link and its delete do too. Look for these two first,
// and open a new Session then.
type Session struct {
	svc    *Service
	peer   *peer
	client *http.Client
	opened openedSession
}

// Session logs in to the other Core of the link with key. The caller must close the
// Session. It returns an error that wraps ErrDown when it cannot log in, and the error
// of ctx when ctx ends first.
func (s *Service) Session(ctx context.Context, key Key) (*Session, error) {
	p, ok := s.peer(key)
	if !ok {
		return nil, ErrDown
	}
	if refusal := p.refusal.Load(); refusal != nil {
		return nil, *refusal
	}
	client, err := s.client(p)
	if err != nil {
		return nil, err
	}
	opened, err := s.openSessionOn(ctx, p, nil)
	if err != nil {
		return nil, errors.Combine(ctx.Err(), err)
	}
	return &Session{svc: s, peer: p, client: client, opened: opened}, nil
}

// User returns the user on the other Core that the Session acts as.
func (s *Session) User() user.User { return s.opened.user }

// Core asks the other Core for the key of its cluster, and returns an error when that
// Core does not say it. A link can get another route, so only the session that a caller
// works with says which Core it works on.
func (s *Session) Core(ctx context.Context) (uuid.UUID, error) {
	name := s.peer.link.Load().Name
	res, err := checkRelease(ctx, s.client, name, version.Get())
	if err != nil {
		return uuid.Nil(), s.explain(err)
	}
	if res.ClusterKey == uuid.Nil() {
		return uuid.Nil(), errors.Newf("%s did not say which Core it is", name)
	}
	return res.ClusterKey, nil
}

// Send calls the unary route at path with req and returns its response.
func (s *Session) Send[RQ, RS any](
	ctx context.Context,
	path string,
	req RQ,
) (RS, error) {
	res, err := s.client.Send[RQ, RS](ctx, path, s.opened.token, req)
	return res, s.explain(err)
}

// Download calls the unary route at path with req and returns the bytes of its response
// in contentType. The caller must close them. Bytes that were cut short end with an
// error of a call, not with io.EOF.
func (s *Session) Download[RQ any](
	ctx context.Context,
	path, contentType string,
	req RQ,
) (io.ReadCloser, error) {
	body, err := s.client.Download(ctx, path, s.opened.token, contentType, req)
	if err != nil {
		return nil, s.explain(err)
	}
	return download{ReadCloser: body, session: s}, nil
}

// download is the bytes of a response to a call of session.
type download struct {
	io.ReadCloser
	session *Session
}

// Read implements io.Reader.
func (d download) Read(p []byte) (int, error) {
	n, err := d.ReadCloser.Read(p)
	if errors.Is(err, io.EOF) {
		return n, err
	}
	return n, d.session.explain(err)
}

// Stream opens the stream route at path, whose messages codec encodes, or returns the
// error with which the other Core refuses it. The stream is that of http.Client.Stream:
// it ends with ctx, and with an error that is not io.EOF when the link is cut.
func (s *Session) Stream[RQ, RS freighter.Payload](
	ctx context.Context,
	path string,
	codec xhttp.Codec,
) (freighter.ClientStream[RQ, RS], error) {
	stream, err := s.client.Stream[RQ, RS](ctx, path, s.opened.token, codec)
	return stream, s.explain(err)
}

// Close logs out. A Core that it cannot reach ends the session after its own idle
// timeout. So does the Core of a link that got another route or secret, because the new
// route can lead to a Core that must not see the token.
func (s *Session) Close() { s.svc.logOut(s.peer, s.opened) }

// explain adds to the error of a call what Session promises. An answer that was cut
// short is an interruption. A link that has another route or secret, or is gone, ended
// the session. That joins err, because err says whether the call left this Core.
func (s *Session) explain(err error) error {
	if errors.Is(err, io.ErrUnexpectedEOF) {
		err = errors.Combine(interruptedError{name: s.peer.link.Load().Name}, err)
	}
	if err != nil && s.peer.ctx.Err() != nil {
		return errors.Join(auth.ErrSessionEnded, err)
	}
	return err
}
