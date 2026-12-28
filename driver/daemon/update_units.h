// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <string>

/// @brief the systemd units of the job with which root replaces the binary of a Driver
/// that asks for it.
namespace driver::daemon {
const std::string
    UPDATE_PATH_UNIT_PATH = "/etc/systemd/system/synnax-driver-update.path";
const std::string
    UPDATE_SERVICE_UNIT_PATH = "/etc/systemd/system/synnax-driver-update.service";

/// @brief the runtime directory of the Driver service. systemd deletes it when the
/// service stops, so a request to the job never outlives the Driver that wrote it.
const std::string RUNTIME_DIR = "/run/synnax-driver";
/// @brief the runtime directory of the job, in which only root can write.
const std::string UPDATE_RUNTIME_DIR = "/run/synnax-driver-update";

const std::string UPDATE_PATH_UNIT = R"([Unit]
Description=Synnax Driver update request

[Path]
PathExists=/run/synnax-driver/update

[Install]
WantedBy=multi-user.target
)";

const std::string UPDATE_SERVICE_UNIT = R"([Unit]
Description=Synnax Driver update

[Service]
Type=oneshot
ExecStart=/var/lib/synnax-driver/bin/synnax-driver internal-update
TimeoutStartSec=60
RuntimeDirectory=synnax-driver-update
RuntimeDirectoryPreserve=yes

# The job only reads a release file, and replaces the binary.
ProtectSystem=strict
ReadWritePaths=/var/lib/synnax-driver/bin -/run/synnax-driver
CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE CAP_FOWNER
NoNewPrivileges=true
PrivateDevices=true
PrivateNetwork=true
PrivateTmp=true
ProtectControlGroups=true
ProtectHome=true
ProtectKernelModules=true
ProtectKernelTunables=true
RestrictNamespaces=true
RestrictSUIDSGID=true
)";
}
