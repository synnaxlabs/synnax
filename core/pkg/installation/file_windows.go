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
	"github.com/synnaxlabs/x/errors"
	"golang.org/x/sys/windows"
)

// isBeingReplaced reports whether err is the error of a read that meets a write.
// Windows lets no program open a file while a rename replaces it, for some
// milliseconds.
func isBeingReplaced(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
