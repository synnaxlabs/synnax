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
	"slices"
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/opcua/server/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypeOPCUAServer }

// Match reports false: OPC UA servers have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: the import leaves out a binding with no channel.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:    resource.TypeOPCUAServer,
		Version: versions.Latest,
		Links:   versions.Links,
	}
}

// Decode decodes env into an OPC UA server that its Write stores over opts.Record, or
// makes with a new key on opts.Rack. A binding with no channel is left out. An unknown
// envelope version is a path-scoped validation error.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	srv, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		if err := opts.CheckTree(resource.TypeOPCUAServer); err != nil {
			return resource.ID{}, err
		}
		srv.Group = opts.Group
		if _, err := s.table.DropDangling(ctx, tx, &srv); err != nil {
			return resource.ID{}, err
		}
		w := s.NewWriter(tx).WithRenameIfTaken(opts.RenameIfTaken)
		if opts.Record != nil {
			if err := w.replace(ctx, *opts.Record, &srv); err != nil {
				return resource.ID{}, err
			}
			return srv.ResourceID(), nil
		}
		var err error
		if srv.Rack, srv.Project, err = hardware.OwnersOf(opts); err != nil {
			return resource.ID{}, err
		}
		keyBindings(Server{}, &srv)
		if err := w.Create(ctx, &srv); err != nil {
			return resource.ID{}, err
		}
		return srv.ResourceID(), nil
	}, nil
}

// keyBindings gives each binding of s, read from a file, its key: its channel key. An
// unresolved binding of s becomes the binding of stored that the Driver resolved it to,
// so that the file it came from does not undo that.
func keyBindings(stored Server, s *Server) {
	for i := range s.Reads {
		s.Reads[i].Key = s.Reads[i].Channel.String()
	}
	for i := range s.Writes {
		s.Writes[i].Key = s.Writes[i].Channel.String()
	}
	unresolved := make([]Unresolved, 0, len(s.Unresolved))
	for _, u := range s.Unresolved {
		switch b := u.Variant.(type) {
		case ReadUnresolved:
			i := slices.IndexFunc(stored.Reads, func(r Read) bool {
				return r.Channel == b.Channel && r.Field == b.Field &&
					resolves(r.Node, b.Node)
			})
			if i >= 0 {
				s.Reads = append(s.Reads, stored.Reads[i])
				continue
			}
			b.Key = b.Channel.String()
			u.Variant = b
		case WriteUnresolved:
			i := slices.IndexFunc(stored.Writes, func(w Write) bool {
				return w.Channel == b.Channel && resolves(w.Node, b.Node)
			})
			if i >= 0 {
				s.Writes = append(s.Writes, stored.Writes[i])
				continue
			}
			b.Key = b.Channel.String()
			u.Variant = b
		}
		unresolved = append(unresolved, u)
	}
	s.Unresolved = unresolved
}

// resolves reports whether node, which names its namespace by URI, can be what the
// Driver resolved unresolved to, which names it by index: both hold one identifier.
func resolves(node, unresolved string) bool {
	_, body, err := splitNamespace(node)
	if err != nil {
		return false
	}
	_, identifier, ok := strings.Cut(unresolved, ";")
	if !ok {
		return false
	}
	normalized, err := normalizeIdentifier(identifier)
	return err == nil && normalized == body
}
