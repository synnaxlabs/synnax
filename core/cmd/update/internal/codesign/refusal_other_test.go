// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !darwin && !windows

package codesign_test

import . "github.com/onsi/gomega"

const noCheck = "only a Core for Windows or macOS has a code signature"

var refuseUnsigned, refuseText = MatchError(noCheck), MatchError(noCheck)
