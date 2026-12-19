// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package versions holds the migration chain of stored range metadata pairs.
package versions

import (
	"github.com/synnaxlabs/gorp/migrate"
	v0 "github.com/synnaxlabs/synnax/pkg/service/ranger/metadata/versions/v0"
)

// Migrations is the ordered migration chain for stored entries. Releases up to v0.62
// stored the table under the type name KVPair.
var Migrations = migrate.Rename(
	"v63_rename_kv_pair_table",
	"KVPair",
	v0.Pair{}.CustomTypeName(),
	v0.NormalizeKeys,
	v0.Migration,
	v0.RecoverKVPairKeys,
)
