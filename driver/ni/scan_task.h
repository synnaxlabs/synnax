// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <memory>
#include <string>
#include <unordered_set>
#include <utility>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/task/task.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/lib/lazy.h"
#include "x/cpp/telem/series.h"

#include "driver/common/scan_task.h"
#include "driver/ni/daqmx/sugared.h"
#include "driver/ni/ni.h"
#include "driver/ni/resources.h"
#include "driver/ni/syscfg/nisyscfg.h"
#include "driver/ni/syscfg/sugared.h"

namespace driver::ni {
/// @brief configuration for opening a scan task.
struct ScanTaskConfig : common::ScanTaskConfig {
    explicit ScanTaskConfig(x::json::Parser &cfg): common::ScanTaskConfig(cfg) {}
};

/// @brief finds NI hardware and keeps the NI chassis and devices of the rack in step
/// with it.
class Scanner final : public common::Scanner {
    const ScanTaskConfig cfg;
    const synnax::task::Task task;
    /// @brief loads the NI System Configuration library.
    std::shared_ptr<x::lib::Lazy<syscfg::SugaredAPI>> lib;
    /// @brief the NI System Configuration library, set by the first open.
    std::shared_ptr<syscfg::SugaredAPI> syscfg;
    /// @brief loads the NI-DAQmx library, which reads the hardware of each device.
    std::shared_ptr<x::lib::Lazy<daqmx::SugaredAPI>> dmx;
    NISysCfgSessionHandle session = nullptr;
    /// @brief the filter that selects the NI devices to find. Null while closed.
    NISysCfgFilterHandle filter = nullptr;
    /// @brief the comma-separated System Configuration experts that each search asks,
    /// set when the session opens.
    std::string experts;
    /// @brief the chassis and devices of the rack.
    std::unique_ptr<Resources> resources;
    /// @brief keys of devices already logged as ignored by the model filter.
    std::unordered_set<std::string> ignored_keys;
    /// @brief keys of devices whose last hardware read failed or was incomplete, so the
    /// warning logs once per run of failures.
    std::unordered_set<std::string> unread_keys;
    /// @brief keys of devices whose last alias read was empty, so the warning logs once
    /// until the alias reads again.
    std::unordered_set<std::string> unaliased_keys;

    /// @brief parses the device located at the specified resource handle.
    /// @returns the parsed device and x::errors::NIL error if successful.
    /// @returns SKIP_DEVICE_ERR if the device should be skipped, with the parsed device
    /// when its model matches an ignored pattern and an empty device otherwise.
    std::pair<Device, x::errors::Error> parse_device(NISysCfgResourceHandle resource);

    /// @brief returns the NI hardware that the System Configuration library finds.
    std::pair<std::vector<Device>, x::errors::Error>
    find(const common::ScannerContext &ctx);

    /// @brief reads the hardware of the device unless its stored record holds complete
    /// hardware. A failed read leaves the hardware absent, and an incomplete read keeps
    /// what it read. The next scan reads both again.
    void read_hardware(daqmx::SugaredAPI &dmx, Device &dev);

    /// @brief loads the library, then opens the session and the device filter.
    x::errors::Error open();

    /// @brief closes the filter and the session that are open.
    x::errors::Error close();

    [[nodiscard]] common::ScannerConfig config() const override {
        return common::ScannerConfig{
            .log_prefix = SCAN_LOG_PREFIX,
            .signals = Resources::SIGNALS,
        };
    }

public:
    Scanner(
        std::shared_ptr<x::lib::Lazy<syscfg::SugaredAPI>> lib,
        std::shared_ptr<x::lib::Lazy<daqmx::SugaredAPI>> dmx,
        ScanTaskConfig cfg,
        synnax::task::Task task,
        std::unique_ptr<Resources> resources
    );

    /// @brief loads the stored devices of the rack, so that the first scan reads only
    /// the hardware that the Core lacks.
    x::errors::Error start() override { return this->resources->load(); }

    /// @brief finds the NI hardware and saves it as the chassis and devices of the
    /// rack.
    /// @returns PARTIAL_SCAN_ERROR, after it saves the devices, when the NI-DAQmx
    /// library does not load. Read and write tasks cannot start without it.
    x::errors::Error scan(const common::ScannerContext &ctx) override;

    void on_signal(
        const synnax::channel::Channel &ch,
        const x::telem::Series &series
    ) override {
        this->resources->on_signal(ch, series);
    }

    x::errors::Error stop() override;
};
}
