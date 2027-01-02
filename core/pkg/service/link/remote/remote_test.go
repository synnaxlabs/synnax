// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remote_test

import (
	"context"
	"io"
	stdnet "net"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/link/remote"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Core", func() {
	var (
		here, there served
		as          user.Key
		core        *remote.Core
	)
	open := func(key link.Key) *remote.Core {
		c := remote.NewCore(here.Link, key)
		DeferCleanup(c.Close)
		return c
	}
	sessions := func(ctx context.Context) (found []auth.Session) {
		GinkgoHelper()
		Expect(there.Auth.NewRetrieve().
			Where(auth.MatchSubjects(user.ResourceID(as))).
			Entries(&found).
			Exec(ctx, there.db)).To(Succeed())
		return found
	}
	BeforeEach(func(ctx SpecContext) {
		here, there = serve(ctx, "Core B"), serve(ctx, "Core A")
		var apiKey string
		as, apiKey = there.createUser(ctx)
		key := here.linkTo(ctx, "Core A", there.address, apiKey)
		Eventually(func() error {
			session, err := here.Link.Session(ctx, key)
			if err != nil {
				return err
			}
			session.Close()
			return nil
		}).WithTimeout(10 * time.Second).Should(Succeed())
		core = open(key)
	})

	It("Should return the identity of the other Core", func(ctx SpecContext) {
		Expect(core.Identity(ctx)).To(Equal(remote.Identity{
			ClusterKey: there.clusterKey, StoreKey: there.Core.StoreKey(),
		}))
		Expect(there.Core.StoreKey()).ToNot(Equal(here.Core.StoreKey()))
	})

	It("Should log in once for all of its calls, and log out at the end", func(
		ctx SpecContext,
	) {
		before := len(sessions(ctx))
		Expect(core.Identity(ctx)).To(HaveField("ClusterKey", there.clusterKey))
		Expect(core.Identity(ctx)).To(HaveField("ClusterKey", there.clusterKey))
		Expect(sessions(ctx)).To(HaveLen(before + 1))
		core.Close()
		Eventually(sessions).WithArguments(ctx).Should(HaveLen(before))
	})

	It("Should log in again after its session ended", func(ctx SpecContext) {
		type channels struct {
			Channels []struct{} `json:"channels"`
		}
		retrieve := func(ctx context.Context) (channels, error) {
			return core.Send[struct{}, channels](
				ctx, "/api/v1/channel/retrieve", struct{}{},
			)
		}
		// A Core has channels for its own metrics.
		held := HaveField("Channels", Not(BeEmpty()))
		Expect(retrieve(ctx)).To(held)
		Expect(there.db.WithTx(ctx, func(tx gorp.Tx) error {
			w := there.Auth.NewWriter(tx)
			for _, s := range sessions(ctx) {
				if err := w.Delete(ctx, s.Key); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		Eventually(retrieve).WithArguments(ctx).
			WithTimeout(20 * time.Second).
			Should(held)
	})

	It("Should exchange messages on a stream", func(ctx SpecContext) {
		type request struct {
			KeepAlive telem.TimeSpan `json:"keep_alive"`
		}
		stream := MustSucceed(core.Stream[request, struct{}](
			ctx, "/api/v1/frame/stream", json.Codec,
		))
		// The Core refuses this one, so the refusal shows that the message arrived.
		Expect(stream.Send(request{KeepAlive: 1})).To(Succeed())
		Expect(stream.Receive()).Error().To(MatchError(validate.ErrValidation))
	})

	It("Should download a response in the content type of the caller", func(
		ctx SpecContext,
	) {
		type request struct {
			Keys       channel.Keys      `json:"keys"`
			TimeRanges []telem.TimeRange `json:"time_ranges"`
		}
		ch := channel.Channel{
			Name: channeltestutil.UniqueChannelName(), DataType: telem.Int64T,
		}
		Expect(there.db.WithTx(ctx, func(tx gorp.Tx) error {
			return there.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		body := MustSucceed(core.Download(
			ctx, "/api/v1/frame/read", "text/csv", request{
				Keys:       channel.Keys{ch.Key()},
				TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
			},
		))
		Expect(io.ReadAll(body)).ToNot(BeEmpty())
		Expect(body.Close()).To(Succeed())
	})

	It("Should return link.ErrDown while the link is down", func(ctx SpecContext) {
		closed := MustSucceed(stdnet.Listen("tcp", "127.0.0.1:0"))
		address := MustSucceed(net.Parse(closed.Addr().String()))
		Expect(closed.Close()).To(Succeed())
		down := open(here.linkTo(ctx, "Core C", address, "no key"))
		Expect(down.Identity(ctx)).Error().To(MatchError(link.ErrDown))
		Expect(down.Stream[struct{}, struct{}](
			ctx, "/api/v1/frame/stream", json.Codec,
		)).Error().To(MatchError(link.ErrDown))
		Expect(down.Download(ctx, "/api/v1/frame/read", "text/csv", struct{}{})).
			Error().To(MatchError(link.ErrDown))
	})
})
