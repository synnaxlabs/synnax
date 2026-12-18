// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package password

// Handle sets the username of the password. It returns a validation error that names
// the rule a changed username breaks.
func (s SetUsernamePayload) Handle(p Password) (Password, error) {
	if s.Username == p.Username {
		return p, nil
	}
	username, err := enforceUsername(s.Username)
	if err != nil {
		return Password{}, err
	}
	p.Username = username
	return p, nil
}
