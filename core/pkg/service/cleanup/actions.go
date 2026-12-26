// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cleanup

import (
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/x/patch"
)

// Handle returns an error wrapping validate.ErrValidation, as only the Core creates a
// rule.
func (CreatePayload) Handle(Rule) (Rule, error) {
	return Rule{}, actions.CoreOnlyError("a cleanup rule create")
}

// Handle returns an error wrapping validate.ErrValidation, as only the Core moves the
// start of a rule.
func (StartsChangedPayload) Handle(Rule) (Rule, error) {
	return Rule{}, actions.CoreOnlyError("a start change")
}

// Handle applies the set to the rule.
func (p SetPayload) Handle(r Rule) (Rule, error) {
	return patch.Apply(r, patch.Set(p))
}

// Handle applies the remove to the rule.
func (p RemovePayload) Handle(r Rule) (Rule, error) {
	return patch.Apply(r, patch.Remove(p))
}

// Handle applies the insert to the rule.
func (p InsertPayload) Handle(r Rule) (Rule, error) {
	return patch.Apply(r, patch.Insert(p))
}

// Handle applies the move to the rule.
func (p MovePayload) Handle(r Rule) (Rule, error) {
	return patch.Apply(r, patch.Move(p))
}
