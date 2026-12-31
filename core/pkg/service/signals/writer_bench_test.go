// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package signals_test

import (
	"testing"
	"uuid"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/signals"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// openBenchProvider opens a Provider on a new Node, and returns the closer of both.
func openBenchProvider(
	b *testing.B,
) (node testutil.Node, sigs *signals.Provider, closer io.MultiCloser) {
	b.Helper()
	gomega.RegisterTestingT(b)
	msgpack.RegisterUUID()
	ctx := b.Context()
	node = testutil.OpenNode(ctx)
	statuses := MustSucceed(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
	groups := MustSucceed(group.OpenService(ctx, group.ServiceConfig{
		DB:        node.DB,
		NameRules: channeltestutil.NameRules(),
	}))
	channels := MustSucceed(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statuses,
		Group:   groups,
	}))
	return node, MustSucceed(signals.New(signals.Config{
		DB: node.DB, Channel: channels, Framer: node.Framer,
	})), io.MultiCloser{node, statuses, groups, channels}
}

// BenchmarkRun measures a commit of one entry whose change Run writes to a channel.
// TestMain records every allocation, so pass -memprofilerate 524288 for real times.
func BenchmarkRun(b *testing.B) {
	ctx := b.Context()
	node, sigs, closer := openBenchProvider(b)
	table := MustSucceed(gorp.OpenTable(
		ctx, gorp.TableConfig[uuid.UUID, *testUUIDEntry]{DB: node.DB},
	))
	closer = append(closer, table)
	if err := sigs.PublishTable(ctx, signals.TableConfig[uuid.UUID, *testUUIDEntry]{
		Changes:    table.Changes,
		Resource:   testResource[uuid.UUID],
		SetName:    "bench_set",
		DeleteName: "bench_delete",
	}); err != nil {
		b.Fatal(err)
	}
	stop := GoRun(ctx, sigs.Run)
	<-sigs.Ready()
	entry := testUUIDEntry{Key: uuid.New(), Name: "bench"}
	b.ReportAllocs()
	for b.Loop() {
		if err := node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return table.NewCreate().Entry(&entry).Exec(ctx, tx)
		}); err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if err := errors.Join(stop(), sigs.Close(), closer.Close()); err != nil {
		b.Error(err)
	}
}

// BenchmarkPublishFromObservable measures one change through the pipeline of
// PublishFromObservable while Run runs. The pipeline holds at most a few hundred
// changes, so over many changes a Notify takes as long as the write of one.
func BenchmarkPublishFromObservable(b *testing.B) {
	ctx := b.Context()
	_, sigs, closer := openBenchProvider(b)
	obs := observe.New[[]signals.Change]()
	publisher := MustSucceed(sigs.PublishFromObservable(
		ctx,
		signals.ObservablePublisherConfig{
			Observable: obs,
			SetChannel: channel.Channel{Handle: "bench_set", DataType: telem.Uint64T},
		},
	))
	stop := GoRun(ctx, sigs.Run)
	changes := []signals.Change{{Sample: telem.NewSeriesV[uint64](1).Data}}
	b.ReportAllocs()
	for b.Loop() {
		obs.Notify(ctx, changes)
	}
	b.StopTimer()
	if err := errors.Join(
		publisher.Close(), stop(), sigs.Close(), closer.Close(),
	); err != nil {
		b.Error(err)
	}
}
