// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

// MatchGrouped returns a filter for channels in a group when grouped is true, and for
// channels in no group when grouped is false.
func MatchGrouped(grouped bool) Filter { return MatchHasGroup(grouped) }

// MatchGlobal returns a filter for channels in no project when global is true, and for
// channels in a project when global is false.
func MatchGlobal(global bool) Filter { return MatchHasProject(!global) }
