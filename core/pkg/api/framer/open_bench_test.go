// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package framer_test

import (
	"context"
	"fmt"
	"testing"
	"time"
	"uuid"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

// openBenchSizes are the numbers of data channels that the open benchmarks open.
var openBenchSizes = []int{10, 1000, 10000}

// openAPI opens the framer API on layer.
func openAPI(b *testing.B, layer *service.Layer, db *gorp.DB) *apiframer.Service {
	b.Helper()
	namer := xtestutil.MustSucceed(apichannel.NewNamer(apichannel.NamerConfig{
		DB:      db,
		Channel: layer.Channel,
		RBAC:    layer.RBAC,
	}))
	return xtestutil.MustSucceed(apiframer.NewService(apiframer.ServiceConfig{
		Namer:       namer,
		DB:          db,
		Framer:      layer.Framer,
		Channel:     layer.Channel,
		Calculation: layer.Calculation,
		RBAC:        layer.RBAC,
		Errors:      errors.NewCodec(),
		User:        layer.User,
		APIKey:      layer.APIKey,
		Password:    layer.Password,
		Rack:        layer.Rack,
		Task:        layer.Task,
	}))
}

// createIndexedChannels creates an index and n data channels of it, and returns the
// index and the keys of the data channels.
func createIndexedChannels(
	ctx context.Context,
	layer *service.Layer,
	db *gorp.DB,
	n int,
) (channel.Channel, channel.Keys) {
	index := channel.Channel{
		Name:     channeltestutil.UniqueChannelName(),
		DataType: telem.TimestampT,
		IsIndex:  true,
	}
	gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return layer.Channel.NewWriter(tx).Create(ctx, &index)
	})).To(gomega.Succeed())
	data := make([]channel.Channel, n)
	for i := range data {
		data[i] = channel.Channel{
			Name:       channeltestutil.UniqueChannelName(),
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}
	}
	gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return layer.Channel.NewWriter(tx).CreateMany(ctx, &data)
	})).To(gomega.Succeed())
	return index, channel.KeysFromChannels(data)
}

// grantedContext creates a user that may take actions on keys and returns a Freighter
// context that carries the user as its subject.
func grantedContext(
	ctx context.Context,
	layer *service.Layer,
	db *gorp.DB,
	actions []access.Action,
	keys channel.Keys,
) freighter.Context {
	u := xtestutil.MustSucceed(rbactestutil.CreateUser(
		ctx,
		db,
		layer.RBAC,
		layer.User,
		user.User{Name: "bench-" + uuid.New().String()},
	))
	xtestutil.MustSucceed(rbactestutil.Grant(
		ctx,
		db,
		layer.RBAC,
		layer.User,
		u.Key,
		actions,
		svcframer.ResourceIDs(keys)...,
	))
	fCtx := freighter.Context{Context: ctx, Params: freighter.Params{}}
	fCtx.Set("Subject", u.ResourceID())
	return fCtx
}

// BenchmarkReadUntimed measures a read that opens an iterator over data channels of
// one index that the subject may not retrieve, so the read reads each one untimed.
func BenchmarkReadUntimed(b *testing.B) {
	layer, db := openServiceLayer(b)
	api := openAPI(b, layer, db)
	for _, n := range openBenchSizes {
		b.Run(fmt.Sprintf("channels=%d", n), func(b *testing.B) {
			ctx := b.Context()
			_, keys := createIndexedChannels(ctx, layer, db, n)
			fCtx := grantedContext(
				ctx,
				layer,
				db,
				[]access.Action{access.ActionRetrieve},
				keys,
			)
			req := apiframer.ReadRequest{
				Keys:       keys,
				TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
			}
			b.ReportAllocs()
			for b.Loop() {
				res, err := api.Read(fCtx, req)
				if err != nil {
					b.Fatal(err)
				}
				iter, err := res.OpenIterator(fCtx, keys, res.TimeRanges[0], nil)
				if err != nil {
					b.Fatal(err)
				}
				if err = iter.Close(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkStreamUntimedKeyChange measures a streamer request that resends data
// channels of one index that the subject may not retrieve, and waits for its ack.
func BenchmarkStreamUntimedKeyChange(b *testing.B) {
	layer, db := openServiceLayer(b)
	api := openAPI(b, layer, db)
	for _, n := range openBenchSizes {
		b.Run(fmt.Sprintf("channels=%d", n), func(b *testing.B) {
			ctx := b.Context()
			_, keys := createIndexedChannels(ctx, layer, db, n)
			fCtx := grantedContext(
				ctx,
				layer,
				db,
				[]access.Action{access.ActionRetrieve},
				keys,
			)
			client, server := freightertestutil.NewStreams[
				apiframer.StreamerRequest,
				apiframer.StreamerResponse,
			](ctx)
			done := make(chan error, 1)
			go func() { done <- api.Stream(fCtx, server) }()
			gomega.Expect(client.Send(apiframer.StreamerRequest{Keys: keys})).
				To(gomega.Succeed())
			gomega.Expect(xtestutil.MustSucceed(client.Receive()).Frame.Empty()).
				To(gomega.BeTrue())
			req := apiframer.StreamerRequest{Keys: keys, AckRequested: true}
			b.ReportAllocs()
			for b.Loop() {
				if err := client.Send(req); err != nil {
					b.Fatal(err)
				}
				res, err := client.Receive()
				if err != nil {
					b.Fatal(err)
				}
				if !res.Ack {
					b.Fatalf("expected an ack, got %+v", res)
				}
			}
			gomega.Expect(client.CloseSend()).To(gomega.Succeed())
			gomega.Eventually(done).WithTimeout(5 * time.Second).
				Should(gomega.Receive(gomega.Succeed()))
		})
	}
}

// BenchmarkWriterOpen measures the open and close of a writer that auto indexes data
// channels of one index, for a subject that may create the data channels and the
// index.
func BenchmarkWriterOpen(b *testing.B) {
	layer, db := openServiceLayer(b)
	api := openAPI(b, layer, db)
	for _, n := range openBenchSizes {
		b.Run(fmt.Sprintf("channels=%d", n), func(b *testing.B) {
			ctx := b.Context()
			index, keys := createIndexedChannels(ctx, layer, db, n)
			fCtx := grantedContext(
				ctx,
				layer,
				db,
				[]access.Action{access.ActionCreate},
				append(channel.Keys{index.Key()}, keys...),
			)
			req := apiframer.WriterRequest{
				Config: apiframer.WriterConfig{
					ControlSubject: control.Subject{Name: "bench"},
					Keys:           keys,
					Start:          telem.SecondTS,
					AutoIndex:      true,
				},
			}
			b.ReportAllocs()
			for b.Loop() {
				client, server := freightertestutil.NewStreams[
					apiframer.WriterRequest,
					apiframer.WriterResponse,
				](ctx)
				done := make(chan error, 1)
				go func() { done <- api.Write(fCtx, server) }()
				if err := client.Send(req); err != nil {
					b.Fatal(err)
				}
				res, err := client.Receive()
				if err != nil {
					b.Fatal(err)
				}
				if res.Command != svcframer.WriterCommandOpen {
					b.Fatalf("expected an open ack, got %+v", res)
				}
				if err = client.CloseSend(); err != nil {
					b.Fatal(err)
				}
				if err = <-done; err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
