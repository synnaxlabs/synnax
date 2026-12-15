// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pebblekv

import "regexp"

// fileName matches each name that Pebble v1 or v2 gives to a file of a database.
var fileName = regexp.MustCompile(
	`^(?:CURRENT|LOCK|(?:MANIFEST|OPTIONS)-\d+|marker\.[^.]+\.\d+\..+` +
		`|\d+\.(?:sst|blob)|\d+(?:-\d+)?\.log|(?:CURRENT|temporary)\.\d+\.dbtmp)$`,
)

// IsFile reports whether Pebble gives name to a file in the directory of a database.
// The directory can hold other files, for example when it is the top of a disk.
func IsFile(name string) bool { return fileName.MatchString(name) }
