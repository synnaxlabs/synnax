// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package replication

import "github.com/synnaxlabs/synnax/pkg/service/actions"

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// rule.
func (CreatePayload) Handle(Rule) (Rule, error) {
	return Rule{}, actions.CoreOnlyError("a replication rule create")
}
