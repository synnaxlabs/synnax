// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package api_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	apiarc "github.com/synnaxlabs/synnax/pkg/api/arc"
	apigroup "github.com/synnaxlabs/synnax/pkg/api/group"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	rbactestutil "github.com/synnaxlabs/synnax/pkg/service/access/rbac/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/crdt"
	"github.com/synnaxlabs/x/encoding/json"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("A batch that writes text and then moves a folder", func() {
	It("Should edit the text that an earlier request of the batch wrote, through the "+
		"route as the layer binds it", func(
		ctx SpecContext,
	) {
		f := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		parent := group.Group{Name: UniqueChannelName(), Scope: resource.TypeChannel}
		ch := channel.Channel{
			Handle:   UniqueChannelName(),
			DataType: telem.Float32T,
			Virtual:  true,
		}
		a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
			Name:   UniqueChannelName(),
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{}}},
		}}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			gw := svc.Group.NewWriter(tx)
			for _, g := range []*group.Group{&f, &parent} {
				if err := gw.Create(ctx, g); err != nil {
					return err
				}
			}
			ch.Group = &f.Key
			if err := svc.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
				return err
			}
			return svc.Arc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		// With the index current, only the batch's own writes can name the Arc.
		Expect(svc.Tree.Refresh(ctx)).To(Succeed())
		fn := func(path string) string { return "func a() f64 {\n    return " + path + "\n}" }
		ops := crdt.New(2).Insert(0, fn(f.Name+"."+ch.Handle))
		acts := make([]arc.Action, len(ops))
		for i, op := range ops {
			acts[i] = arc.NewInsertCharAction(arc.InsertCharPayload{
				ID:     op.ID,
				Origin: op.Origin,
				Side:   op.Side,
				Char:   op.Char,
			})
		}
		write := MustSucceed(json.Codec.Encode(apiarc.DispatchRequest{
			Key:     a.Base().Key,
			Actions: acts,
		}))
		move := MustSucceed(json.Codec.Encode(apigroup.DispatchRequest{
			Key: f.Key,
			Actions: []group.Action{group.NewSetParentAction(group.SetParentPayload{
				Parent: new(parent.ResourceID()),
			})},
		}))
		req := httptest.NewRequest(
			http.MethodPost,
			"/api/v1/batch",
			strings.NewReader(fmt.Sprintf(`{"requests": [
				{"endpoint": "/arc/dispatch", "payload": %s},
				{"endpoint": "/group/dispatch", "payload": %s}
			]}`, write, move)),
		)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Bearer "+rootToken)
		res := send(req)
		body := MustSucceed(io.ReadAll(res.Body))
		Expect(res.Body.Close()).To(Succeed())
		Expect(res.StatusCode).To(Equal(http.StatusOK), string(body))
		src, ok := MustSucceed2(svc.Arc.ReadText(ctx, db, a.Base().Key))
		Expect(ok).To(BeTrue())
		Expect(src.Source).To(Equal(fn(parent.Name + "." + f.Name + "." + ch.Handle)))
	})
})

var _ = Describe(
	"A batch that changes the handle of a folder whose text the subject cannot edit",
	func() {
		DescribeTable("Should refuse it, and name the Arc only to a subject that can "+
			"retrieve it",
			func(ctx SpecContext, retrievable bool) {
				f := group.Group{
					Name:   "Pressures",
					Handle: UniqueChannelName(),
					Scope:  resource.TypeChannel,
				}
				ch := channel.Channel{
					Handle:   UniqueChannelName(),
					DataType: telem.Float32T,
					Virtual:  true,
				}
				src := "func a() f64 {\n    return " + f.Handle + "." + ch.Handle + "\n}"
				a := arc.Arc{Variant: arc.AutomationArc{Base: arc.Base{
					Name: UniqueChannelName(),
					Source: arc.Source{
						Variant: arc.TextSource{Text: text.Text{Raw: src}},
					},
				}}}
				Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := svc.Group.NewWriter(tx).Create(ctx, &f); err != nil {
						return err
					}
					ch.Group = &f.Key
					if err := svc.Channel.NewWriter(tx).Create(ctx, &ch); err != nil {
						return err
					}
					return svc.Arc.NewWriter(tx).Create(ctx, &a)
				})).To(Succeed())
				u := MustSucceed(
					rbactestutil.CreateUser(ctx, db, svc.RBAC, svc.User, user.User{
						Name: "user-" + uuid.New().String(),
					}),
				)
				grant := func(action access.Action, object resource.ID) {
					GinkgoHelper()
					MustSucceed(rbactestutil.Grant(
						ctx,
						db,
						svc.RBAC,
						svc.User,
						u.Key,
						[]access.Action{action},
						object,
					))
				}
				grant(access.ActionUpdate, f.ResourceID())
				match := SatisfyAll(
					MatchError(access.ErrDenied),
					MatchError(ContainSubstring(
						"%s cannot update a record that it cannot retrieve",
						u.ResourceID(),
					)),
					Not(MatchError(ContainSubstring(a.ResourceID().String()))),
				)
				if retrievable {
					grant(access.ActionRetrieve, a.ResourceID())
					match = SatisfyAll(
						MatchError(access.ErrDenied),
						MatchError(ContainSubstring(
							"%s cannot update %s",
							u.ResourceID(),
							a.ResourceID(),
						)),
					)
				}
				rename := MustSucceed(json.Codec.Encode(apigroup.DispatchRequest{
					Key: f.Key,
					Actions: []group.Action{group.NewSetAction(group.SetPayload{
						Path:  []string{"handle"},
						Value: UniqueChannelName(),
					})},
				}))
				Expect(execBatch(ctx, u, fmt.Sprintf(
					`{"requests": [{"endpoint": "/group/dispatch", "payload": %s}]}`,
					rename,
				))).Error().To(match)
				stored, ok := MustSucceed2(svc.Arc.ReadText(ctx, db, a.Base().Key))
				Expect(ok).To(BeTrue())
				Expect(stored.Source).To(Equal(src))
			},
			Entry("a subject that cannot retrieve the Arc", false),
			Entry("a subject that can retrieve the Arc", true),
		)
	},
)
