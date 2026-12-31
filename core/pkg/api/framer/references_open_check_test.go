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
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Reference changes at open", func() {
	// The TypeScript and Python clients read the first response of a stream as its open
	// ack.
	It("Should send the open ack before any reference change", func(ctx SpecContext) {
		var references channel.Channel
		Expect(channelSvc.NewRetrieve().
			Where(channel.MatchHandles("sy_reference_change")).
			Entry(&references).
			Exec(ctx, db)).To(Succeed())
		shown := channel.Channel{
			Handle:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		proj := project.Project{Name: uuid.New().String()}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			if err := svc.Project.NewWriter(tx).Create(ctx, &proj); err != nil {
				return err
			}
			return svc.Channel.NewWriter(tx).Create(ctx, &shown)
		})).To(Succeed())
		u := createUserGranted(ctx, append(
			svcframer.ResourceIDs(channel.Keys{references.Key()}),
			resource.ID{Type: resource.TypeChannel},
			resource.ID{Type: resource.TypeSchematic},
		)...)
		var value schematic.ReadoutNodeConfig
		value.SetDefaults()
		value.Channel = shown.Key()
		// Writers commit links while the stream opens, so a change waits to be sent
		// when the stream starts to send.
		const writers = 4
		wCtx, stop := context.WithCancel(ctx)
		written := make(chan error, writers)
		for range writers {
			go func() {
				for wCtx.Err() == nil {
					if err := db.WithTx(wCtx, func(tx gorp.Tx) error {
						return svc.Schematic.NewWriter(tx).Create(
							wCtx,
							&schematic.Schematic{
								Name:    uuid.New().String(),
								Project: &proj.Key,
								Nodes: []schematic.Node{{
									Key:    "value",
									Config: schematic.NodeConfig{Variant: value},
								}},
							},
						)
					}); err != nil && wCtx.Err() == nil {
						written <- err
						return
					}
				}
				written <- nil
			}()
		}
		DeferCleanup(func() {
			stop()
			for range writers {
				Eventually(
					written,
				).WithTimeout(5 * time.Second).
					Should(Receive(BeNil()))
			}
		})
		client, server := freightertestutil.NewStreams[
			apiframer.StreamerRequest,
			apiframer.StreamerResponse,
		](ctx)
		done := make(chan error, 1)
		go func() { done <- apiSvc.Stream(subjectCtx(ctx, u.ResourceID()), server) }()
		DeferCleanup(func() {
			Expect(client.CloseSend()).To(Succeed())
			Eventually(done).WithTimeout(5 * time.Second).Should(Receive())
		})
		Expect(client.Send(apiframer.StreamerRequest{
			Keys: channel.Keys{references.Key()},
		})).To(Succeed())
		first := MustSucceed(client.Receive())
		stop()
		Expect(first.Frame.Empty()).To(BeTrue())
	})
})
