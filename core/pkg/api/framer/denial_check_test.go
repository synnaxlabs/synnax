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
	"fmt"
	"strconv"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	freightertestutil "github.com/synnaxlabs/freighter/testutil"
	"github.com/synnaxlabs/gorp"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	svcframer "github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Check: framer denials and channels the subject cannot see", func() {
	virtual := func(ctx SpecContext) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	calculated := func(ctx SpecContext, expression string) channel.Channel {
		GinkgoHelper()
		return MustSucceed(creator.Create(ctx, calctestutil.Calculation{
			Name:       UniqueChannelName(),
			DataType:   telem.Float32T,
			Expression: expression,
		}))
	}
	// data returns the resource of the data of ch.
	data := func(ch channel.Channel) resource.ID {
		return svcframer.ResourceIDs(channel.Keys{ch.Key()})[0]
	}
	// hides matches a denial whose text names neither the key nor the name of any of
	// chs.
	hides := func(chs ...channel.Channel) types.GomegaMatcher {
		ms := make([]types.GomegaMatcher, 0, 1+2*len(chs))
		ms = append(ms, MatchError(access.ErrDenied))
		for _, ch := range chs {
			ms = append(
				ms,
				Not(MatchError(ContainSubstring(strconv.Itoa(int(ch.Key()))))),
				Not(MatchError(ContainSubstring(ch.Name))),
			)
		}
		return SatisfyAll(ms...)
	}
	read := func(ctx SpecContext, subject resource.ID, keys ...channel.Key) error {
		_, err := apiSvc.Read(subjectCtx(ctx, subject), apiframer.ReadRequest{
			Keys:       keys,
			TimeRanges: []telem.TimeRange{telem.TimeRangeMax},
		})
		return err
	}

	It("Should hide a channel that a calculation reads through another calculation",
		func(ctx SpecContext) {
			secret := virtual(ctx)
			inner := calculated(ctx, fmt.Sprintf("return %s * 2", secret.Name))
			outer := calculated(ctx, fmt.Sprintf("return %s * 2", inner.Name))
			u := createUserGranted(
				ctx,
				data(outer),
				data(inner),
				channel.ResourceID(inner.Key()),
			)
			Expect(read(ctx, u.ResourceID(), outer.Key())).To(hides(secret))
		},
	)

	It("Should hide both levels when the subject sees neither", func(ctx SpecContext) {
		secret := virtual(ctx)
		inner := calculated(ctx, fmt.Sprintf("return %s * 2", secret.Name))
		outer := calculated(ctx, fmt.Sprintf("return %s * 2", inner.Name))
		u := createUserGranted(ctx, data(outer))
		Expect(read(ctx, u.ResourceID(), outer.Key())).To(hides(secret, inner))
	})

	It("Should hide a hidden input next to an input that the subject can read",
		func(ctx SpecContext) {
			seen, secret := virtual(ctx), virtual(ctx)
			calc := calculated(
				ctx,
				fmt.Sprintf("return %s + %s", seen.Name, secret.Name),
			)
			u := createUserGranted(
				ctx,
				data(calc),
				data(seen),
				channel.ResourceID(seen.Key()),
			)
			Expect(read(ctx, u.ResourceID(), calc.Key())).To(hides(secret))
		},
	)

	It("Should hide a hidden input that a later stream request adds", func(
		ctx SpecContext,
	) {
		first, secret := virtual(ctx), virtual(ctx)
		calc := calculated(ctx, fmt.Sprintf("return %s * 2", secret.Name))
		u := createUserGranted(ctx, data(first), data(calc))
		client, server := freightertestutil.NewStreams[
			apiframer.StreamerRequest,
			apiframer.StreamerResponse,
		](ctx)
		done := make(chan error, 1)
		go func() { done <- apiSvc.Stream(subjectCtx(ctx, u.ResourceID()), server) }()
		Expect(client.Send(apiframer.StreamerRequest{
			Keys: channel.Keys{first.Key()},
		})).To(Succeed())
		Expect(MustSucceed(client.Receive()).Frame.Empty()).To(BeTrue())
		Expect(client.Send(apiframer.StreamerRequest{
			Keys: channel.Keys{first.Key(), calc.Key()},
		})).To(Succeed())
		Eventually(done).WithTimeout(5 * time.Second).Should(Receive(hides(secret)))
		Expect(client.CloseSend()).To(Succeed())
	})

	It("Should name an index that the read also names", func(ctx SpecContext) {
		index := channel.Channel{
			Name:     UniqueChannelName(),
			DataType: telem.TimestampT,
			IsIndex:  true,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &index)
		})).To(Succeed())
		indexed := channel.Channel{
			Name:       UniqueChannelName(),
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Channel.NewWriter(tx).Create(ctx, &indexed)
		})).To(Succeed())
		u := createUserGranted(ctx, data(indexed), channel.ResourceID(indexed.Key()))
		Expect(apiSvc.Read(subjectCtx(ctx, u.ResourceID()), apiframer.ReadRequest{
			Keys:               channel.Keys{indexed.Key(), index.Key()},
			TimeRanges:         []telem.TimeRange{telem.TimeRangeMax},
			TimestampsIncluded: true,
		})).Error().To(MatchError(
			access.Denied(u.ResourceID(), access.ActionRetrieve, data(index)),
		))
	})
})
