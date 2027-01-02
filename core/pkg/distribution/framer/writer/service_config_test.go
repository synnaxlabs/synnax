// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/x/confluence"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ServiceConfig", func() {
	DescribeTable(
		"Should refuse a config that lacks a dependency",
		func(ctx SpecContext, drop func(*writer.ServiceConfig), field string) {
			db := MustOpenContext(cesium.Open(ctx, "db", cesium.WithFS(xfs.NewMem())))
			cfg := writer.ServiceConfig{
				TS:           db,
				Resolver:     &testDB{DB: db},
				Writes:       confluence.NewStream[relay.Response](1),
				RelayStopped: make(chan struct{}),
				Clock:        timetestutil.NewClock(time.Unix(0, 0)),
				DiskFull:     func() bool { return false },
			}
			Expect(cfg.Validate()).To(Succeed())
			drop(&cfg)
			Expect(cfg.Validate()).To(And(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(field+": must be non-nil")),
			))
		},
		Entry("writes", func(c *writer.ServiceConfig) { c.Writes = nil }, "writes"),
		Entry(
			"relay stopped",
			func(c *writer.ServiceConfig) { c.RelayStopped = nil },
			"relay_stopped",
		),
		Entry(
			"resolver",
			func(c *writer.ServiceConfig) { c.Resolver = nil },
			"resolver",
		),
		Entry("clock", func(c *writer.ServiceConfig) { c.Clock = nil }, "clock"),
		Entry(
			"disk full",
			func(c *writer.ServiceConfig) { c.DiskFull = nil },
			"disk_full",
		),
	)
})
