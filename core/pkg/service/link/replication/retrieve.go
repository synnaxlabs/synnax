// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package replication

import "github.com/synnaxlabs/gorp"

// MatchEverything returns a filter for rules that copy everything when everything is
// true, and for the others when it is false.
func MatchEverything(everything bool) Filter {
	return Match(func(_ gorp.Context, _ Retrieve, r *Rule) (bool, error) {
		return r.Everything == everything, nil
	})
}
