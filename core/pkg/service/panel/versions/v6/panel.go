// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package v6

import (
	"github.com/synnaxlabs/synnax/pkg/service/imex"
)

// Version is the portable schema version of the Panel shape this package defines. It is
// hand-written, since Oracle refuses to mark a type that reaches an enum with a removed
// member, as an older file could hold that member. No file of a panel alone is older
// than the removal.
const Version imex.Version = 6
