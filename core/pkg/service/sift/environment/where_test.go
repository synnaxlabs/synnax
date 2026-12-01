// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package environment_test

import (
	"encoding/json/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/vectors"
	"github.com/synnaxlabs/x/filter"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Where", Ordered, func() {
	var (
		v       vectors.Vectors[environment.Environment, environment.Where]
		whereDB *gorp.DB
		svc     *environment.Service
	)
	v = MustSucceed(
		vectors.Read[environment.Environment, environment.Where]("sift_environments"),
	)
	aliases := lo.MapEntries(v.Records, func(
		alias string,
		d environment.Environment,
	) (environment.Key, string) {
		return d.Key, alias
	})

	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		whereDB = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(whereDB.Run)
		MustOpen(group.OpenService(
			ctx,
			group.ServiceConfig{DB: whereDB, NameRules: channeltestutil.NameRules()},
		))
		MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: whereDB}))
		stat := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: whereDB}))
		roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: whereDB}))
		racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
			DB:      whereDB,
			HostKey: 1,
			Status:  stat,
			DriverRole: MustSucceed(
				racktestutil.CreateDriverRole(ctx, whereDB, roleSvc),
			),
		}))
		var secrets *secret.Service
		svc, secrets, _ = openService(ctx, whereDB, stat, racks, nil)
		apiKey := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "Sift API key"},
		}}
		Expect(whereDB.WithTx(ctx, func(tx gorp.Tx) error {
			return secrets.NewWriter(tx).Create(ctx, &apiKey, []byte("key"))
		})).To(Succeed())
		rackKeys := lo.Uniq(lo.MapToSlice(v.Records, func(
			_ string,
			d environment.Environment,
		) rack.Key {
			return d.Rack
		}))
		for _, k := range rackKeys {
			r := rack.Rack{Key: k, Name: "Rack"}
			Expect(whereDB.WithTx(ctx, func(tx gorp.Tx) error {
				return racks.NewWriter(tx).Create(ctx, &r)
			})).To(Succeed())
		}
		for _, d := range v.Records {
			d.APIKey = apiKey.Base().Key
			Expect(whereDB.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.NewCreate[environment.Key, environment.Environment]().
					Entry(&d).
					Exec(ctx, tx)
			})).To(Succeed())
		}
	})

	DescribeTable(
		"Should match the case",
		func(ctx SpecContext, c vectors.Case[environment.Where]) {
			f := MustSucceed(environment.MatchWhere(c.Where))
			var res []environment.Environment
			Expect(svc.NewRetrieve().
				SkipMissingKeys().
				Where(f).
				Entries(&res).
				Exec(ctx, whereDB)).To(Succeed())
			Expect(lo.Map(res, func(d environment.Environment, _ int) string {
				return aliases[d.Key]
			})).To(ConsistOf(c.Expected))
		},
		lo.Map(v.Cases, func(c vectors.Case[environment.Where], _ int) TableEntry {
			return Entry(c.Name, c)
		}),
	)

	It("Should return a path error for an invalid regex", func() {
		var w environment.Where
		Expect(json.Unmarshal(
			[]byte(`{"or":[{"key":{"in":[]}},{"name":{"regex":"(a"}}]}`),
			&w,
		)).To(Succeed())
		Expect(environment.MatchWhere(w)).Error().To(SatisfyAll(
			BeAssignableToTypeOf(validate.PathError{}),
			MatchError(
				"or.1.name.regex: error parsing regexp: missing closing ): `(a`: "+
					"validation error",
			),
		))
	})

	It("Should reject a line that sets no operator", func() {
		Expect(environment.MatchWhere(environment.Where{Name: &filter.String{}})).
			Error().To(SatisfyAll(
			BeAssignableToTypeOf(validate.PathError{}),
			MatchError(filter.ErrNoOperator),
		))
	})
})
