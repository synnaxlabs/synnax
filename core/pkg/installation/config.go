// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package installation

import (
	"strings"

	"go.yaml.in/yaml/v3"
)

// ConsoleUpdatesKey is the key in the config file of a Core that lets an administrator
// update the Core from the Console.
const ConsoleUpdatesKey = "console-updates"

// ConsoleUpdates reports whether the config file at path lets an administrator update
// the Core from the Console. A file that it cannot read counts as off, and so does a
// value that is not a boolean.
func ConsoleUpdates(path string) bool {
	data, err := readFile(path)
	var config map[string]any
	if err != nil || yaml.Unmarshal(data, &config) != nil {
		return false
	}
	found := false
	for key, value := range config {
		// The Core ignores the case of a key.
		if !strings.EqualFold(key, ConsoleUpdatesKey) {
			continue
		}
		if on, ok := value.(bool); !ok || !on {
			return false
		}
		found = true
	}
	return found
}
