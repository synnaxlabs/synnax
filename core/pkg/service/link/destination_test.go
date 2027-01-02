// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("Destination", func() {
	var (
		s     services
		db    *gorp.DB
		first uuid.UUID
		other uuid.UUID
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		db = env.DB
		s = openServices(ctx, db, env.Status, env.Rack, nil)
		first, other = uuid.New(), uuid.New()
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			createUser(ctx, tx, first)
			createUser(ctx, tx, other)
			return nil
		})).To(Succeed())
	})
	dial := func() link.Route {
		return link.Route{Variant: link.DialRoute{
			Address: net.Address{Host: "core-a.example.com"},
			Transport: tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
				ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
			}}},
			User: &first,
		}}
	}
	answer := func() link.Route {
		return link.Route{Variant: link.AnswerRoute{User: first}}
	}
	// redirected stores a link with the route, sets the value at the path, and returns
	// the records whose secrets the change redirects, and the ID of the link.
	redirected := func(
		ctx SpecContext,
		route link.Route,
		path []string,
		value any,
	) ([]resource.ID, resource.ID) {
		GinkgoHelper()
		l := link.Link{Name: "Core A", Route: route}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			l.Secret = s.createSecret(ctx, tx)
			return s.link.NewWriter(tx).Create(ctx, &l)
		})).To(Succeed())
		id := link.ResourceID(l.Key)
		return secrettestutil.Redirected(
			ctx, db, s.link.Destination(), id,
			func(tx gorp.Tx) error {
				return s.link.NewWriter(tx).Apply(ctx, l.Key, link.NewSetAction(
					link.SetPayload{Path: path, Value: value},
				))
			},
		), id
	}

	DescribeTable("Should redirect the API key with a change to",
		func(
			ctx SpecContext, route func() link.Route, path []string, value func() any,
		) {
			got, id := redirected(ctx, route(), path, value())
			Expect(got).To(ConsistOf(id))
		},
		Entry("the address", dial, []string{"route", "address"}, func() any {
			return map[string]any{"host": "other.example.com"}
		}),
		Entry("the certificate checks", dial, []string{"route", "transport"},
			func() any {
				return map[string]any{
					"type":         "tls",
					"server_trust": map[string]any{"type": "validation_disabled"},
				}
			}),
		Entry("the Core that opens the link", dial, []string{"route"}, func() any {
			return map[string]any{"type": "answer", "user": first.String()}
		}),
		Entry("the user that opens the link", answer, []string{"route", "user"},
			func() any { return other.String() }),
	)

	DescribeTable("Should not redirect the API key with a change to",
		func(ctx SpecContext, path []string, value func() any) {
			got, _ := redirected(ctx, dial(), path, value())
			Expect(got).To(BeEmpty())
		},
		Entry("the name", []string{"name"}, func() any { return "Core C" }),
		Entry("the handle", []string{"handle"}, func() any { return "core_c" }),
		Entry("the backups", []string{"backups"}, func() any {
			return map[string]any{"interval": telem.Hour, "keep": 1}
		}),
		Entry("the user that the other Core calls as", []string{"route", "user"},
			func() any { return other.String() }),
	)
})
