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
	"fmt"
	"net"
	"slices"
	"strings"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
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

// prepare validates s and normalizes the node ID of each binding. Beyond the schema
// rules, it refuses a bracketed endpoint host that is not an IPv6 address, a malformed
// field path, two reads on one node and field, two writes to one node, a
// binding whose key is not its channel key, two unresolved bindings with one key, and
// an unresolved binding whose node ID does not name its namespace by index.
func prepare(s *Server) error {
	if err := s.Validate(); err != nil {
		return err
	}
	v := validate.New()
	v.Ternary(
		"connection.endpoint",
		!validIPv6Host(s.Connection.Endpoint),
		"has an IPv6 host that is not an IPv6 address",
	)
	prepareReads(v, s.Reads)
	prepareWrites(v, s.Writes)
	prepareUnresolved(v, s)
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

type readKey struct{ node, field string }

func prepareReads(v *validate.Validator, reads []Read) {
	keys := make(set.Set[readKey], len(reads))
	for i := range reads {
		r := &reads[i]
		path := fmt.Sprintf("reads.%d", i)
		checkKey(v, path, r.Key, r.Channel)
		v.Ternary(path+".field", !validFieldPath(r.Field), "is not a valid field path")
		node, err := normalizeNode(r.Node)
		if err != nil {
			v.Exec(func() error { return validate.PathedError(err, path+".node") })
			continue
		}
		r.Node = node
		k := readKey{node: node, field: r.Field}
		v.Ternaryf(path, keys.Contains(k), "duplicates the read of %s", node)
		keys.Add(k)
	}
}

func prepareWrites(v *validate.Validator, writes []Write) {
	nodes := make(set.Set[string], len(writes))
	for i := range writes {
		w := &writes[i]
		path := fmt.Sprintf("writes.%d", i)
		checkKey(v, path, w.Key, w.Channel)
		node, err := normalizeNode(w.Node)
		if err != nil {
			v.Exec(func() error { return validate.PathedError(err, path+".node") })
			continue
		}
		w.Node = node
		v.Ternaryf(path, nodes.Contains(node), "duplicates the write to %s", node)
		nodes.Add(node)
	}
}

// prepareUnresolved refuses the unresolved bindings that would fail as reads or writes
// after the scan task resolves them. It compares node IDs in canonical form but stores
// them as sent.
func prepareUnresolved(v *validate.Validator, s *Server) {
	reads := make(set.Set[readKey], len(s.Unresolved))
	writes := make(set.Set[string], len(s.Unresolved))
	readChannels := make(set.Set[channel.Key], len(s.Reads))
	for _, r := range s.Reads {
		readChannels.Add(r.Channel)
	}
	writeChannels := make(set.Set[channel.Key], len(s.Writes))
	for _, w := range s.Writes {
		writeChannels.Add(w.Channel)
	}
	keys := make(set.Set[string], len(s.Unresolved))
	for i, u := range s.Unresolved {
		path := fmt.Sprintf("unresolved.%d", i)
		key := u.PatchKey()
		v.Ternary(path+".key", keys.Contains(key), "must be unique")
		keys.Add(key)
		switch b := u.Variant.(type) {
		case ReadUnresolved:
			checkKey(v, path, b.Key, b.Channel)
			v.Ternary(
				path+".field",
				!validFieldPath(b.Field),
				"is not a valid field path",
			)
			node, err := normalizeUnresolvedNode(b.Node)
			if err != nil {
				v.Exec(func() error { return validate.PathedError(err, path+".node") })
				continue
			}
			k := readKey{node: node, field: b.Field}
			v.Ternaryf(path, reads.Contains(k), "duplicates the read of %s", b.Node)
			v.Ternary(
				path+".channel",
				readChannels.Contains(b.Channel),
				"must be unique",
			)
			reads.Add(k)
			readChannels.Add(b.Channel)
		case WriteUnresolved:
			checkKey(v, path, b.Key, b.Channel)
			node, err := normalizeUnresolvedNode(b.Node)
			if err != nil {
				v.Exec(func() error { return validate.PathedError(err, path+".node") })
				continue
			}
			v.Ternaryf(
				path,
				writes.Contains(node),
				"duplicates the write to %s",
				b.Node,
			)
			v.Ternary(
				path+".channel",
				writeChannels.Contains(b.Channel),
				"must be unique",
			)
			writes.Add(node)
			writeChannels.Add(b.Channel)
		}
	}
}

// checkKey refuses a binding whose key is not its channel key, so that patch actions
// address each binding by its channel.
func checkKey(v *validate.Validator, path, key string, ch channel.Key) {
	v.Ternary(path+".key", key != ch.String(), "must be the channel key")
}

// validFieldPath reports whether field is empty or is names joined by '.', where each
// name is not empty and '&' escapes the next character.
func validFieldPath(field string) bool {
	if field == "" {
		return true
	}
	empty := true
	for i := 0; i < len(field); i++ {
		switch field[i] {
		case '&':
			if i == len(field)-1 {
				return false
			}
			i++
			empty = false
		case '.':
			if empty {
				return false
			}
			empty = true
		default:
			empty = false
		}
	}
	return !empty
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
	if err := prepare(s); err != nil {
		return err
	}
	if err := w.checkGroup(ctx, *s); err != nil {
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
// other paths that committed before it survive. A set of a whole list replaces edits to
// that list that committed before it. An insert or remove by key does not check the
// content of the entry. A resolve does nothing to a binding that a user removed, or
// whose node ID a user edited, after the scan read it. When the Core stores a read or
// write node ID in another form than an action set it, Apply adds a set of the stored
// reads or writes after the actions and returns the sets it added. Unresolved node IDs
// are stored as sent. An empty action list does nothing. Apply returns an error
// wrapping validate.ErrValidation when an action is a create or the result is invalid
// or has a taken name, and an error wrapping query.ErrNotFound when no server is stored
// under key.
func (w Writer) Apply(ctx context.Context, key Key, acts ...Action) ([]Action, error) {
	if len(acts) == 0 {
		return nil, nil
	}
	var reduced Server
	stored, err := w.update(ctx, key, func(s Server) (Server, error) {
		next, err := Reduce(s, acts...)
		// prepare normalizes the bindings in place, so keep copies to compare.
		reduced = next
		reduced.Reads = slices.Clone(next.Reads)
		reduced.Writes = slices.Clone(next.Writes)
		return next, err
	})
	if err != nil {
		return nil, err
	}
	var added []Action
	set := func(path string, value any) {
		added = append(added, NewSetAction(SetPayload{
			Path:  []string{path},
			Value: value,
		}))
	}
	if !slices.Equal(reduced.Reads, stored.Reads) {
		set("reads", stored.Reads)
	}
	if !slices.Equal(reduced.Writes, stored.Writes) {
		set("writes", stored.Writes)
	}
	w.dispatcher.Attach(w.tx, key, slices.Concat(acts, added)...)
	return added, nil
}

// update applies change to the server stored under key. A rename or rack move updates
// the status, or writes a pending one when it is missing.
func (w Writer) update(
	ctx context.Context,
	key Key,
	change func(Server) (Server, error),
) (Server, error) {
	var prev, next Server
	var left bool
	if err := w.table.NewUpdate().
		Where(gorp.MatchKeys[Key, *Server](key)).
		ChangeErr(func(_ gorp.Context, s *Server) (*Server, error) {
			prev = *s
			updated, err := change(*s)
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
			if err := prepare(&updated); err != nil {
				return nil, err
			}
			next = updated
			return &updated, nil
		}).
		Exec(ctx, w.tx); err != nil {
		return Server{}, group.SiblingError(err)
	}
	if left {
		w.leaveGroup(key)
	}
	if err := w.checkPrivateKeys(ctx, next); err != nil {
		return Server{}, err
	}
	if err := w.checkGroup(ctx, next); err != nil {
		return Server{}, err
	}
	if next.Name != prev.Name || next.Rack != prev.Rack {
		if err := w.setStatus(ctx, next); err != nil {
			return Server{}, err
		}
	}
	return next, nil
}

// replace stores s, read from a file, over the server that id names, and fills s with
// the stored server. After the transaction commits, replace broadcasts a create action
// that carries it.
func (w Writer) replace(ctx context.Context, id resource.ID, s *Server) error {
	key, err := resource.ParseUUIDKey(id)
	if err != nil {
		return err
	}
	if _, err = w.update(ctx, key, func(stored Server) (Server, error) {
		keyBindings(stored, s)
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
