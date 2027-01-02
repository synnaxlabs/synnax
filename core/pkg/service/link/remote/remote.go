// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package remote calls the other Core of a link, and logs in again when its session
// ends.
package remote

import (
	"context"
	"io"
	"sync"
	"uuid"

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/http"
)

// Core is the other Core of a link. It logs in for the first call, and again after its
// session ended. It is safe for concurrent use.
type Core struct {
	svc     *link.Service
	key     link.Key
	mu      sync.Mutex
	session *link.Session
}

// NewCore returns the other Core of the link with key in svc. The caller must close it.
func NewCore(svc *link.Service, key link.Key) *Core { return &Core{svc: svc, key: key} }

func (c *Core) open(ctx context.Context) (*link.Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session == nil {
		session, err := c.svc.Session(ctx, c.key)
		if err != nil {
			return nil, err
		}
		c.session = session
	}
	return c.session, nil
}

// check forgets session when err says that it ended.
func (c *Core) check(session *link.Session, err error) {
	if !errors.IsAny(err, auth.ErrInvalidToken, auth.ErrExpiredToken) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session == session {
		c.session = nil
	}
}

// Close logs out.
func (c *Core) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session != nil {
		c.session.Close()
		c.session = nil
	}
}

// Send calls the unary route at path with req and returns its response. It returns the
// errors of link.Session.Send.
func (c *Core) Send[RQ, RS any](
	ctx context.Context,
	path string,
	req RQ,
) (res RS, err error) {
	session, err := c.open(ctx)
	if err != nil {
		return res, err
	}
	res, err = session.Send[RQ, RS](ctx, path, req)
	c.check(session, err)
	return res, err
}

// Download calls the unary route at path with req and returns the bytes of its response
// in contentType. The caller must close them. It returns the errors of
// link.Session.Download.
func (c *Core) Download[RQ any](
	ctx context.Context,
	path, contentType string,
	req RQ,
) (io.ReadCloser, error) {
	session, err := c.open(ctx)
	if err != nil {
		return nil, err
	}
	body, err := session.Download(ctx, path, contentType, req)
	c.check(session, err)
	return body, err
}

// Stream opens the stream route at path, whose messages codec encodes. It returns the
// errors of link.Session.Stream.
func (c *Core) Stream[RQ, RS freighter.Payload](
	ctx context.Context,
	path string,
	codec http.Codec,
) (freighter.ClientStream[RQ, RS], error) {
	session, err := c.open(ctx)
	if err != nil {
		return nil, err
	}
	stream, err := session.Stream[RQ, RS](ctx, path, codec)
	c.check(session, err)
	return stream, err
}

// Identity tells a Core from every other one, and from itself without its samples.
type Identity struct {
	// ClusterKey is the cluster key of the Core. A Core that is rebuilt from a backup
	// keeps it.
	ClusterKey uuid.UUID `json:"cluster_key"`
	// StoreKey is the key of the store that holds the samples of the Core. A Core that
	// is rebuilt from a backup has a new one.
	StoreKey string `json:"store_key"`
}

// Identity returns the identity of the Core. A new route of the link can lead to
// another Core, and a Core can be rebuilt, so ask again after each failed call.
func (c *Core) Identity(ctx context.Context) (Identity, error) {
	return c.Send[struct{}, Identity](
		ctx, "/api/v1/connectivity/check", struct{}{},
	)
}
