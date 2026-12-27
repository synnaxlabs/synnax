// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rack_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	apirack "github.com/synnaxlabs/synnax/pkg/api/rack"
	. "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/installation"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Log", func() {
	var (
		r       rack.Rack
		entries = []installation.LogEntry{{
			Time:    1,
			Level:   installation.LogLevelWarn,
			Logger:  "task",
			Message: "slow read",
		}}
	)
	BeforeEach(func(ctx SpecContext) {
		r = rack.Rack{Name: "Logged"}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.Rack.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
	})

	Describe("WriteLog", func() {
		It("Should add the entries to the log of the calling rack", func(
			ctx SpecContext,
		) {
			MustSucceed(writeLog(
				SubjectCtx(ctx, r.ResourceID()),
				apirack.WriteLogRequest{Entries: entries},
			))
			Expect(svc.Rack.Log(r.Key)).To(Equal(entries))
		})

		It("Should refuse a user, also one who can update every rack", func(
			ctx SpecContext,
		) {
			u := CreateUser(ctx, db, svc)
			for _, action := range Writes() {
				grant(ctx, action, u.ResourceID(), r.ResourceID())
			}
			Expect(writeLog(
				AuthedCtx(ctx, u),
				apirack.WriteLogRequest{Entries: entries},
			)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring("only a rack can write its log")),
			))
			Expect(svc.Rack.Log(r.Key)).To(BeEmpty())
		})

		It("Should refuse an embedded rack", func(ctx SpecContext) {
			Expect(writeLog(
				SubjectCtx(ctx, svc.Rack.EmbeddedKey.ResourceID()),
				apirack.WriteLogRequest{Entries: entries},
			)).Error().To(MatchError(validate.ErrValidation))
			Expect(svc.Rack.Log(svc.Rack.EmbeddedKey)).To(BeEmpty())
		})

		It("Should refuse a rack that does not exist", func(ctx SpecContext) {
			Expect(writeLog(
				SubjectCtx(ctx, rack.Key(65000).ResourceID()),
				apirack.WriteLogRequest{Entries: entries},
			)).Error().To(MatchError(query.ErrNotFound))
		})
	})

	Describe("RetrieveLog", func() {
		BeforeEach(func() { svc.Rack.AppendLog(r.Key, entries...) })

		It("Should return the log to a user with update on the rack", func(
			ctx SpecContext,
		) {
			u := CreateUser(ctx, db, svc)
			grant(ctx, access.ActionUpdate, u.ResourceID(), r.ResourceID())
			Expect(retrieveLog(
				AuthedCtx(ctx, u),
				apirack.RetrieveLogRequest{Key: r.Key},
			)).To(Equal(apirack.RetrieveLogResponse{Entries: entries}))
		})

		It("Should refuse a user with only retrieve on the rack", func(
			ctx SpecContext,
		) {
			u := CreateUser(ctx, db, svc)
			grant(ctx, access.ActionRetrieve, u.ResourceID(), r.ResourceID())
			Expect(retrieveLog(
				AuthedCtx(ctx, u),
				apirack.RetrieveLogRequest{Key: r.Key},
			)).Error().To(Denied(u, access.ActionUpdate, r.ResourceID()))
		})

		It("Should return a not found error for a missing rack", func(
			ctx SpecContext,
		) {
			u := CreateUser(ctx, db, svc)
			missing := rack.Key(65000)
			grant(ctx, access.ActionUpdate, u.ResourceID(), missing.ResourceID())
			Expect(retrieveLog(
				AuthedCtx(ctx, u),
				apirack.RetrieveLogRequest{Key: missing},
			)).Error().To(MatchError(query.ErrNotFound))
		})

		It("Should name the log of the Core for the embedded rack", func(
			ctx SpecContext,
		) {
			u := CreateUser(ctx, db, svc)
			embedded := svc.Rack.EmbeddedKey
			grant(ctx, access.ActionUpdate, u.ResourceID(), embedded.ResourceID())
			Expect(retrieveLog(
				AuthedCtx(ctx, u),
				apirack.RetrieveLogRequest{Key: embedded},
			)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("log of its Core")),
			))
		})
	})
})
