// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package bind_test

import (
	"context"
	"testing"
	"uuid"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	"github.com/synnaxlabs/synnax/pkg/api/testutil"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
)

// rehearsedReads is a request that reads its sources and rolls its write back, so each
// iteration starts from the same records.
type rehearsedReads struct{ readsRequest }

func (rehearsedReads) Rehearses() bool { return true }

// benchLabels are the labels that the rehearsed writes of a benchmark touch.
type benchLabels struct{ source, changed, deleted, created label.Label }

// createBenchLabels stores every label of the result but created, and gives u the
// access that each one needs.
func createBenchLabels(
	ctx context.Context,
	db *gorp.DB,
	layer *service.Layer,
	u user.User,
) (benchLabels, error) {
	newLabel := func(name string) label.Label {
		return label.Label{Key: uuid.New(), Name: name, Color: labelColor}
	}
	l := benchLabels{
		source:  newLabel("source"),
		changed: newLabel("changed"),
		deleted: newLabel("deleted"),
		created: newLabel("created"),
	}
	if err := db.WithTx(ctx, func(tx gorp.Tx) error {
		return layer.Label.NewWriter(tx).
			CreateMany(ctx, &[]label.Label{l.source, l.changed, l.deleted})
	}); err != nil {
		return benchLabels{}, err
	}
	for action, granted := range map[access.Action]label.Label{
		access.ActionRetrieve: l.source,
		access.ActionUpdate:   l.changed,
		access.ActionDelete:   l.deleted,
		access.ActionCreate:   l.created,
	} {
		if _, err := rbactestutil.Grant(
			ctx, db, layer.RBAC, layer.User, u.Key,
			[]access.Action{action}, granted.ResourceID(),
		); err != nil {
			return benchLabels{}, err
		}
	}
	return l, nil
}

// changeLabels creates, changes, and deletes a label of l.
func changeLabels(layer *service.Layer, l benchLabels) apply {
	return func(ctx context.Context, tx gorp.Tx) error {
		w, created := layer.Label.NewWriter(tx), l.created
		if err := w.Create(ctx, &created); err != nil {
			return err
		}
		if err := w.Apply(ctx, l.changed.Key, label.NewSetAction(
			label.SetPayload{Path: []string{"name"}, Value: "renamed"},
		)); err != nil {
			return err
		}
		return w.Delete(ctx, l.deleted.Key)
	}
}

// BenchmarkWriteCheck times a rehearsed write, which runs every access check of Write.
func BenchmarkWriteCheck(b *testing.B) {
	gomega.RegisterTestingT(b)
	ctx := b.Context()
	node := disttestutil.OpenNode(ctx)
	defer func() {
		if err := node.Close(); err != nil {
			b.Errorf("failed to close the node: %v", err)
		}
	}()
	layer, err := svclayer.Open(ctx, node)
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		if err := layer.Close(ctx); err != nil {
			b.Errorf("failed to close the layer: %v", err)
		}
	}()
	s, err := bind.NewService(bind.ServiceConfig{
		DB:                node.DB,
		RBAC:              layer.RBAC,
		Held:              []string{"held"},
		Holders:           layer.TaskHolders,
		IdempotencySecret: []byte("secret"),
	})
	if err != nil {
		b.Fatal(err)
	}
	u, err := rbactestutil.CreateUser(
		ctx, node.DB, layer.RBAC, layer.User, user.User{Name: "writer"},
	)
	if err != nil {
		b.Fatal(err)
	}
	labels, err := createBenchLabels(ctx, node.DB, layer, u)
	if err != nil {
		b.Fatal(err)
	}
	for name, f := range map[string]apply{
		"retrieve":     func(context.Context, gorp.Tx) error { return nil },
		"every action": changeLabels(layer, labels),
	} {
		b.Run(name, func(b *testing.B) {
			benchWrite(b, s, u, labels.source.ResourceID(), f)
		})
	}
}

// benchWrite times f as a rehearsed write of u that reads source.
func benchWrite(
	b *testing.B,
	s *bind.Service,
	u user.User,
	source resource.ID,
	f apply,
) {
	b.Helper()
	handler := bind.Write(
		s,
		func(ctx context.Context, tx gorp.Tx, _ rehearsedReads) (struct{}, error) {
			return struct{}{}, f(ctx, tx)
		},
	)
	ctx := testutil.SubjectCtx(b.Context(), u.ResourceID())
	req := rehearsedReads{readsRequest{sources: []resource.ID{source}}}
	b.ReportAllocs()
	benchCalls(b, func() {
		if _, err := handler(ctx, req); err != nil {
			b.Fatal(err)
		}
	})
}
