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
	"slices"

	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/validate"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// server.
func (CreatePayload) Handle(Server) (Server, error) {
	return Server{}, actions.CoreOnlyError("an OPC UA server create")
}

// Handle trusts only the certificate of p on the server and changes no other field. A
// pin of the certificate that the server already pins confirms it, or changes nothing
// when p is unconfirmed. It returns a validation error when the connection is not
// secured, its endpoint or policy differs from p, or it pins another certificate or
// disables validation.
func (p PinPayload) Handle(s Server) (Server, error) {
	channel, ok := securedChannel(s.Connection)
	if !ok {
		return Server{}, trustError("connection.security", "is not secured")
	}
	if s.Connection.Endpoint != p.Endpoint {
		return Server{}, trustError(
			"connection.endpoint",
			"differs from the endpoint that the Driver connected to",
		)
	}
	if channel.Policy != p.Policy {
		return Server{}, trustError(
			"connection.security.policy",
			"differs from the policy that the Driver connected with",
		)
	}
	switch v := channel.ServerTrust.Variant.(type) {
	case FirstUseTrust:
	case PinnedTrust:
		if v.Certificate != p.Certificate {
			return Server{}, trustError(
				"connection.security.server_trust",
				"pins another certificate",
			)
		}
		if p.Unconfirmed {
			return s, nil
		}
	default:
		return Server{}, trustError(
			"connection.security.server_trust",
			"does not trust the first certificate",
		)
	}
	return withTrust(s, channel, PinnedTrust{
		Certificate: p.Certificate,
		Unconfirmed: p.Unconfirmed,
	}), nil
}

// Handle makes the secured connection of s accept any server certificate. It returns
// a validation error when the connection is not secured.
func (DisableValidationPayload) Handle(s Server) (Server, error) {
	return setTrust(s, ValidationDisabledTrust{})
}

// Handle makes the secured connection of s trust the first certificate it receives. It
// returns a validation error when the connection is not secured.
func (ResetTrustPayload) Handle(s Server) (Server, error) {
	return setTrust(s, FirstUseTrust{})
}

func setTrust(s Server, trust TrustVariant) (Server, error) {
	channel, ok := securedChannel(s.Connection)
	if !ok {
		return Server{}, trustError("connection.security", "is not secured")
	}
	return withTrust(s, channel, trust), nil
}

func withTrust(s Server, channel SecuredChannel, trust TrustVariant) Server {
	channel.ServerTrust = Trust{Variant: trust}
	if _, ok := s.Connection.Security.Variant.(SignSecurity); ok {
		s.Connection.Security.Variant = SignSecurity{SecuredChannel: channel}
	} else {
		s.Connection.Security.Variant = SignAndEncryptSecurity{SecuredChannel: channel}
	}
	return s
}

// Handle moves the unresolved binding with the key of p into the reads or writes, with
// the node of p as its node ID. It returns s unchanged when no unresolved binding has
// the key, its node ID is not the from of p, or the endpoint of s is not the endpoint
// of p. The writer then refuses a moved binding that duplicates a read or write of the
// same node.
func (p ResolvePayload) Handle(s Server) (Server, error) {
	i := slices.IndexFunc(s.Unresolved, func(u Unresolved) bool {
		return u.PatchKey() == p.Key
	})
	if i < 0 || s.Connection.Endpoint != p.Endpoint {
		return s, nil
	}
	switch v := s.Unresolved[i].Variant.(type) {
	case ReadUnresolved:
		if v.Node != p.From {
			return s, nil
		}
		v.Node = p.Node
		s.Reads = append(slices.Clone(s.Reads), v.Read)
	case WriteUnresolved:
		if v.Node != p.From {
			return s, nil
		}
		v.Node = p.Node
		s.Writes = append(slices.Clone(s.Writes), v.Write)
	}
	s.Unresolved = slices.Delete(slices.Clone(s.Unresolved), i, i+1)
	return s, nil
}

func trustError(path, msg string) error {
	return validate.PathedError(errors.Wrap(validate.ErrValidation, msg), path)
}

// Handle applies the set to the server.
func (p SetPayload) Handle(s Server) (Server, error) {
	return apply(s, patch.Set(p))
}

// Handle applies the remove to the server.
func (p RemovePayload) Handle(s Server) (Server, error) {
	return apply(s, patch.Remove(p))
}

// Handle applies the insert to the server.
func (p InsertPayload) Handle(s Server) (Server, error) {
	return apply(s, patch.Insert(p))
}

// Handle applies the move to the server.
func (p MovePayload) Handle(s Server) (Server, error) {
	return apply(s, patch.Move(p))
}

// apply refuses an action that changes the server trust, as only the trust actions
// change it. An action that secures a connection without security may start it at first
// use.
func apply[A patch.Action](s Server, a A) (Server, error) {
	before, wasSecured := securedChannel(s.Connection)
	c, err := patch.Begin(a)
	if err == nil {
		err = s.Patch(c)
	}
	if err != nil {
		return Server{}, err
	}
	after, secured := securedChannel(s.Connection)
	_, firstUse := after.ServerTrust.Variant.(FirstUseTrust)
	switch {
	case !secured:
	case wasSecured && after.ServerTrust == before.ServerTrust:
	case !wasSecured && firstUse:
	default:
		return Server{}, trustError(
			"connection.security.server_trust",
			"changes only through a trust action",
		)
	}
	return s, nil
}
