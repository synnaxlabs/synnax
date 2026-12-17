// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v2_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	v2 "github.com/synnaxlabs/synnax/pkg/service/status/versions/v2"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("TaskRackMigration", func() {
	It("Should remove a rack of 0 from each task status", func(ctx SpecContext) {
		db := DeferClose(gorp.Wrap(memkv.New()))
		taskID := resource.ID{Type: resource.TypeTask, Key: "1"}
		rackID := resource.ID{Type: resource.TypeRack, Key: "1"}
		Expect(gorp.WrapWriter[string, *v2.Status[json.RawMessage]](db).Set(
			ctx,
			&v2.Status[json.RawMessage]{
				Key:     "draft",
				Owner:   &taskID,
				Details: json.RawMessage(`{"rack":0,"running":false}`),
			},
			&v2.Status[json.RawMessage]{
				Key:     "deployed",
				Owner:   &taskID,
				Details: json.RawMessage(`{"rack":7,"running":true}`),
			},
			&v2.Status[json.RawMessage]{
				Key:     "other",
				Owner:   &rackID,
				Details: json.RawMessage(`{"rack":0}`),
			},
			&v2.Status[json.RawMessage]{
				Key:     "text-rack",
				Owner:   &taskID,
				Details: json.RawMessage(`{"rack":"main"}`),
			},
			&v2.Status[json.RawMessage]{
				Key:     "no-rack",
				Owner:   &taskID,
				Details: json.RawMessage(`{"running":true}`),
			},
			&v2.Status[json.RawMessage]{Key: "no-details", Owner: &taskID},
		)).To(Succeed())
		Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
			Instrumentation: alamos.New("test"),
			DB:              db,
			Namespace:       "Status",
			Migrations:      []gorp.Migration{v2.TaskRackMigration},
		})).To(Succeed())
		var statuses []v2.Status[json.RawMessage]
		Expect(
			gorp.BindValues(gorp.NewRetrieve[string, *v2.Status[json.RawMessage]](), &statuses).
				Exec(ctx, db),
		).To(Succeed())
		details := make(map[string]string, len(statuses))
		for _, s := range statuses {
			details[s.Key] = string(s.Details)
		}
		Expect(details["draft"]).To(MatchJSON(`{"running":false}`))
		Expect(details["deployed"]).To(MatchJSON(`{"rack":7,"running":true}`))
		Expect(details["other"]).To(MatchJSON(`{"rack":0}`))
		Expect(details["text-rack"]).To(MatchJSON(`{"rack":"main"}`))
		Expect(details["no-rack"]).To(MatchJSON(`{"running":true}`))
		Expect(details).To(HaveKey("no-details"))
	})
})
