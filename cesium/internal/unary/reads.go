// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unary

import (
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/domain"
	"github.com/synnaxlabs/cesium/internal/index"
	"github.com/synnaxlabs/x/config"
)

// Reads opens the iterators of one channel on the pointer log layout, and holds the
// offset tables that they share. It lives as long as the channel. Reads is safe for
// concurrent use.
type Reads struct {
	ins      alamos.Instrumentation
	ch       channel.Channel
	src      domain.Source
	resolver *offsetResolver
}

// NewReads returns the Reads of ch, whose cursors src opens.
func NewReads(
	ins alamos.Instrumentation,
	ch channel.Channel,
	src domain.Source,
) *Reads {
	return &Reads{
		ins:      ins,
		ch:       ch,
		src:      src,
		resolver: newOffsetResolver(ch.DataType, ins),
	}
}

// OpenIterator opens an iterator over the channel, which takes its stamps from idx.
func (r *Reads) OpenIterator(
	idx *index.Domain,
	cfgs ...IteratorConfig,
) (*Iterator, error) {
	cfg, err := config.New(IteratorConfig{AutoChunkSize: 1e5}, cfgs...)
	if err != nil {
		return nil, err
	}
	return newIterator(r.ins, r.ch, r.src, idx, r.resolver, cfg), nil
}
