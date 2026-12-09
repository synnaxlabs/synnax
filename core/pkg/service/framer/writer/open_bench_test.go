// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"fmt"
	"testing"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/telem"
)

// openBench opens a writer service over 10,001 stored channels and returns it with the
// keys of the channels, index first.
func openBench(b *testing.B) (*writer.Service, channel.Keys) {
	b.Helper()
	gomega.RegisterTestingT(b)
	ctx := b.Context()
	node := testutil.OpenNode(ctx)
	closer := io.MultiCloser{node}
	b.Cleanup(func() {
		if err := closer.Close(); err != nil {
			b.Errorf("failed to close: %v", err)
		}
	})
	open := func(c interface{ Close() error }, err error) {
		if err != nil {
			b.Fatalf("failed to open a service: %v", err)
		}
		closer = append(closer, c)
	}
	open(label.OpenService(ctx, label.ServiceConfig{DB: node.DB}))
	statusSvc, err := status.OpenService(ctx, status.ServiceConfig{DB: node.DB})
	open(statusSvc, err)
	groupSvc, err := group.OpenService(ctx, group.ServiceConfig{
		DB:        node.DB,
		NameRules: channeltestutil.NameRules(),
	})
	open(groupSvc, err)
	channelSvc, err := channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groupSvc,
	})
	open(channelSvc, err)
	writerSvc, err := writer.NewService(writer.ServiceConfig{
		DB:      node.DB,
		Framer:  node.Framer,
		Channel: channelSvc,
	})
	if err != nil {
		b.Fatalf("failed to open the writer service: %v", err)
	}
	return writerSvc, createBenchChannels(b, node.DB, channelSvc)
}

// createBenchChannels creates an index channel and 10,000 data channels on it, and
// returns their keys, index first.
func createBenchChannels(b *testing.B, db *gorp.DB, svc *channel.Service) channel.Keys {
	b.Helper()
	ctx := b.Context()
	idx := channel.Channel{Name: "open_time", DataType: telem.TimestampT, IsIndex: true}
	if err := db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).Create(ctx, &idx)
	}); err != nil {
		b.Fatalf("failed to create the index channel: %v", err)
	}
	channels := make([]channel.Channel, 10_000)
	for i := range channels {
		channels[i] = channel.Channel{
			Name:       fmt.Sprintf("open_%d", i),
			DataType:   telem.Float32T,
			LocalIndex: idx.LocalKey,
		}
	}
	if err := db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).CreateMany(ctx, &channels)
	}); err != nil {
		b.Fatalf("failed to create the channels: %v", err)
	}
	return append(channel.Keys{idx.Key()}, channel.KeysFromChannels(channels)...)
}

// BenchmarkOpen measures an open and a close of a writer on 1,000 and 10,000 stored
// channels. The open reads the channels by key.
func BenchmarkOpen(b *testing.B) {
	writerSvc, keys := openBench(b)
	for _, n := range []int{1_000, 10_000} {
		b.Run(fmt.Sprintf("keys=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				w, err := writerSvc.Open(b.Context(), writer.Config{
					ControlSubject: testSubject,
					Keys:           keys[:n],
					Start:          telem.SecondTS,
				})
				if err != nil {
					b.Fatalf("failed to open the writer: %v", err)
				}
				if err = w.Close(); err != nil {
					b.Fatalf("failed to close the writer: %v", err)
				}
			}
		})
	}
}
