// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

//go:build linux

package start

// ServiceConfigPath is the config file that synnax service install writes on Linux,
// where systemd runs synnax start with it.
const ServiceConfigPath = "/etc/synnax/config.yaml"

const defaultServiceConfigPath = ServiceConfigPath
