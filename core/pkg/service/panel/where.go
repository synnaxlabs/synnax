// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package panel

// MatchOwned returns a filter for the drafts when owned is true, and for the shared
// panels when owned is false.
func MatchOwned(owned bool) Filter { return MatchHasOwner(owned) }
