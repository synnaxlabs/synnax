// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package camera

import (
	"context"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/hardware"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera/versions"
	"github.com/synnaxlabs/x/set"
)

var _ imex.ImportExporter = (*Service)(nil)

// Type implements imex.ImportExporter.
func (*Service) Type() resource.Type { return resource.TypeRTSPCamera }

// Match reports false: RTSP cameras have no Console-era file shape to recognize.
func (*Service) Match(map[string]any) bool { return false }

// RequiresLinks reports false: the import leaves out a binding with no channel.
func (*Service) RequiresLinks() bool { return false }

// Format implements imex.Importer.
func (*Service) Format(string) imex.Format {
	return imex.Format{
		Type:    resource.TypeRTSPCamera,
		Version: versions.Latest,
		Links:   versions.Links,
	}
}

// Decode decodes env into an RTSP camera that its Write stores over opts.Record, or
// makes with a new key on opts.Rack. A binding with no channel is left out. An unknown
// envelope version is a path-scoped validation error.
func (s *Service) Decode(ctx context.Context, env imex.Envelope) (imex.Write, error) {
	c, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return nil, err
	}
	return func(
		ctx context.Context,
		tx gorp.Tx,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		if err := opts.CheckTree(resource.TypeRTSPCamera); err != nil {
			return resource.ID{}, err
		}
		if _, err := s.table.DropDangling(ctx, tx, &c); err != nil {
			return resource.ID{}, err
		}
		c.Group = opts.Group
		w := s.NewWriter(tx).WithRenameIfTaken(opts.RenameIfTaken)
		if opts.Record != nil {
			if err := w.replace(ctx, *opts.Record, &c); err != nil {
				return resource.ID{}, err
			}
			return c.ResourceID(), nil
		}
		var err error
		if c.Rack, c.Project, err = hardware.OwnersOf(opts); err != nil {
			return resource.ID{}, err
		}
		keyBindings(Camera{}, &c)
		if err := w.Create(ctx, &c); err != nil {
			return resource.ID{}, err
		}
		return c.ResourceID(), nil
	}, nil
}

// keyBindings gives a key to each binding of c, read from a file, that has none: the
// key of the binding of stored on the same channel, or else a new one. It never gives a
// key that c already holds.
func keyBindings(stored Camera, c *Camera) {
	used := make(set.Set[string], len(c.Reads))
	for _, r := range c.Reads {
		used.Add(r.Key)
	}
	byChannel := make(map[channel.Key]string, len(stored.Reads))
	for _, r := range stored.Reads {
		if !used.Contains(r.Key) {
			byChannel[r.Channel] = r.Key
		}
	}
	for i := range c.Reads {
		r := &c.Reads[i]
		if r.Key != "" {
			continue
		}
		if r.Key = byChannel[r.Channel]; r.Key == "" {
			r.Key = uuid.New().String()
		}
		delete(byChannel, r.Channel)
	}
}
