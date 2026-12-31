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
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/telem"
)

// BenchmarkRetrieveVisible measures the retrieve route for all of 100,000 channels, as
// a user that can retrieve 10 of them, and as one that can retrieve every channel.
func BenchmarkRetrieveVisible(b *testing.B) {
	const count = 100_000
	ctx := b.Context()
	db, layer := openBenchLayer(b)
	retrieve := bind.Read(
		NewBinder(db, layer),
		openBenchService(b, db, layer).Retrieve,
	)
	created := make([]channel.Channel, count)
	for i := range created {
		created[i] = channel.Channel{
			Name:     fmt.Sprintf("bench_visible_%d", i),
			DataType: telem.Float32T,
			Virtual:  true,
		}
	}
	if err := db.WithTx(ctx, func(tx gorp.Tx) error {
		return layer.Channel.NewWriter(tx).CreateMany(ctx, &created)
	}); err != nil {
		b.Fatalf("failed to create the channels: %v", err)
	}
	few := make([]resource.ID, 10)
	for i := range few {
		few[i] = created[i*count/len(few)].ResourceID()
	}
	for _, c := range []struct {
		name    string
		objects []resource.ID
		least   int
	}{
		{"visible=10", few, len(few)},
		{"visible=all", []resource.ID{{Type: resource.TypeChannel}}, count},
	} {
		u, err := rbactestutil.CreateUser(
			ctx, db, layer.RBAC, layer.User, user.User{Name: c.name},
		)
		if err != nil {
			b.Fatalf("failed to create the user: %v", err)
		}
		if _, err = rbactestutil.Grant(
			ctx,
			db,
			layer.RBAC,
			layer.User,
			u.Key,
			[]access.Action{access.ActionRetrieve},
			c.objects...,
		); err != nil {
			b.Fatalf("failed to grant: %v", err)
		}
		b.Run(c.name, func(b *testing.B) {
			fCtx := AuthedCtx(b.Context(), u)
			b.ReportAllocs()
			for b.Loop() {
				res, err := retrieve(fCtx, apichannel.RetrieveRequest{})
				if err != nil {
					b.Fatalf("failed to retrieve: %v", err)
				}
				if len(res.Channels) < c.least {
					b.Fatalf("got %d channels, not %d", len(res.Channels), c.least)
				}
			}
		})
	}
}
