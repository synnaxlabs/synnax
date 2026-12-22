// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil opens an in-memory storage layer for specs.
package testutil

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/testutil"
)

// Layer is an in-memory storage layer that runs until it closes.
type Layer struct {
	*storage.Layer
	close func() error
}

// OpenLayer opens an in-memory storage layer with overrides and runs it until Close or
// until ctx ends. ctx must outlive the Layer. The caller must call Close. Its part size
// of 1 byte makes each switch of the pointer log move the sealed segment records of its
// head to a part.
func OpenLayer(ctx context.Context, overrides ...storage.LayerConfig) Layer {
	cfgs := append(
		[]storage.LayerConfig{{
			InMemory:    new(true),
			LogFileSize: 8 << 20,
			PartSize:    telem.Byte,
		}},
		overrides...,
	)
	l := lo.Must(storage.OpenLayer(ctx, cfgs...))
	stop := testutil.GoRun(ctx, l.Run)
	return Layer{
		Layer: l,
		close: func() error { return errors.Join(stop(), l.Close(ctx)) },
	}
}

// Close stops the run of the Layer, then closes it. It shadows storage.Layer.Close.
func (l Layer) Close() error { return l.close() }
