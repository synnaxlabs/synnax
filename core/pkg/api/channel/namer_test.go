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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Namer", func() {
	var (
		namer *apichannel.Namer
		logs  *observer.ObservedLogs
		ch    channel.Channel
		chErr error
		// broken is a subject whose access check fails.
		broken = resource.ID{Type: resource.TypeUser, Key: "not-a-uuid"}
	)
	BeforeEach(func(ctx SpecContext) {
		core, observed := observer.New(zap.WarnLevel)
		logs = observed
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		namer = MustSucceed(apichannel.NewNamer(apichannel.NamerConfig{
			DB:              db,
			Channel:         channelSvc,
			RBAC:            rbacSvc,
			Instrumentation: alamos.New("namer", alamos.WithLogger(logger)),
		}))
		ch = channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		chErr = errors.Wrap(
			cesium.ChannelError{Key: uint32(ch.Key()), Err: errors.New("disk full")},
			"write failed",
		)
	})
	newUser := func(ctx SpecContext) user.User {
		GinkgoHelper()
		return MustSucceed(rbactestutil.CreateUser(
			ctx, db, rbacSvc, userSvc,
			user.User{Name: "namer-" + uuid.New().String()},
		))
	}

	It("Should name a channel that the subject can retrieve", func(ctx SpecContext) {
		u := newUser(ctx)
		grantOn(
			ctx,
			u.ResourceID(),
			[]access.Action{access.ActionRetrieve},
			channel.ResourceID(ch.Key()),
		)
		named := namer.Name(ctx, u.ResourceID(), chErr)
		Expect(named).To(MatchError(fmt.Sprintf(
			"write failed: channel %q: disk full",
			ch.Name,
		)))
		Expect(named).To(MatchError(chErr))
	})

	It("Should name the channel of a distribution channel error", func(
		ctx SpecContext,
	) {
		u := newUser(ctx)
		grantOn(
			ctx,
			u.ResourceID(),
			[]access.Action{access.ActionRetrieve},
			channel.ResourceID(ch.Key()),
		)
		err := distchannel.Error{Key: ch.Key(), Err: errors.New("disk full")}
		Expect(namer.Name(ctx, u.ResourceID(), err)).To(MatchError(
			fmt.Sprintf("channel %q: disk full", ch.Name),
		))
	})

	It("Should keep the key of a channel that the subject cannot retrieve", func(
		ctx SpecContext,
	) {
		u := newUser(ctx)
		Expect(namer.Name(ctx, u.ResourceID(), chErr)).To(BeIdenticalTo(chErr))
	})

	It("Should log a failed access check and keep the key", func(ctx SpecContext) {
		Expect(namer.Name(ctx, broken, chErr)).To(BeIdenticalTo(chErr))
		Expect(logs.FilterMessage(
			"failed to check access to the channels of an error",
		).Len()).To(Equal(1))
	})

	It("Should return an error with no channel key without an access check", func(
		ctx SpecContext,
	) {
		err := errors.New("no channel here")
		Expect(namer.Name(ctx, broken, err)).To(BeIdenticalTo(err))
		Expect(logs.Len()).To(BeZero())
	})

	It("Should return nil for a nil error", func(ctx SpecContext) {
		Expect(namer.Name(ctx, broken, nil)).To(Succeed())
		Expect(logs.Len()).To(BeZero())
	})
})
