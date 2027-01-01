// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the frozen version 0 format of a label. Migrations read it to
// upgrade stored labels to version 1.
package v0

import "github.com/synnaxlabs/gorp/migrate"

// Migration re-encodes stored entries from MessagePack to Orc.
var Migration = migrate.Codec[Key, Label]("msgpack_to_orc")

// NormalizeKeys re-keys Label rows stored under the pre-v0.54 key format.
var NormalizeKeys = migrate.NormalizeKeys[Key, Label]("Label")
