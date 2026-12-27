// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package control_test

import (
	"fmt"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apicontrol "github.com/synnaxlabs/synnax/pkg/api/control"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	xcontrol "github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// framerTypeOnly is the type-level resource ID granting access across all channels.
var framerTypeOnly = resource.ID{Type: resource.TypeFramer}

// channelCounter names each channel distinctly. The mock cluster persists channels
// across specs in the suite.
var channelCounter atomic.Uint64

// createChannel creates a virtual channel with a unique name.
func createChannel(ctx SpecContext) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{
		Name:     fmt.Sprintf("control_%d", channelCounter.Add(1)),
		DataType: telem.Float64T,
		Virtual:  true,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// openWriter opens a writer that acquires control over keys under the given subject.
func openWriter(
	ctx SpecContext,
	subject string,
	keys ...channel.Key,
) {
	GinkgoHelper()
	DeferClose(MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
		Keys:           keys,
		Start:          telem.SecondTS,
		Sync:           new(true),
		ControlSubject: xcontrol.Subject{Name: subject},
	})))
}

var _ = Describe("Service.Retrieve", func() {
	It("Should return the state of the requested channels", func(ctx SpecContext) {
		ch := createChannel(ctx)
		openWriter(ctx, "philadelphia", ch.Key())
		author := newUser(ctx)
		grantOn(
			ctx,
			author.ResourceID(),
			[]access.Action{access.ActionRetrieve},
			framerTypeOnly,
		)
		res := MustSucceed(retrieve(
			authedCtx(ctx, author),
			apicontrol.RetrieveRequest{Keys: channel.Keys{ch.Key()}},
		))
		Expect(res.States).To(ConsistOf(SatisfyAll(
			HaveField("Subject.Name", "philadelphia"),
			HaveField("Resource", ch.Key()),
			HaveField("Authority", xcontrol.AuthorityAbsolute),
		)))
	})

	It("Should return no states for an uncontrolled channel", func(ctx SpecContext) {
		ch := createChannel(ctx)
		author := newUser(ctx)
		grantOn(
			ctx,
			author.ResourceID(),
			[]access.Action{access.ActionRetrieve},
			framerTypeOnly,
		)
		Expect(MustSucceed(retrieve(
			authedCtx(ctx, author),
			apicontrol.RetrieveRequest{Keys: channel.Keys{ch.Key()}},
		)).States).To(BeEmpty())
	})

	It("Should reject a subject without retrieve access", func(ctx SpecContext) {
		ch := createChannel(ctx)
		openWriter(ctx, "denver", ch.Key())
		Expect(retrieve(
			authedCtx(ctx, newUser(ctx)),
			apicontrol.RetrieveRequest{Keys: channel.Keys{ch.Key()}},
		)).Error().To(MatchError(access.ErrDenied))
	})

	It(
		"Should deny a named channel that no one controls without retrieve access",
		func(ctx SpecContext) {
			ch := createChannel(ctx)
			u := newUser(ctx)
			Expect(retrieve(
				authedCtx(ctx, u),
				apicontrol.RetrieveRequest{Keys: channel.Keys{ch.Key()}},
			)).Error().To(MatchError(access.Denied(
				rbactestutil.Subject(u.ResourceID()),
				access.ActionRetrieve,
				framer.ResourceIDs(channel.Keys{ch.Key()})[0],
			).Error()))
		},
	)

	It(
		"Should leave out the channels the subject cannot retrieve",
		func(ctx SpecContext) {
			allowed, blocked := createChannel(ctx), createChannel(ctx)
			openWriter(ctx, "boston", allowed.Key(), blocked.Key())
			author := newUser(ctx)
			grantOn(
				ctx,
				author.ResourceID(),
				[]access.Action{access.ActionRetrieve},
				framer.ResourceIDs(channel.Keys{allowed.Key()})...,
			)
			res := MustSucceed(
				retrieve(authedCtx(ctx, author), apicontrol.RetrieveRequest{}),
			)
			Expect(res.States).To(ConsistOf(SatisfyAll(
				HaveField("Subject.Name", "boston"),
				HaveField("Resource", allowed.Key()),
				HaveField("Authority", xcontrol.AuthorityAbsolute),
			)))
		},
	)
})
