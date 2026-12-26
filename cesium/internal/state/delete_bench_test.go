// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package state_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/synnaxlabs/cesium/internal/channel"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
)

// BenchmarkDeleteLog measures a delete of n keys whose log checks the Tombstone of each
// key, then refuses the Tombstone of a key that the delete does not claim.
func BenchmarkDeleteLog(b *testing.B) {
	for _, n := range []uint32{10, 10_000} {
		b.Run(fmt.Sprintf("keys=%d", n), func(b *testing.B) {
			deleteLog(b, n)
		})
	}
}

func deleteLog(b *testing.B, n uint32) {
	b.Helper()
	var (
		channels = make([]*state.Channel, 0, n+1)
		keys     = make([]uint32, 0, n)
		ts       = make([]*log.Tombstone, 0, n+1)
	)
	for key := uint32(1); key <= n+1; key++ {
		channels = append(channels, state.NewChannel(key))
		ts = append(ts, &log.Tombstone{Key: key, Start: 0, End: 10})
		if key <= n {
			keys = append(keys, key)
		}
	}
	cfg := config(&appended{})
	cfg.Executor = func(f func()) { f() }
	s, err := state.Open(cfg, &state.Snapshot{Channels: channels})
	if err != nil {
		b.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	ran := make(chan error, 1)
	go func() { ran <- s.Run(ctx) }()
	b.Cleanup(func() {
		cancel()
		if err := <-ran; err != nil {
			b.Error(err)
		}
	})
	b.ReportAllocs()
	for b.Loop() {
		d, err := beginDelete(s, keys, s.Drops(), 0, 10)
		if err != nil {
			b.Fatal(err)
		}
		if err = d.Log(ts); !errors.Is(err, channel.ErrNotFound) {
			b.Fatalf("expected a refusal of the unclaimed key, got %v", err)
		}
	}
}
