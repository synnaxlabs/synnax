// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the frozen version 0 format of a stored schematic, which keeps its
// body as an untyped blob. Migrations read it to re-key stored schematics and re-encode
// them from MessagePack to Orc.
package v0

import "github.com/synnaxlabs/gorp/migrate"

// Migration re-encodes stored schematics from MessagePack to Orc.
var Migration = migrate.Codec[Key, Schematic]("msgpack_to_orc")

// NormalizeKeys re-keys Schematic rows stored under the pre-v0.54 key format.
var NormalizeKeys = migrate.NormalizeKeys[Key, Schematic]("Schematic")
