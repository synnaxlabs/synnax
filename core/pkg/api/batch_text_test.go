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
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/gofiber/fiber/v3"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	apiarc "github.com/synnaxlabs/synnax/pkg/api/arc"
	apigroup "github.com/synnaxlabs/synnax/pkg/api/group"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	. "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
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
			Name:     UniqueChannelName(),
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
		ops := crdt.New(2).Insert(0, fn(f.Name+"."+ch.Name))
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
		req.Header.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSON)
		req.Header.Set(fiber.HeaderAccept, fiber.MIMEApplicationJSON)
		req.Header.Set(fiber.HeaderAuthorization, "Bearer "+rootToken)
		res := send(req)
		Expect(res.Body.Close()).To(Succeed())
		Expect(res.StatusCode).To(Equal(http.StatusOK))
		src, ok := MustSucceed2(svc.Arc.ReadText(ctx, db, a.Base().Key))
		Expect(ok).To(BeTrue())
		Expect(src).To(Equal(fn(parent.Name + "." + f.Name + "." + ch.Name)))
	})
})
