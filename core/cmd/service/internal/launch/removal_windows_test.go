// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build windows

package launch_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/synnaxlabs/x/io/fs/testutil"
)

// blockRemoval makes each removal of the file at path fail until the spec ends.
func blockRemoval(path string) {
	GinkgoHelper()
	Hold(path)
}
