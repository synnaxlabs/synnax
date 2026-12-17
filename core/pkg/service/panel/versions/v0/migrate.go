// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the frozen version 0 format of a panel. Migrations read it to
// upgrade stored panels to version 1 and to convert the layouts of older projects into
// panels.
package v0

import "github.com/synnaxlabs/gorp/migrate"

// Migration re-encodes stored panels from MessagePack to Orc.
var Migration = migrate.Codec[Key, Panel]("msgpack_to_orc")
