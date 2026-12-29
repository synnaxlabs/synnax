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
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/vectors"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Where", Ordered, func() {
	var (
		v   = MustSucceed(vectors.Read[link.Link, link.Where]("links"))
		db  *gorp.DB
		svc *link.Service
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env := racktestutil.OpenServices(ctx)
		db = env.DB
		s := openServices(ctx, db, env.Status, env.Rack, nil)
		svc = s.link
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			apiKey := s.createSecret(ctx, tx)
			for _, l := range v.Records {
				l.Secret = apiKey
				switch r := l.Route.Variant.(type) {
				case link.AnswerRoute:
					createUser(ctx, tx, r.User)
				case link.DialRoute:
					createUser(ctx, tx, *r.User)
				}
				if err := svc.NewWriter(tx).Create(ctx, &l); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
	})

	vectors.DescribeCases(
		v,
		link.MatchWhere,
		func() link.Retrieve { return svc.NewRetrieve() },
		func() gorp.Snapshot { return db },
	)

	vectors.ItRejectsInvalidLines(link.MatchWhere, "name")
})
