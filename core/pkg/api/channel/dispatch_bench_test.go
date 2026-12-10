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
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkDispatch measures the dispatch route for the rename of a channel that no Arc
// names, and of one that 100 Arcs name. "whole" is Dispatch, and "locked" is the part
// of the route that runs under the write lock, with the text pass prepared before it.
// Each run dispatches in a transaction that it then discards.
func BenchmarkDispatch(b *testing.B) {
	gomega.RegisterTestingT(b)
	ctx := b.Context()
	node := disttestutil.OpenNode(ctx)
	layer, err := svclayer.Open(ctx, node)
	if err != nil {
		b.Fatalf("failed to open the layer: %v", err)
	}
	defer func() {
		if err := errors.Join(layer.Close(ctx), node.Close()); err != nil {
			b.Errorf("failed to close: %v", err)
		}
	}()
	svc, err := apichannel.NewService(apichannel.ServiceConfig{
		Holders: layer.TaskHolders,
		DB:      node.DB,
		RBAC:    layer.RBAC,
		Channel: layer.Channel,
		Status:  layer.Status,
		Impact:  layer.Impact,
		Tree:    layer.Tree,
	})
	if err != nil {
		b.Fatalf("failed to open the API service: %v", err)
	}
	for _, arcs := range []int{0, 100} {
		ch := createChannelWithArcs(b, node.DB, layer, arcs)
		req := apichannel.DispatchRequest{
			Key: ch.Key(),
			Actions: []channel.Action{channel.NewRenameAction(channel.RenamePayload{
				Name: ch.Name + "_renamed",
			})},
		}
		pass, err := svc.PrepareDispatch(ctx, req)
		if err != nil {
			b.Fatalf("failed to prepare the dispatch: %v", err)
		}
		b.Run(fmt.Sprintf("arcs=%d/whole", arcs), func(b *testing.B) {
			runDispatches(b, node.DB, func(tx gorp.Tx) error {
				_, err := svc.Dispatch(ctx, tx, req)
				return err
			})
		})
		b.Run(fmt.Sprintf("arcs=%d/locked", arcs), func(b *testing.B) {
			runDispatches(b, node.DB, func(tx gorp.Tx) error {
				_, err := svc.DispatchPrepared(ctx, tx, req, pass)
				return err
			})
		})
	}
}

// createChannelWithArcs creates a channel and arcs Arcs whose text names it, then
// brings the text index up to date, as the dispatch route does before each dispatch.
func createChannelWithArcs(
	b *testing.B,
	db *gorp.DB,
	layer *service.Layer,
	arcs int,
) channel.Channel {
	b.Helper()
	ctx := b.Context()
	ch := channel.Channel{
		Name:     fmt.Sprintf("bench_dispatch_%d", arcs),
		DataType: telem.Float32T,
		Virtual:  true,
	}
	if err := db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := layer.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
			return err
		}
		w := layer.Arc.NewWriter(tx)
		for i := range arcs {
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name: fmt.Sprintf("%s_%d", ch.Name, i),
				Source: arc.Source{Variant: arc.TextSource{Text: text.Text{
					Raw: "func f() f64 {\n    return " + ch.Name + " * 2\n}",
				}}},
			}}}
			if err := w.Create(ctx, &a); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		b.Fatalf("failed to create the channel and the Arcs: %v", err)
	}
	if err := layer.Tree.Refresh(ctx); err != nil {
		b.Fatalf("failed to index the text: %v", err)
	}
	return ch
}

// runDispatches runs dispatch b.N times, each in a transaction that it then discards.
func runDispatches(b *testing.B, db *gorp.DB, dispatch func(tx gorp.Tx) error) {
	b.Helper()
	b.ReportAllocs()
	for range b.N {
		tx := db.OpenTx()
		if err := errors.Join(dispatch(tx), tx.Close()); err != nil {
			b.Fatalf("failed to dispatch: %v", err)
		}
	}
}
