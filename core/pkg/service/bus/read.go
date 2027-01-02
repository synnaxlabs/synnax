// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package bus holds what serial, TCP, UDP, and CAN tasks share: the read entries and
// write targets of their configs, the channels that a deploy made for each message
// read, and the service that stores their configs.
package bus

import (
	"context"
	"strconv"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
)

// readsOf returns the read of each enabled entry of cfg, at entries.i of cfg.
func (s *Service[R, W, PR, PW]) readsOf(cfg PR) []read.Read {
	var reads []read.Read
	for i, e := range s.entries(cfg) {
		if e.Disabled {
			continue
		}
		reads = append(reads, s.readOf(i, e))
	}
	return reads
}

// readOf returns the read of e, the entry at i of a config.
func (s *Service[R, W, PR, PW]) readOf(i int, e ReadEntry) read.Read {
	return read.Read{
		Path:     []string{"entries", strconv.Itoa(i)},
		ICD:      e.ICD,
		Messages: e.Messages,
		Framed:   s.framed,
	}
}

func detachEntries(
	ctx context.Context,
	snap gorp.Snapshot,
	r read.Resolver,
	entries []ReadEntry,
) (bool, error) {
	return read.DetachEach(
		ctx,
		snap,
		r,
		entries,
		func(e ReadEntry) (icd.Key, []icd.ReadMessage, bool) {
			return e.ICD, e.Messages, true
		},
		func(e ReadEntry, msgs []icd.ReadMessage) ReadEntry {
			e.Messages = msgs
			return e
		},
	)
}
