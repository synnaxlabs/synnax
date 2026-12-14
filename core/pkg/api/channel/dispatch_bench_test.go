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
	"context"
	"fmt"
	"runtime"
	"testing"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// benchWriter holds the old API create and dispatch, bound as the Core binds them, and
// a subject that can use them.
type benchWriter struct {
	create   freighter.UnaryHandler[apichannel.CreateRequest, apichannel.CreateResponse]
	dispatch freighter.UnaryHandler[apichannel.DispatchRequest, apichannel.DispatchResponse]
	subject  freighter.Context
}

// openBenchLayer opens a service layer over a fresh node, closed when b ends.
func openBenchLayer(b *testing.B) (*gorp.DB, *service.Layer) {
	b.Helper()
	gomega.RegisterTestingT(b)
	node := disttestutil.OpenNode(b.Context())
	layer, err := svclayer.Open(b.Context(), node)
	if err != nil {
		b.Fatalf("failed to open the layer: %v", err)
	}
	b.Cleanup(func() {
		// b's context ends before its cleanups.
		if err := layer.Close(context.Background()); err != nil {
			b.Errorf("failed to close the layer: %v", err)
		}
		if err := node.Close(); err != nil {
			b.Errorf("failed to close the node: %v", err)
		}
	})
	return node.DB, layer
}

// openBenchService opens the old API service over layer.
func openBenchService(
	b *testing.B,
	db *gorp.DB,
	layer *service.Layer,
) *apichannel.Service {
	b.Helper()
	svc, err := apichannel.NewService(apichannel.ServiceConfig{
		DB:          db,
		RBAC:        layer.RBAC,
		Channel:     layer.Channel,
		Status:      layer.Status,
		Calculation: layer.Calculation,
		Holders:     layer.TaskHolders,
		Impact:      layer.Impact,
		Tree:        layer.Tree,
	})
	if err != nil {
		b.Fatalf("failed to open the API service: %v", err)
	}
	return svc
}

func openBenchWriter(b *testing.B, db *gorp.DB, layer *service.Layer) benchWriter {
	b.Helper()
	svc := openBenchService(b, db, layer)
	binder, err := bind.NewService(bind.ServiceConfig{
		DB:                db,
		RBAC:              layer.RBAC,
		Held:              apiauth.HeldTables(),
		Holders:           layer.TaskHolders,
		IdempotencySecret: []byte("secret"),
	})
	if err != nil {
		b.Fatalf("failed to open the binder: %v", err)
	}
	return benchWriter{
		create: bind.WriteRetrievable(binder, svc.Create),
		dispatch: bind.WritePreparedRetrievable(
			binder,
			svc.PrepareDispatch,
			svc.DispatchPrepared,
		),
		subject: openBenchSubject(b, db, layer),
	}
}

// openBenchSubject creates a user that can take every action on channels, calculations,
// frames, and groups, and returns a context that carries it.
func openBenchSubject(
	b *testing.B,
	db *gorp.DB,
	layer *service.Layer,
) freighter.Context {
	b.Helper()
	u, err := rbactestutil.CreateUser(
		b.Context(), db, layer.RBAC, layer.User, user.User{Name: "bench_writer"},
	)
	if err != nil {
		b.Fatalf("failed to create the user: %v", err)
	}
	if _, err = rbactestutil.Grant(
		b.Context(),
		db,
		layer.RBAC,
		layer.User,
		u.Key,
		access.AllActions,
		resource.ID{Type: resource.TypeChannel},
		resource.ID{Type: resource.TypeCalculation},
		resource.ID{Type: resource.TypeFramer},
		resource.ID{Type: resource.TypeGroup},
	); err != nil {
		b.Fatalf("failed to grant: %v", err)
	}
	return AuthedCtx(b.Context(), u)
}

// BenchmarkDispatch measures the dispatch route for the rename of a channel that no Arc
// names, and of one that 100 Arcs name. "whole" is Dispatch, and "locked" is the part
// of the route that runs under the write lock, with the text pass prepared before it.
// Each run dispatches in a transaction that it then discards.
func BenchmarkDispatch(b *testing.B) {
	db, layer := openBenchLayer(b)
	svc := openBenchService(b, db, layer)
	ctx := openBenchSubject(b, db, layer)
	// Only an edit of a calculation reads allowed, and a rename edits none.
	allowed := func(resource.ID) bool { return true }
	for _, arcs := range []int{0, 100} {
		ch := createChannelWithArcs(b, db, layer, arcs)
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
			runDispatches(b, db, func(tx gorp.Tx) error {
				_, err := svc.Dispatch(ctx, tx, allowed, req)
				return err
			})
		})
		b.Run(fmt.Sprintf("arcs=%d/locked", arcs), func(b *testing.B) {
			runDispatches(b, db, func(tx gorp.Tx) error {
				_, err := svc.DispatchPrepared(ctx, tx, allowed, req, pass)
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

// BenchmarkDispatchCalculated measures an old API edit of the expression or the
// operations of a calculated channel. Each iteration alternates between two values.
func BenchmarkDispatchCalculated(b *testing.B) {
	db, layer := openBenchLayer(b)
	w := openBenchWriter(b, db, layer)
	created, err := w.create(w.subject, apichannel.CreateRequest{
		Channels: []apichannel.Channel{
			{Name: "bench_input", DataType: telem.Float32T, Virtual: true},
		},
	})
	if err != nil {
		b.Fatalf("failed to create the input: %v", err)
	}
	avg := []channel.Operation{{Type: channel.OperationTypeAvg, Duration: telem.Second}}
	edits := map[string][2]channel.Action{
		"expression": {
			benchSet("expression", "return bench_input * 3"),
			benchSet("expression", "return bench_input * 2"),
		},
		"operations": {
			benchSet("operations", avg),
			benchSet("operations", []channel.Operation{}),
		},
	}
	for i, name := range []string{"expression", "operations"} {
		calc, err := w.create(w.subject, apichannel.CreateRequest{
			Channels: []apichannel.Channel{{
				Name:       fmt.Sprintf("bench_calculated_%d", i),
				DataType:   telem.Float32T,
				Virtual:    true,
				Expression: "return bench_input * 2",
			}},
		})
		if err != nil {
			b.Fatalf("failed to create the calculated channel: %v", err)
		}
		if len(created.Channels) == 0 || len(calc.Channels) == 0 {
			b.Fatalf("expected the created channels")
		}
		key := calc.Channels[0].Key
		b.Run(name, func(b *testing.B) {
			runtime.GC()
			b.ReportAllocs()
			b.ResetTimer()
			for j := range b.N {
				if _, err := w.dispatch(w.subject, apichannel.DispatchRequest{
					Key:         key,
					DispatchKey: "bench",
					Actions:     []channel.Action{edits[name][j%2]},
				}); err != nil {
					b.Fatalf("failed to dispatch: %v", err)
				}
			}
		})
	}
}

// benchSet returns an action that sets path to value.
func benchSet(path string, value any) channel.Action {
	return channel.NewSetAction(channel.SetPayload{Path: []string{path}, Value: value})
}
