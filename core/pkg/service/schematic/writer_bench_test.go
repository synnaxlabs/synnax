// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package schematic_test

import (
	"encoding/json/v2"
	"fmt"
	"strings"
	"testing"

	"github.com/synnaxlabs/gorp"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/color"
	"github.com/synnaxlabs/synnax/pkg/service/enumeration"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/schematic"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io"
	"github.com/synnaxlabs/x/spatial"
	"github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// benchDocument returns the JSON of a schematic of count symbols, each with a pipe to
// the next one.
func benchDocument(count int) string {
	nodes, edges := make([]string, count), make([]string, count-1)
	for i := range nodes {
		config := `{"variant":"symbol","spec":{"type":"builtin","name":"valve"}}`
		if i%4 == 0 {
			config = `{"variant":"tank","label":{"text":"Tank"}}`
		}
		nodes[i] = fmt.Sprintf(`{"key":"n%d","config":%s}`, i, config)
	}
	for i := range edges {
		edges[i] = fmt.Sprintf(
			`{"key":"e%d","source":{"node":"n%d","param":"right"},`+
				`"target":{"node":"n%d","param":"left"},"config":{"variant":"pipe"}}`,
			i, i, i+1,
		)
	}
	return fmt.Sprintf(
		`{"name":"bench","nodes":[%s],"edges":[%s]}`,
		strings.Join(nodes, ","), strings.Join(edges, ","),
	)
}

// openBench opens a schematic service on an in-memory database that holds one project.
func openBench(b *testing.B) (*gorp.DB, *schematic.Service, project.Key) {
	b.Helper()
	ctx := b.Context()
	db := gorp.Wrap(memkv.New())
	stop := testutil.GoRun(ctx, db.Run)
	closer := io.MultiCloser{}
	b.Cleanup(func() {
		if err := errors.Join(closer.Close(), stop(), db.Close()); err != nil {
			b.Error(err)
		}
	})
	open := func(c interface{ Close() error }, err error) {
		if err != nil {
			b.Fatal(err)
		}
		closer = append(closer, c)
	}
	groupSvc, err := group.OpenService(ctx, group.ServiceConfig{
		DB:        db,
		NameRules: channeltestutil.NameRules(),
	})
	open(groupSvc, err)
	enumSvc, err := enumeration.OpenService(ctx, enumeration.ServiceConfig{DB: db})
	open(enumSvc, err)
	open(color.OpenService(ctx, color.ServiceConfig{DB: db, Group: groupSvc}))
	projectSvc, err := project.OpenService(ctx, project.ServiceConfig{DB: db})
	open(projectSvc, err)
	svc, err := schematic.OpenService(ctx, schematic.ServiceConfig{
		DB:          db,
		Group:       groupSvc,
		ImEx:        imex.NewService(),
		Enumeration: enumSvc,
	})
	open(svc, err)
	proj := project.Project{Name: "bench"}
	if err = db.WithTx(ctx, func(tx gorp.Tx) error {
		return projectSvc.NewWriter(tx).Create(ctx, &proj)
	}); err != nil {
		b.Fatal(err)
	}
	return db, svc, proj.Key
}

// BenchmarkApplyPosition measures one frame of a drag: a transaction that moves one
// symbol of a schematic.
func BenchmarkApplyPosition(b *testing.B) {
	ctx := b.Context()
	db, svc, proj := openBench(b)
	for _, count := range []int{100, 1000, 5000} {
		b.Run(fmt.Sprintf("symbols=%d", count), func(b *testing.B) {
			var s schematic.Schematic
			if err := json.Unmarshal([]byte(benchDocument(count)), &s); err != nil {
				b.Fatal(err)
			}
			s.Project = &proj
			if err := db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Create(ctx, &s)
			}); err != nil {
				b.Fatal(err)
			}
			key := s.Nodes[count/2].Key
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				if err := db.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := svc.NewWriter(tx).Apply(ctx, s.Key,
						schematic.NewSetNodePositionAction(
							schematic.SetNodePositionPayload{
								Key:      key,
								Position: spatial.XY{X: float64(i)},
							},
						),
					)
					return err
				}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
