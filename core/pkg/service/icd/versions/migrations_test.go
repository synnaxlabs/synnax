// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	icdtestutil "github.com/synnaxlabs/synnax/pkg/service/icd/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/icd/versions"
	v0 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v0"
	v1 "github.com/synnaxlabs/synnax/pkg/service/icd/versions/v1"
	payload "github.com/synnaxlabs/x/payload/versions/v0"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("NewMigrations", func() {
	It("Should lift each stored ICD and give a field with enum values states of an "+
		"enumeration that Intern makes", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v0.Key, *v0.ICD]{DB: db}))
		old := v0.ICD{
			Key:  uuid.New(),
			Name: "Plant",
			Messages: []v0.Message{{
				Key:  uuid.New(),
				Name: "status",
				Payload: v0.Payload{Variant: v0.JSONPayload{Fields: []v0.JSONField{{
					Variant: v0.FloatJSONField{
						JSONBaseField: v0.JSONBaseField{
							BaseField: v0.BaseField{
								Key:   uuid.New(),
								Name:  "mode",
								Scale: 1,
							},
							Pointer: "/mode",
						},
						EnumValues: []payload.FloatEntry{
							{Label: "idle", Value: 1},
							{Label: "running", Value: 2},
						},
					},
				}}}},
			}},
		}
		Expect(gorp.NewCreate[v0.Key, *v0.ICD]().Entry(&old).Exec(ctx, db)).
			To(Succeed())
		enumerations := MustOpen(enumeration.OpenService(
			ctx,
			enumeration.ServiceConfig{DB: db},
		))
		MustOpen(gorp.OpenTable(ctx, gorp.TableConfig[v1.Key, *v1.ICD]{
			DB: db,
			Migrations: versions.NewMigrations(versions.MigrationsConfig{
				Intern: func(tx gorp.Tx) v1.Intern {
					return enumerations.NewWriter(tx).NewInterner().Intern
				},
			}),
		}))
		var ic v1.ICD
		Expect(gorp.BindValue(gorp.NewRetrieve[v1.Key, *v1.ICD]().
			Where(gorp.MatchKeys[v1.Key, *v1.ICD](old.Key)), &ic).
			Exec(ctx, db)).To(Succeed())
		p, ok := ic.Messages[0].Payload.Variant.(v1.JSONPayload)
		Expect(ok).To(BeTrue())
		icdtestutil.ExpectStates(
			ctx,
			db,
			enumerations,
			p.Fields[0],
			"Plant: mode",
			enumeration.Entry{Value: 1, Name: "idle"},
			enumeration.Entry{Value: 2, Name: "running"},
		)
	})
})
