// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/cesium"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/testutil"
)

// segFiles returns the names of the segment files in the directory of key.
func segFiles(disk xfs.FS, key cesium.ChannelKey) []string {
	GinkgoHelper()
	var names []string
	for _, info := range MustSucceed(disk.List(strconv.Itoa(int(key)))) {
		if strings.HasSuffix(info.Name(), ".seg") {
			names = append(names, info.Name())
		}
	}
	return names
}
