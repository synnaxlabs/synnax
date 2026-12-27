// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package link

import (
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/user"
)

// MatchUsers returns a filter for the links that any of the users opens.
func MatchUsers(users ...user.Key) Filter {
	return func(r Retrieve) gorp.Filter[Key, *Link] {
		return r.indexes.routeUser.Filter(users...)
	}
}
