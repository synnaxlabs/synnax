// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fs

import (
	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/windows"
)

// IsInUse reports whether err comes from an open of a file that another program does
// not share. Windows shares no file or folder while a rename moves or replaces it, for
// some milliseconds. It is always false on other systems.
func IsInUse(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
