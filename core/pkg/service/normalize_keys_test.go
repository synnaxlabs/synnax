// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package service_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/parser"
	"github.com/synnaxlabs/gorp"
	policyversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions"
	roleversions "github.com/synnaxlabs/synnax/pkg/service/access/rbac/role/versions"
	arcversions "github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	authversions "github.com/synnaxlabs/synnax/pkg/service/auth/versions"
	channelversions "github.com/synnaxlabs/synnax/pkg/service/channel/versions"
	groupversions "github.com/synnaxlabs/synnax/pkg/service/group/versions"
	labelversions "github.com/synnaxlabs/synnax/pkg/service/label/versions"
	deviceversions "github.com/synnaxlabs/synnax/pkg/service/legacy/device/versions"
	lineplotversions "github.com/synnaxlabs/synnax/pkg/service/lineplot/versions"
	logversions "github.com/synnaxlabs/synnax/pkg/service/log/versions"
	ontologyv0 "github.com/synnaxlabs/synnax/pkg/service/ontology/versions/v0"
	projectversions "github.com/synnaxlabs/synnax/pkg/service/project/versions"
	rackversions "github.com/synnaxlabs/synnax/pkg/service/rack/versions"
	metadataversions "github.com/synnaxlabs/synnax/pkg/service/ranger/metadata/versions"
	rangerversions "github.com/synnaxlabs/synnax/pkg/service/ranger/versions"
	symbolversions "github.com/synnaxlabs/synnax/pkg/service/schematic/symbol/versions"
	schematicversions "github.com/synnaxlabs/synnax/pkg/service/schematic/versions"
	statusversions "github.com/synnaxlabs/synnax/pkg/service/status/versions"
	tableversions "github.com/synnaxlabs/synnax/pkg/service/table/versions"
	taskversions "github.com/synnaxlabs/synnax/pkg/service/task/versions"
	userversions "github.com/synnaxlabs/synnax/pkg/service/user/versions"
	viewversions "github.com/synnaxlabs/synnax/pkg/service/view/versions"
)

// Every table first stored by v0.53 or earlier holds rows under the old key prefix, and
// only the first migration in its chain moves them. Dropping that step orphans the rows
// with no other spec failing.
var _ = DescribeTable("Pre-v0.54 key normalization",
	func(chain []gorp.Migration) {
		Expect(chain).ToNot(BeEmpty())
		Expect(chain[0].Key()).To(Equal("normalize_keys"))
	},
	Entry("arc", arcversions.NewMigrations(uuid.Nil(), parser.Config{})),
	Entry("auth", authversions.Migrations),
	Entry("channel", channelversions.NewMigrations(1, parser.Config{})),
	Entry("device", deviceversions.NewMigrations(deviceversions.MigrationsConfig{})),
	Entry("group", groupversions.Migrations),
	Entry("label", labelversions.Migrations),
	Entry("lineplot", lineplotversions.Migrations),
	Entry("log", logversions.Migrations),
	Entry("policy", policyversions.Migrations),
	Entry("project", projectversions.Migrations),
	Entry("rack", rackversions.NewMigrations(rackversions.MigrationsConfig{})),
	Entry("ranger", rangerversions.NewMigrations(rangerversions.MigrationsConfig{})),
	// The table rename moves only rows in the current key format, so it runs first.
	Entry("range metadata", metadataversions.Migrations[1:]),
	Entry("relationship", ontologyv0.RelationshipMigrations),
	Entry("resource", ontologyv0.ResourceMigrations),
	Entry("role", roleversions.Migrations),
	Entry(
		"schematic",
		schematicversions.NewMigrations(schematicversions.MigrationsConfig{}),
	),
	Entry("status", statusversions.Migrations),
	Entry("symbol", symbolversions.NewMigrations(symbolversions.MigrationsConfig{})),
	Entry("table", tableversions.Migrations),
	Entry("task", taskversions.NewMigrations(taskversions.MigrationsConfig{})),
	Entry("user", userversions.Migrations),
	Entry("view", viewversions.Migrations),
)
