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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypeModbusServer }

// Match reports false: Modbus servers have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: the import leaves out a binding with no channel.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:    resource.TypeModbusServer,
		Version: versions.Latest,
		Links:   versions.Links,
	}
}

// Decode decodes env into a Modbus server that its Write stores over opts.Record, or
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
		if err := opts.CheckTree(resource.TypeModbusServer); err != nil {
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

// keyBindings gives a key to each binding of s, read from a file, that has none. A
// binding on the channel of a binding of stored takes its key.
func keyBindings(stored Server, s *Server) {
	hardware.KeyBindings(stored.Reads, s.Reads, func(b *Read) (*string, channel.Key) {
		return &b.Key, b.Channel
	})
	hardware.KeyBindings(
		stored.Writes,
		s.Writes,
		func(b *Write) (*string, channel.Key) {
			return &b.Key, b.Channel
		},
	)
}
