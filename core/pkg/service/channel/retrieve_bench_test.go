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

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/telem"
)

// benchEnv holds a channel service whose table has a fixed number of calculated
// channels.
type benchEnv struct {
	// db is the DB that svc writes through.
	db *gorp.DB
	// groups is the group service that svc's channels sit in.
	groups *group.Service
	// svc is the channel service under test.
	svc *channel.Service
	// closer tears down the service and everything it was opened over.
	closer io.MultiCloser
	// keys are the keys of the calculated channels.
	keys []channel.Key
	// indexes are the auto-created index keys of the calculated channels.
	indexes []channel.Key
}

// newBenchEnv creates count calculated channels off one stored channel.
func newBenchEnv(b *testing.B, count int) *benchEnv {
	b.Helper()
	gomega.RegisterTestingT(b)
	node := testutil.OpenNode(b.Context())
	groupSvc, err := group.OpenService(b.Context(), group.ServiceConfig{
		NameRules: channeltestutil.NameRules(),
		DB:        node.DB,
	})
	if err != nil {
		b.Fatalf("failed to open group service: %v", err)
	}
	labelSvc, err := label.OpenService(b.Context(), label.ServiceConfig{
		DB: node.DB,
	})
	if err != nil {
		b.Fatalf("failed to open label service: %v", err)
	}
	statusSvc, err := status.OpenService(b.Context(), status.ServiceConfig{
		DB: node.DB,
	})
	if err != nil {
		b.Fatalf("failed to open status service: %v", err)
	}
	svc, err := channel.OpenService(b.Context(), channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groupSvc,
	})
	if err != nil {
		b.Fatalf("failed to open channel service: %v", err)
	}
	keys, indexes := createBenchChannels(b, node.DB, svc, count)
	return &benchEnv{
		db:      node.DB,
		groups:  groupSvc,
		svc:     svc,
		keys:    keys,
		indexes: indexes,
		closer: io.MultiCloser{
			node, groupSvc, svc, statusSvc, labelSvc,
		},
	}
}

// createBenchChannels creates an index channel, a stored channel on it, and count
// calculated channels off the stored channel. It returns the keys and the indexes of
// the calculated channels.
func createBenchChannels(
	b *testing.B,
	db *gorp.DB,
	svc *channel.Service,
	count int,
) ([]channel.Key, []channel.Key) {
	b.Helper()
	idx := channel.Channel{
		Name:     "bench_time",
		DataType: telem.TimestampT,
		IsIndex:  true,
	}
	if err := db.WithTx(b.Context(), func(tx gorp.Tx) error {
		return svc.NewWriter(tx).Create(b.Context(), &idx)
	}); err != nil {
		b.Fatalf("failed to create index channel: %v", err)
	}
	base := channel.Channel{
		Name:       "bench_base",
		DataType:   telem.Float32T,
		LocalIndex: idx.LocalKey,
	}
	if err := db.WithTx(b.Context(), func(tx gorp.Tx) error {
		return svc.NewWriter(tx).Create(b.Context(), &base)
	}); err != nil {
		b.Fatalf("failed to create base channel: %v", err)
	}
	calcs := make([]channel.Channel, count)
	for i := range calcs {
		calcs[i] = channel.Channel{
			Name:        fmt.Sprintf("bench_calc_%d", i),
			DataType:    telem.Float32T,
			Virtual:     true,
			Leaseholder: node.KeyFree,
		}
	}
	if err := db.WithTx(b.Context(), func(tx gorp.Tx) error {
		return svc.NewWriter(tx).CreateMany(b.Context(), &calcs, channel.FreeIndex())
	}); err != nil {
		b.Fatalf("failed to create calculated channels: %v", err)
	}
	keys := make([]channel.Key, count)
	indexes := make([]channel.Key, count)
	for i, c := range calcs[:count] {
		keys[i], indexes[i] = c.Key(), c.Index()
	}
	return keys, indexes
}

func (e *benchEnv) close(b *testing.B) {
	b.Helper()
	if err := e.closer.Close(); err != nil {
		b.Errorf("failed to close env: %v", err)
	}
}

// owners resolves the channels indexed by key, other than key itself.
func (e *benchEnv) owners(b *testing.B, key channel.Key) []channel.Channel {
	b.Helper()
	var owners []channel.Channel
	if err := e.svc.NewRetrieve().
		Where(channel.MatchIsIndex(false)).
		Where(e.svc.MatchIndexes(key)).
		Entries(&owners).
		Exec(b.Context(), e.db); err != nil {
		b.Fatalf("failed to resolve owner: %v", err)
	}
	return owners
}

// BenchmarkMatchIndexes measures resolving a free index to its calculated owner as the
// table grows. The scan case retrieves every calculated channel, the cost a full-table
// fallback pays.
func BenchmarkMatchIndexes(b *testing.B) {
	for _, count := range []int{10, 100, 1_000, 10_000} {
		env := newBenchEnv(b, count)
		b.Run(fmt.Sprintf("calculated=%d/hit", count), func(b *testing.B) {
			b.ReportAllocs()
			for i := range b.N {
				if n := len(env.owners(b, env.indexes[i%len(env.indexes)])); n != 1 {
					b.Fatalf("expected one owner, got %d", n)
				}
			}
		})
		b.Run(fmt.Sprintf("calculated=%d/miss", count), func(b *testing.B) {
			absent := distchannel.NewKey(0, 999_999)
			b.ReportAllocs()
			for range b.N {
				if n := len(env.owners(b, absent)); n != 0 {
					b.Fatalf("resolved an index that does not exist: %d", n)
				}
			}
		})
		b.Run(fmt.Sprintf("calculated=%d/scan", count), func(b *testing.B) {
			b.ReportAllocs()
			for range b.N {
				var all []channel.Channel
				if err := env.svc.NewRetrieve().
					Where(channel.MatchVirtual(true)).
					Where(channel.MatchIsIndex(false)).
					Entries(&all).
					Exec(b.Context(), env.db); err != nil {
					b.Fatalf("failed to scan: %v", err)
				}
				if len(all) != count {
					b.Fatalf("expected %d calculated channels, got %d", count, len(all))
				}
			}
		})
		env.close(b)
	}
}

// BenchmarkRetrieve measures the generated retrieve over 10,000 calculated channels. A
// read by keys runs in a snapshot, as opening a writer or an iterator does.
func BenchmarkRetrieve(b *testing.B) {
	const count = 10_000
	env := newBenchEnv(b, count)
	defer env.close(b)
	ctx := b.Context()
	virtual := channel.And(channel.MatchVirtual(true), channel.MatchIsIndex(false))
	entries := func(b *testing.B, where channel.Filter, n int) {
		b.Helper()
		var channels []channel.Channel
		if err := env.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			return env.svc.NewRetrieve().Where(where).Entries(&channels).Exec(ctx, snap)
		}); err != nil {
			b.Fatalf("failed to retrieve: %v", err)
		}
		if len(channels) != n {
			b.Fatalf("expected %d channels, got %d", n, len(channels))
		}
	}
	b.Run("keys=1/entry", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			var ch channel.Channel
			if err := env.svc.NewRetrieve().
				Where(channel.MatchKeys(env.keys[count/2])).
				Entry(&ch).
				Exec(ctx, env.db); err != nil {
				b.Fatalf("failed to retrieve: %v", err)
			}
		}
	})
	for _, n := range []int{1_000, count} {
		b.Run(fmt.Sprintf("keys=%d/entries", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				entries(b, channel.MatchKeys(env.keys[:n]...), n)
			}
		})
	}
	b.Run("filter/entries", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			entries(b, virtual, count)
		}
	})
	b.Run("filter/entry", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			var ch channel.Channel
			if err := env.svc.NewRetrieve().
				Where(virtual).
				Entry(&ch).
				Exec(ctx, env.db); err != nil {
				b.Fatalf("failed to retrieve: %v", err)
			}
		}
	})
}
