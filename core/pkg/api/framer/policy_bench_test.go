// Copyright 2027 Synnax Labs, Inc.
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
	"uuid"

	"github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	xtestutil "github.com/synnaxlabs/x/testutil"
)

// policyContext creates a user whose role has one policy for each of objects, and
// returns a Freighter context that carries the user as its subject.
func policyContext(
	ctx context.Context,
	layer *service.Layer,
	db *gorp.DB,
	objects []resource.ID,
) freighter.Context {
	u := xtestutil.MustSucceed(rbactestutil.CreateUser(
		ctx,
		db,
		layer.RBAC,
		layer.User,
		user.User{Name: "bench-" + uuid.New().String()},
	))
	policies := make([]policy.Policy, len(objects))
	for i, object := range objects {
		policies[i] = policy.Policy{
			Role:    u.Role,
			Name:    fmt.Sprintf("policy %d of %s", i, u.Name),
			Objects: []resource.ID{object},
			Actions: []access.Action{access.ActionCreate, access.ActionRetrieve},
		}
	}
	gomega.Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return layer.RBAC.Policy.NewWriter(tx, false).CreateMany(ctx, &policies)
	})).To(gomega.Succeed())
	return apitestutil.AuthedCtx(ctx, u)
}

// BenchmarkPolicyOpen measures the open and close of a writer and of a streamer on
// stored channels. The role of the subject has one policy for all channels, or 1,000
// policies that name one channel each.
func BenchmarkPolicyOpen(b *testing.B) {
	layer, db := openServiceLayer(b)
	api := openService(layer, db)
	keys := createDataChannels(b.Context(), layer, db, 1000)
	ids := svcframer.ResourceIDs(keys)
	for _, objects := range [][]resource.ID{{{Type: resource.TypeFramer}}, ids} {
		fCtx := policyContext(b.Context(), layer, db, objects)
		for _, n := range []int{1, len(keys)} {
			name := fmt.Sprintf("policies=%d/channels=%d", len(objects), n)
			b.Run("writer/"+name, func(b *testing.B) {
				benchOpen(b, fCtx, api.Write, apiframer.WriterRequest{
					Config: apiframer.WriterConfig{
						ControlSubject: control.WriterSubject{Name: "bench"},
						Keys:           keys[:n],
						Start:          telem.SecondTS,
						ArrivalTimed:   true,
					},
				})
			})
			b.Run("streamer/"+name, func(b *testing.B) {
				benchOpen(
					b,
					fCtx,
					api.Stream,
					apiframer.StreamerRequest{Keys: keys[:n]},
				)
			})
		}
	}
}

// benchOpen measures a stream that serve handles, from the send of req, through the
// first response, to the return of serve.
func benchOpen[RQ, RS freighter.Payload](
	b *testing.B,
	ctx freighter.Context,
	serve func(context.Context, freighter.ServerStream[RQ, RS]) error,
	req RQ,
) {
	b.Helper()
	b.ReportAllocs()
	for b.Loop() {
		// A serve that returns early ends the stream, so Receive does not block.
		streamCtx, cancel := context.WithCancel(ctx)
		client, server := freightertestutil.NewStreams[RQ, RS](streamCtx)
		done := make(chan error, 1)
		go func() {
			defer cancel()
			done <- serve(ctx, server)
		}()
		if err := client.Send(streamCtx, req); err != nil {
			b.Fatal(err)
		}
		if _, err := client.Receive(streamCtx); err != nil {
			b.Fatal(errors.Join(err, <-done))
		}
		if err := client.CloseSend(); err != nil {
			b.Fatal(err)
		}
		if err := <-done; err != nil {
			b.Fatal(err)
		}
	}
}
