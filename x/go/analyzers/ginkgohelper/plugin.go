// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ginkgohelper

import (
	"github.com/golangci/plugin-module-register/register"
	"github.com/synnaxlabs/x/analyzers/common"
)

func init() { common.Register("ginkgohelper", register.LoadModeTypesInfo, Analyzer) }
