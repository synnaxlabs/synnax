// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the frozen version 1 format of a policy. Its migrations re-encode
// stored policies from MessagePack to Orc, point workspace objects at projects, and
// name policies that have no name.
package v1

import (
	"context"

	"github.com/synnaxlabs/gorp/migrate"
	resource "github.com/synnaxlabs/synnax/pkg/service/resource/versions/v0"
)

// Migration re-encodes stored policies from MessagePack to Orc.
var Migration = migrate.Codec[Key, Policy]("msgpack_to_orc")

// WorkspaceObjectsMigration points the policy objects that name workspaces at projects.
// v0.57 turned every workspace into a project with the same key, but left policies
// naming the old type, so they matched nothing.
var WorkspaceObjectsMigration = migrate.NewEntry(
	"v59_workspace_policy_objects",
	func(_ context.Context, p Policy) (Policy, error) {
		for i, obj := range p.Objects {
			if obj.Type == "workspace" {
				p.Objects[i].Type = resource.TypeProject
			}
		}
		return p, nil
	},
)

// NameMigration names each stored policy that has an empty name "Policy <key>",
// where <key> is the first eight characters of its key.
var NameMigration = migrate.NewEntry(
	"v60_require_name",
	func(_ context.Context, p Policy) (Policy, error) {
		if p.Name == "" {
			p.Name = "Policy " + p.Key.String()[:8]
		}
		return p, nil
	},
)
