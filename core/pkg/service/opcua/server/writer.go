// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package server

import (
	"context"
	"net"
	"strings"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/handle"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/validate"
)

// Writer creates, updates, and deletes OPC UA servers in the transaction given to
// Service.NewWriter.
type Writer struct {
	tx         gorp.Tx
	status     status.Writer
	statuses   *status.Service
	table      *gorp.Table[Key, *Server]
	named      group.NamedTable[Key, *Server]
	handled    group.HandledTable[Key, *Server]
	certs      *certificate.Service
	dispatcher actions.Dispatcher[Key, Action]
}

// WithDispatchKey returns a copy of the writer that stamps dispatchKey onto the
// broadcasts it emits, so the client that sent the write recognizes its own echo.
func (w Writer) WithDispatchKey(dispatchKey string) Writer {
	w.dispatcher = w.dispatcher.WithDispatchKey(dispatchKey)
	return w
}

// WithRenameIfTaken returns a copy of the writer. When rename is true, its creates give
// a free name, such as "PLC (1)", to a server whose name is taken.
func (w Writer) WithRenameIfTaken(rename bool) Writer {
	w.named.RenameIfTaken = rename
	return w
}

// WithHandlesLater returns a copy of the writer whose creates leave an empty handle
// empty. An upgrade uses it, and then calls Service.FillHandles, which orders the
// records before they choose.
func (w Writer) WithHandlesLater() Writer {
	w.handled.FillLater = true
	return w
}

// check returns a validation error when s breaks a rule of the schema, or when its
// endpoint has a bracketed host that is not an IPv6 address.
func check(s Server) error {
	if err := s.Validate(); err != nil {
		return err
	}
	v := validate.New()
	v.Ternary(
		"connection.endpoint",
		!validIPv6Host(s.Connection.Endpoint),
		"has an IPv6 host that is not an IPv6 address",
	)
	return v.Error()
}

// validIPv6Host reports false when endpoint has a bracketed host that is not an IPv6
// address.
func validIPv6Host(endpoint string) bool {
	rest, ok := strings.CutPrefix(endpoint, "opc.tcp://[")
	if !ok {
		return true
	}
	host, _, ok := strings.Cut(rest, "]")
	ip := net.ParseIP(host)
	return ok && ip != nil && strings.Contains(host, ":")
}

// checkPrivateKeys refuses a login certificate or a client certificate that has no
// private key, because the Driver signs with both.
func (w Writer) checkPrivateKeys(ctx context.Context, s Server) error {
	keys := make(map[string]certificate.Key, 2)
	if auth, ok := s.Connection.Auth.Variant.(CertificateAuth); ok {
		keys["connection.auth.certificate"] = auth.Certificate
	}
	if c, ok := securedChannel(s.Connection); ok && c.ClientCertificate != nil {
		keys["connection.security.client_certificate"] = *c.ClientCertificate
	}
	v := validate.New()
	for path, key := range keys {
		var c certificate.Certificate
		if err := w.certs.NewRetrieve().
			Where(certificate.MatchKeys(key)).
			Entry(&c).
			Exec(ctx, w.tx); err != nil {
			return err
		}
		v.Ternaryf(
			path,
			!hasPrivateKey(c),
			"certificate %q has no private key",
			c.Base().Name,
		)
	}
	return v.Error()
}

func hasPrivateKey(c certificate.Certificate) bool {
	switch v := c.Variant.(type) {
	case certificate.StoredCertificate:
		return v.PrivateKey != nil
	case certificate.FileCertificate:
		return v.PrivateKeyFile != nil
	default:
		return false
	}
}

func (w Writer) setStatus(ctx context.Context, s Server) error {
	var st Status
	err := w.statuses.NewRetrieve[StatusDetails]().
		Where(status.MatchOwners[StatusDetails](s.ResourceID())).
		Entry(&st).
		Exec(ctx, w.tx)
	if errors.Is(err, query.ErrNotFound) {
		st = status.Pending(s.ResourceID(), StatusDetails{Server: s.Key})
	} else if err != nil {
		return err
	}
	st.Name = s.Name
	st.Details.Rack = s.Rack
	return w.status.Set(ctx, &st)
}

// Create stores s and writes a pending status when it has none. An existing status
// takes the name and rack of s. A server with a nil key gets a new one. It returns a
// validation error when s is invalid, its key exists, or its name is taken, or when its
// rack, password, or certificates do not exist. After the transaction commits, Create
// broadcasts a create action that carries the stored server.
func (w Writer) Create(ctx context.Context, s *Server) error {
	if s.Key == uuid.Nil() {
		s.Key = uuid.New()
	}
	if err := check(*s); err != nil {
		return err
	}
	if err := w.checkGroup(ctx, *s); err != nil {
		return err
	}
	if err := w.handled.Take(ctx, w.tx, s, w.named.RenameIfTaken); err != nil {
		return err
	}
	if err := w.named.Create(ctx, w.tx, s); err != nil {
		return err
	}
	if err := w.checkPrivateKeys(ctx, *s); err != nil {
		return err
	}
	if err := w.setStatus(ctx, *s); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, s.Key, NewCreateAction(CreatePayload{Server: *s}))
	return nil
}

// Apply applies the actions to the server stored under key and attaches them to the
// transaction of w, so its commit broadcasts them with the dispatch key of w. Each
// action edits only its path of the server that the transaction reads, so edits to
// other paths that committed before it survive. An empty action list does nothing.
// Apply returns an error wrapping validate.ErrValidation when an action is a create or
// the result is invalid or has a taken name, and an error wrapping query.ErrNotFound
// when no server is stored under key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) error {
	if len(acts) == 0 {
		return nil
	}
	return w.update(ctx, key, func(s Server) (Server, error) {
		return Reduce(s, acts...)
	}, acts...)
}

// update applies change to the server stored under key and broadcasts acts, the actions
// that change applies. A rename or rack move updates the status, or writes a pending
// one when it is missing. With no acts, a new name keeps the handle.
func (w Writer) update(
	ctx context.Context,
	key Key,
	change func(Server) (Server, error),
	acts ...Action,
) error {
	var prev, next Server
	var left bool
	var followed handle.Handle
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Server](key)).
		ChangeErr(func(_ gorp.Context, s *Server) (*Server, error) {
			prev = *s
			updated, err := change(*s)
			if err == nil && len(acts) > 0 {
				followed, err = w.handled.Follow(ctx, w.tx, s, &updated)
			}
			if err != nil {
				return nil, err
			}
			if group.KeptOnMove(
				s.Rack.ResourceID(),
				updated.Rack.ResourceID(),
				s.Group,
				updated.Group,
			) {
				updated.Group, left = nil, true
			}
			updated.Key = key
			if err := check(updated); err != nil {
				return nil, err
			}
			next = updated
			return &updated, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return group.SiblingError(err)
	}
	if len(acts) > 0 {
		w.dispatcher.Attach(w.tx, key, acts...)
	}
	group.AttachFollowed(w.dispatcher, w.tx, key, followed, NewSetAction)
	if left {
		w.leaveGroup(key)
	}
	if err := w.checkPrivateKeys(ctx, next); err != nil {
		return err
	}
	if err := w.checkGroup(ctx, next); err != nil {
		return err
	}
	if next.Name != prev.Name || next.Rack != prev.Rack {
		if err := w.setStatus(ctx, next); err != nil {
			return err
		}
	}
	return nil
}

// replace stores s, read from a file, over the server that id names, and fills s with
// the stored server. After the transaction commits, replace broadcasts a create action
// that carries it.
func (w Writer) replace(ctx context.Context, id resource.ID, s *Server) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	if err = w.update(ctx, key, func(stored Server) (Server, error) {
		s.Handle = stored.Handle
		return *s, nil
	}); err != nil {
		return err
	}
	if err = gorp.BindValue(w.table.NewRetrieve().
		Where(gorp.MatchKeys[Key, *Server](key)), s).
		Exec(ctx, w.tx); err != nil {
		return err
	}
	w.dispatcher.Attach(w.tx, key, NewCreateAction(CreatePayload{Server: *s}))
	return nil
}

// Delete removes the servers stored under keys with their statuses. Delete is
// idempotent.
func (w Writer) Delete(ctx context.Context, keys ...Key) error {
	return w.table.NewDelete().
		Where(gorp.MatchKeys[Key, *Server](keys...)).
		Exec(ctx, w.tx)
}

// leaveGroup broadcasts that the record with key left its group. It carries no
// dispatch key, so the client that moved the record applies it too.
func (w Writer) leaveGroup(key Key) {
	w.dispatcher.WithDispatchKey("").Attach(
		w.tx,
		key,
		NewSetAction(SetPayload{Path: []string{"group"}}),
	)
}

func (w Writer) checkGroup(ctx context.Context, s Server) error {
	return group.CheckMember(
		ctx,
		w.tx,
		s.Group,
		resource.TypeOPCUAServer,
		new(s.Rack.ResourceID()),
	)
}

// securedChannel returns the settings of a signed or encrypted connection, or false
// for a connection without security.
func securedChannel(c Connection) (SecuredChannel, bool) {
	switch v := c.Security.Variant.(type) {
	case SignSecurity:
		return v.SecuredChannel, true
	case SignAndEncryptSecurity:
		return v.SecuredChannel, true
	default:
		return SecuredChannel{}, false
	}
}
