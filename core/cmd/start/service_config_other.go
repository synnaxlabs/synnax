// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build !linux

package start

// defaultServiceConfigPath is empty, because only the Linux service runs synnax start.
// The Windows service passes its own config file to GetCoreConfigFromViper.
const defaultServiceConfigPath = ""
