// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
)

var _ = Describe("Retrieve", func() {
	var (
		db      *gorp.DB
		svc     *link.Service
		breaker link.Link
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		db = env.DB
		s := openServices(ctx, db, env.Status, env.Rack, nil, nil)
		svc = s.link
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			apiKey := s.createSecret(ctx, tx)
			for _, name := range []string{"Valve", "amber", "Breaker"} {
				key := uuid.New()
				createUser(ctx, tx, key)
				l := link.Link{
					Name:   name,
					Route:  link.Route{Variant: link.AnswerRoute{User: key}},
					Secret: apiKey,
				}
				if err := svc.NewWriter(tx).Create(ctx, &l); err != nil {
					return err
				}
				if name == "Breaker" {
					breaker = l
				}
			}
			return nil
		})).To(Succeed())
	})

	svctestutil.DescribeNameOrder(
		"links",
		link.OrderByName,
		func(dir gorp.Direction) link.Order {
			return link.OrderByNameAfter(dir, breaker.Name, breaker.Key)
		},
		func(ctx SpecContext, o link.Order) []string {
			var res []link.Link
			Expect(svc.NewRetrieve().OrderBy(o).Entries(&res).Exec(ctx, db)).
				To(Succeed())
			return lo.Map(res, func(l link.Link, _ int) string { return l.Name })
		},
	)
})
