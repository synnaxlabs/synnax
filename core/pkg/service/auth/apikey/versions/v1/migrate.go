// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v1 holds the version 1 format of an API key, which is the current format. Its
// migration upgrades version 0 keys, which never expire.
package v1

import (
	"context"
	"strings"

	"github.com/synnaxlabs/gorp/migrate"
	v0 "github.com/synnaxlabs/synnax/pkg/service/auth/apikey/versions/v0"
	telem "github.com/synnaxlabs/x/telem/versions/v0"
)

// unnamed is the name that Migration gives a v0 key with a blank name.
const unnamed = "Unnamed key"

// Migration lifts stored API keys from v0 to v1. A v0 key never expires, and an earlier
// release rotated no keys. The migration removes the whitespace at the ends of the
// name,
// and names a v0 key with a blank name "Unnamed key".
var Migration = migrate.NewEntry(
	"v63_api_key_expires",
	func(ctx context.Context, old v0.APIKey) (APIKey, error) {
		k, err := autoMigrateAPIKey(ctx, old)
		if err != nil {
			return APIKey{}, err
		}
		k.Expires = telem.TimeStampMax
		k.Rotated = old.Created
		if k.Name = strings.TrimSpace(k.Name); k.Name == "" {
			k.Name = unnamed
		}
		return k, nil
	},
)
