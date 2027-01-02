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

	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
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
	db, layer := openBenchLayer(b)
	svc := openBenchService(b, db, layer)
	retrieve := bind.Read(NewBinder(db, layer), svc.Retrieve)
	created := make([]channel.Channel, count)
	for i := range created {
		created[i] = channel.Channel{
			Name:     fmt.Sprintf("bench_visible_%d", i),
			DataType: telem.Float32T,
			Virtual:  true,
		}
	}
	if err := db.WithTx(b.Context(), func(tx gorp.Tx) error {
		return layer.Channel.NewWriter(tx).CreateMany(b.Context(), &created)
	}); err != nil {
		b.Fatalf("failed to create the channels: %v", err)
	}
	few := make([]resource.ID, 10)
	for i := range few {
		few[i] = created[i*count/len(few)].ResourceID()
	}
	run := func(name string, visible func(got int) bool, objects ...resource.ID) {
		fCtx := openBenchReader(b, db, layer, name, objects)
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				res, err := retrieve(fCtx, apichannel.RetrieveRequest{})
				if err != nil {
					b.Fatalf("failed to retrieve: %v", err)
				}
				if got := len(res.Channels); !visible(got) {
					b.Fatalf("got %d channels", got)
				}
			}
		})
	}
	run("visible=10", func(got int) bool { return got == len(few) }, few...)
	// The Core has channels of its own too.
	run(
		"visible=all",
		func(got int) bool { return got >= count },
		resource.ID{Type: resource.TypeChannel},
	)
}

// openBenchReader creates a user that can retrieve objects, and returns a context that
// carries it.
func openBenchReader(
	b *testing.B,
	db *gorp.DB,
	layer *service.Layer,
	name string,
	objects []resource.ID,
) freighter.Context {
	b.Helper()
	u, err := rbactestutil.CreateUser(
		b.Context(), db, layer.RBAC, layer.User, user.User{Name: name},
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
		[]access.Action{access.ActionRetrieve},
		objects...,
	); err != nil {
		b.Fatalf("failed to grant: %v", err)
	}
	return AuthedCtx(b.Context(), u)
}
