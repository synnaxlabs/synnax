// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package avatar_test

import (
	"context"
	"encoding/json/v2"
	"image/color"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/avatar"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/confluence"
	. "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Signals", Ordered, ContinueOnFailure, func() {
	var (
		env   *svctestutil.Signals
		users *gorp.Table[user.Key, *user.User]
		svc   *avatar.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		db := env.Node.DB
		users = openUsers(ctx, db)
		svc = MustOpen(avatar.OpenService(ctx, avatar.ServiceConfig{
			DB:      db,
			Signals: env.Provider,
		}))
		env.Run()
	})
	// next waits for the next sample on responses.
	next := func(responses confluence.Outlet[framer.StreamerResponse]) []byte {
		GinkgoHelper()
		var res framer.StreamerResponse
		Eventually(responses.Outlet(), 5*time.Second).Should(Receive(&res))
		var samples [][]byte
		for sample := range SeriesAt(res.Frame, 0).Samples() {
			samples = append(samples, sample)
		}
		Expect(samples).To(HaveLen(1))
		return samples[0]
	}
	// expectOnlyReaders expects that the streamer sends sample on the channel with the
	// given name only to subjects that can retrieve subject.
	expectOnlyReaders := func(
		ctx context.Context,
		name string,
		sample []byte,
		subject resource.ID,
	) {
		GinkgoHelper()
		var ch channel.Channel
		Expect(env.Channel.NewRetrieve().
			Where(channel.MatchNames(name)).
			Entry(&ch).
			Exec(ctx, env.Node.DB)).To(Succeed())
		check := MustBeOk(env.Provider.Records()[ch.Key()].Check(sample))
		Expect(check(func(id resource.ID) bool { return id == subject })).To(BeTrue())
		Expect(check(func(id resource.ID) bool { return id != subject })).To(BeFalse())
	}
	set := func(ctx context.Context, subject resource.ID, c color.Color) {
		GinkgoHelper()
		img := MustSucceed(svc.Prepare(ctx, encodePNG(solid(8, 8, c))))
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Set(ctx, subject, img)
		})).To(Succeed())
	}

	It("Should announce a change without the picture, to readers of the user", func(
		ctx SpecContext,
	) {
		sets := env.OpenStreamer(ctx, "sy_avatar_set")
		alice := createUser(ctx, env.Node.DB, users)
		set(ctx, alice, color.White)
		base := retrieve(ctx, env.Node.DB, svc, alice)[0].Base()
		sample := next(sets)
		var fields map[string]any
		Expect(json.Unmarshal(sample, &fields)).To(Succeed())
		Expect(fields).To(Equal(map[string]any{
			"key":     base.Key.String(),
			"subject": map[string]any{"type": "user", "key": alice.Key},
		}))
		expectOnlyReaders(ctx, "sy_avatar_set", sample, alice)
	})

	It("Should announce a removal", func(ctx SpecContext) {
		alice := createUser(ctx, env.Node.DB, users)
		set(ctx, alice, color.White)
		key := retrieve(ctx, env.Node.DB, svc, alice)[0].Base().Key
		sets := env.OpenStreamer(ctx, "sy_avatar_set")
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Remove(ctx, alice)
		})).To(Succeed())
		Expect(svctestutil.ReceiveSetKey(sets)).To(Equal(key))
	})

	It("Should announce a deletion with the user, to readers of the user", func(
		ctx SpecContext,
	) {
		alice := createUser(ctx, env.Node.DB, users)
		set(ctx, alice, color.White)
		key := retrieve(ctx, env.Node.DB, svc, alice)[0].Base().Key
		deletes := env.OpenStreamer(ctx, "sy_avatar_delete")
		deleteUser(ctx, env.Node.DB, users, alice)
		sample := next(deletes)
		Expect(sample).To(Equal(key[:]))
		expectOnlyReaders(ctx, "sy_avatar_delete", sample, alice)
	})
})
