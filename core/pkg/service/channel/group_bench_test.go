// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

import (
	"fmt"
	"testing"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
)

// createBenchGroup creates a group of channels at the top level.
func createBenchGroup(b *testing.B, env *benchEnv, name string) *group.Group {
	b.Helper()
	g := &group.Group{Name: name, Scope: resource.TypeChannel}
	if err := env.db.WithTx(b.Context(), func(tx gorp.Tx) error {
		return env.groups.NewWriter(tx).Create(b.Context(), g)
	}); err != nil {
		b.Fatalf("failed to create group: %v", err)
	}
	return g
}

// benchChannelsIn returns count virtual channels to create in g.
func benchChannelsIn(g *group.Group, count int) []channel.Channel {
	channels := make([]channel.Channel, count)
	for i := range channels {
		channels[i] = channel.Channel{
			Handle:   fmt.Sprintf("pt_%d", i),
			DataType: telem.Float32T,
			Virtual:  true,
			Group:    &g.Key,
		}
	}
	return channels
}

// BenchmarkCreateInGroup measures the create of 10,000 channels in one group.
func BenchmarkCreateInGroup(b *testing.B) {
	const count = 10_000
	env := newBenchEnv(b, 1)
	defer env.close(b)
	b.ReportAllocs()
	n := 0
	for b.Loop() {
		b.StopTimer()
		g := createBenchGroup(b, env, fmt.Sprintf("bench_%d", n))
		channels := benchChannelsIn(g, count)
		n++
		b.StartTimer()
		if err := env.db.WithTx(b.Context(), func(tx gorp.Tx) error {
			return env.svc.NewWriter(tx).CreateMany(b.Context(), &channels)
		}); err != nil {
			b.Fatalf("failed to create channels: %v", err)
		}
	}
}

// BenchmarkCountWithin measures the counts that a tree of folders shows: 8,000 channels
// in 30 groups at a depth of 3.
func BenchmarkCountWithin(b *testing.B) {
	const (
		mids     = 4
		lows     = 25
		channels = 320
	)
	env := newBenchEnv(b, 1)
	defer env.close(b)
	top := createBenchGroup(b, env, "bench")
	keys := []group.Key{top.Key}
	under := func(name string, parent group.Key) *group.Group {
		g := &group.Group{
			Name:   name,
			Scope:  resource.TypeChannel,
			Parent: new(group.ResourceID(parent)),
		}
		if err := env.db.WithTx(b.Context(), func(tx gorp.Tx) error {
			return env.groups.NewWriter(tx).Create(b.Context(), g)
		}); err != nil {
			b.Fatalf("failed to create group: %v", err)
		}
		keys = append(keys, g.Key)
		return g
	}
	for i := range mids {
		under(fmt.Sprintf("mid_%d", i), top.Key)
	}
	for i := range lows {
		g := under(fmt.Sprintf("low_%d", i), keys[1+i%mids])
		members := benchChannelsIn(g, channels)
		if err := env.db.WithTx(b.Context(), func(tx gorp.Tx) error {
			return env.svc.NewWriter(tx).CreateMany(b.Context(), &members)
		}); err != nil {
			b.Fatalf("failed to create channels: %v", err)
		}
	}
	allowed := func(resource.ID) bool { return true }
	b.ReportAllocs()
	for b.Loop() {
		counts, err := env.svc.CountWithin(b.Context(), env.db, allowed, keys...)
		if err != nil {
			b.Fatalf("failed to count channels: %v", err)
		}
		if counts[0] != lows*channels {
			b.Fatalf("counted %d channels", counts[0])
		}
	}
}

// BenchmarkSetGroup measures the move of 10,000 channels from one group into another.
func BenchmarkSetGroup(b *testing.B) {
	const count = 10_000
	env := newBenchEnv(b, 1)
	defer env.close(b)
	groups := []*group.Group{
		createBenchGroup(b, env, "bench_a"), createBenchGroup(b, env, "bench_b"),
	}
	channels := benchChannelsIn(groups[0], count)
	if err := env.db.WithTx(b.Context(), func(tx gorp.Tx) error {
		return env.svc.NewWriter(tx).CreateMany(b.Context(), &channels)
	}); err != nil {
		b.Fatalf("failed to create channels: %v", err)
	}
	keys := make([]channel.Key, count)
	for i, ch := range channels {
		keys[i] = ch.Key()
	}
	b.ReportAllocs()
	n := 0
	for b.Loop() {
		n++
		if err := env.db.WithTx(b.Context(), func(tx gorp.Tx) error {
			return env.svc.NewWriter(tx).
				SetGroup(b.Context(), &groups[n%2].Key, keys...)
		}); err != nil {
			b.Fatalf("failed to move channels: %v", err)
		}
	}
}
