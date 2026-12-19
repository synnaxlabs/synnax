// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build unix && !linux

package service

import "syscall"

// aclShared reports no ACL, since only Linux gives the ACL of a directory as an
// extended attribute. Mode bits alone then decide who can change a directory.
func aclShared(string, *syscall.Stat_t) (shared, ok bool, err error) {
	return false, false, nil
}
