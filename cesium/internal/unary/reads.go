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
// offset tables that they share. Each range is read in the type of its segment, so the
// segments of the channel can hold several types. It lives as long as the channel.
// Reads is safe for concurrent use.
type Reads struct {
	ins      alamos.Instrumentation
	ch       channel.Channel
	resolver *offsetResolver
}

// NewReads returns the Reads of ch.
func NewReads(ins alamos.Instrumentation, ch channel.Channel) *Reads {
	return &Reads{ins: ins, ch: ch, resolver: newRangeResolver(ch.DataType, ins)}
}

// CheckIteratorConfig returns the error that OpenIterator returns for cfgs, or nil
// when OpenIterator takes them.
func CheckIteratorConfig(cfgs ...IteratorConfig) error {
	_, err := config.New(defaultIteratorConfig, cfgs...)
	return err
}

// defaultIteratorConfig is the config that the configs of an open override.
var defaultIteratorConfig = IteratorConfig{AutoChunkSize: 1e5}

// OpenIterator opens an iterator over the channel, whose cursors src opens, and which
// takes its stamps from idx.
func (r *Reads) OpenIterator(
	src domain.Source,
	idx *index.Domain,
	cfgs ...IteratorConfig,
) (*Iterator, error) {
	cfg, err := config.New(defaultIteratorConfig, cfgs...)
	if err != nil {
		return nil, err
	}
	i := newIterator(r.ins, r.ch, src, idx, r.resolver, cfg)
	i.reads = r
	return i, nil
}
