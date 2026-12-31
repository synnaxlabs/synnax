// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apischematic "github.com/synnaxlabs/synnax/pkg/api/schematic"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/spatial"
	. "github.com/synnaxlabs/x/testutil"
)

// openBenchLayer opens a service layer on a node that keeps its data in dir, or in
// memory when dir is empty.
func openBenchLayer(b *testing.B, dir string) (*service.Layer, *gorp.DB) {
	b.Helper()
	gomega.RegisterTestingT(b)
	// The context of b ends before its cleanups.
	ctx := context.Background()
	var overrides []distribution.LayerConfig
	if dir != "" {
		store := MustSucceed(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname: dir,
			Version: "0.0.0",
		}))
		stop := GoRun(ctx, store.Run)
		b.Cleanup(func() {
			if err := errors.Join(stop(), store.Close(ctx)); err != nil {
				b.Error(err)
			}
		})
		store.TS.SetRecordedClocks(nil)
		overrides = append(overrides, distribution.LayerConfig{Storage: store})
	}
	node := testutil.OpenNode(ctx, overrides...)
	layer := MustSucceed(svclayer.Open(ctx, node))
	b.Cleanup(func() {
		if err := errors.Join(layer.Close(ctx), node.Close()); err != nil {
			b.Error(err)
		}
	})
	return layer, node.DB
}

// BenchmarkDispatch measures an edit of a schematic from its request to its commit,
// with the access check of the write. Each edit moves one symbol, as a drag does.
func BenchmarkDispatch(b *testing.B) {
	for _, store := range []string{"memory", "disk"} {
		b.Run("store="+store, func(b *testing.B) {
			dir := ""
			if store == "disk" {
				dir = b.TempDir()
			}
			layer, db := openBenchLayer(b, dir)
			for _, symbols := range []int{10, 100, 1000} {
				b.Run(fmt.Sprintf("symbols=%d", symbols), func(b *testing.B) {
					benchDispatch(b, layer, db, symbols)
				})
			}
		})
	}
}

func benchDispatch(b *testing.B, layer *service.Layer, db *gorp.DB, symbols int) {
	b.Helper()
	ctx := b.Context()
	proj := project.Project{Name: "bench"}
	doc := schematic.Schematic{Name: "bench", Nodes: make([]schematic.Node, symbols)}
	for i := range doc.Nodes {
		doc.Nodes[i] = schematic.Node{Key: fmt.Sprintf("n%d", i), Config: tankConfig()}
	}
	gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := layer.Project.NewWriter(tx).
			WithRenameIfTaken(true).
			Create(ctx, &proj); err != nil {
			return err
		}
		doc.Project = &proj.Key
		return layer.Schematic.NewWriter(tx).Create(ctx, &doc)
	})).To(gomega.Succeed())
	u := MustSucceed(rbactestutil.CreateUser(
		ctx, db, layer.RBAC, layer.User, user.User{Name: b.Name()},
	))
	MustSucceed(rbactestutil.Grant(
		ctx,
		db,
		layer.RBAC,
		layer.User,
		u.Key,
		access.AllActions,
		resource.ID{Type: resource.TypeSchematic},
	))
	api := MustSucceed(apischematic.NewService(apischematic.ServiceConfig{
		Schematic: layer.Schematic,
	}))
	dispatch := bind.Write(apitestutil.NewBinder(db, layer), api.Dispatch)
	fCtx := apitestutil.AuthedCtx(ctx, u)
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		if _, err := dispatch(fCtx, apischematic.DispatchRequest{
			Key: doc.Key,
			Actions: []schematic.Action{schematic.NewSetNodePositionAction(
				schematic.SetNodePositionPayload{
					Key:      doc.Nodes[symbols/2].Key,
					Position: spatial.XY{X: float64(i)},
				},
			)},
		}); err != nil {
			b.Fatal(err)
		}
	}
}
