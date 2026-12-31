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
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Dispatch text", func() {
	renameTo := func(key channel.Key, name string) apichannel.DispatchRequest {
		return apichannel.DispatchRequest{
			Key: key,
			Actions: []channel.Action{
				channel.NewSetAction(
					channel.SetPayload{Path: []string{"handle"}, Value: name},
				),
			},
		}
	}

	updater := func(ctx SpecContext, objects ...resource.ID) user.User {
		GinkgoHelper()
		u := CreateUser(ctx, db, layer)
		grantOn(ctx, u.ResourceID(), []access.Action{access.ActionUpdate}, objects...)
		return u
	}

	DescribeTable(
		"Should refuse a rename whose text edit the subject cannot make, and "+
			"name the Arc only to a subject that can retrieve it",
		func(ctx SpecContext, retrievable bool) {
			ch := channel.Channel{
				Handle:   UniqueChannelName(),
				DataType: telem.Float32T,
				Virtual:  true,
			}
			fn := func(name string) string {
				return "func a() f64 {\n    return " + name + "\n}"
			}
			a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
				Name: UniqueChannelName(),
				Source: arc.Source{
					Variant: arc.TextSource{Text: text.Text{Raw: fn(ch.Handle)}},
				},
			}}}
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				if err := channelSvc.NewWriter(tx).Create(ctx, &ch); err != nil {
					return err
				}
				return layer.Arc.NewWriter(tx).Create(ctx, &a)
			})).To(Succeed())
			u := updater(ctx, channel.ResourceID(ch.Key()))
			match := Denied(u, access.ActionUpdate, a.ResourceID())
			if retrievable {
				GrantRetrieve(ctx, db, layer, u, a.ResourceID())
			} else {
				match = SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(
						"%s cannot update a record that it cannot retrieve",
						u.ResourceID(),
					)),
					Not(MatchError(ContainSubstring(a.ResourceID().String()))),
				)
			}
			Expect(dispatch(
				AuthedCtx(ctx, u),
				renameTo(ch.Key(), UniqueChannelName()),
			)).Error().To(match)
			Expect(retrieveChannel(ctx, ch.Key()).Handle).To(Equal(ch.Handle))
			src, ok := MustSucceed2(layer.Arc.ReadText(ctx, db, a.Base().Key))
			Expect(ok).To(BeTrue())
			Expect(src.Source).To(Equal(fn(ch.Handle)))
		},
		Entry("a subject that cannot retrieve the Arc", false),
		Entry("a subject that can retrieve the Arc", true),
	)

	It("Should refuse a channel that does not exist", func(ctx SpecContext) {
		Expect(dispatch(
			AuthedCtx(ctx, updater(ctx, resource.ID{Type: resource.TypeChannel})),
			renameTo(channel.Key(1<<30), UniqueChannelName()),
		)).Error().To(MatchError(query.ErrNotFound))
	})

	DescribeTable(
		"Should refuse a channel that the subject cannot update as it refuses a key "+
			"that names no channel, before it prepares the text",
		func(ctx SpecContext, acts func() []channel.Action) {
			ch := createChannel(ctx, telem.Float32T)
			u := CreateUser(ctx, db, layer)
			missing := channel.Key(1 << 30)
			Expect(dispatch(AuthedCtx(ctx, u), apichannel.DispatchRequest{
				Key:     ch.Key(),
				Actions: acts(),
			})).Error().To(Denied(u, access.ActionUpdate, channel.ResourceID(ch.Key())))
			Expect(dispatch(AuthedCtx(ctx, u), apichannel.DispatchRequest{
				Key:     missing,
				Actions: acts(),
			})).Error().To(Denied(u, access.ActionUpdate, channel.ResourceID(missing)))
			stored := retrieveChannel(ctx, ch.Key())
			Expect(stored.Handle).To(Equal(ch.Handle))
			Expect(stored.Group).To(BeNil())
		},
		Entry("a rename", func() []channel.Action {
			rename := channel.RenamePayload{Name: UniqueChannelName()}
			return []channel.Action{channel.NewRenameAction(rename)}
		}),
		Entry("a move to a folder that does not exist", func() []channel.Action {
			missing := uuid.New()
			return []channel.Action{channel.NewSetAction(channel.SetPayload{
				Path:  []string{"group"},
				Value: &missing,
			})}
		}),
	)

	// dispatchInTx dispatches req as u in an open transaction, as a batch does.
	dispatchInTx := func(
		ctx SpecContext,
		u user.User,
		req apichannel.DispatchRequest,
	) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := apiSvc.Dispatch(AuthedCtx(ctx, u), tx, req)
			return err
		})
	}

	It("Should rename a channel in an open transaction", func(ctx SpecContext) {
		ch := createChannel(ctx, telem.Float32T)
		u := updater(ctx, channel.ResourceID(ch.Key()))
		name := UniqueChannelName()
		Expect(dispatchInTx(ctx, u, renameTo(ch.Key(), name))).To(Succeed())
		Expect(retrieveChannel(ctx, ch.Key()).Handle).To(Equal(name))
	}, SpecTimeout(30*time.Second))

	It("Should check access in an open transaction before it reads the channel", func(
		ctx SpecContext,
	) {
		u := CreateUser(ctx, db, layer)
		missing := channel.Key(1 << 30)
		Expect(dispatchInTx(ctx, u, renameTo(missing, UniqueChannelName()))).
			To(Denied(u, access.ActionUpdate, channel.ResourceID(missing)))
	}, SpecTimeout(30*time.Second))

	It("Should refuse a move to a folder that does not exist with the error of the "+
		"group field", func(ctx SpecContext) {
		ch := createChannel(ctx, telem.Float32T)
		missing := uuid.New()
		u := updater(ctx, channel.ResourceID(ch.Key()))
		Expect(dispatch(AuthedCtx(ctx, u), apichannel.DispatchRequest{
			Key: ch.Key(),
			Actions: []channel.Action{channel.NewSetAction(channel.SetPayload{
				Path:  []string{"group"},
				Value: &missing,
			})},
		})).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring("group: group %s does not exist", missing)),
		))
		Expect(retrieveChannel(ctx, ch.Key()).Group).To(BeNil())
	})
})
