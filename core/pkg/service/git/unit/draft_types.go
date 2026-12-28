// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package unit

import (
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
)

// Oracle generates this file once the schema has the types. It stands in for it here.

type ChangeKind string

const (
	ChangeKindAdded   ChangeKind = "added"
	ChangeKindChanged ChangeKind = "changed"
	ChangeKindRemoved ChangeKind = "removed"
)

type FileChange struct {
	Path     string        `json:"path" msgpack:"path"`
	Kind     ChangeKind    `json:"kind" msgpack:"kind"`
	Records  []resource.ID `json:"records" msgpack:"records"`
	Conflict bool          `json:"conflict" msgpack:"conflict"`
}

type Changes struct {
	Project *project.Key `json:"project,omitzero" msgpack:"project,omitempty"`
	Files   []FileChange `json:"files" msgpack:"files"`
}
