// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <functional>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <unordered_set>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/ni/chassis/types.gen.h"
#include "client/cpp/ni/device/types.gen.h"
#include "client/cpp/rack/key.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/series.h"

#include "driver/common/sync.h"
#include "driver/ni/names.h"

namespace driver::ni {
/// @brief NI hardware that a scan finds.
struct Device {
    /// @brief the serial number of the hardware, or its resource name when the hardware
    /// is simulated.
    std::string key;
    /// @brief the rack of the scan task that found the hardware.
    synnax::rack::Key rack = 0;
    /// @brief the name that a new resource gets.
    std::string name;
    /// @brief the NI MAX alias, such as cDAQ1Mod1, which NI-DAQmx calls take.
    std::string alias;
    /// @brief the product name, without the make.
    std::string model;
    /// @brief the NI MAX resource name, which survives renames.
    std::string resource_name;
    /// @brief whether the hardware is simulated.
    bool is_simulated = false;
    /// @brief whether the hardware is a chassis.
    bool is_chassis = false;
    /// @brief the link that the hardware connects to, as a module connects to the link
    /// of its chassis.
    std::string connects_to_link_name;
    /// @brief the link that a chassis provides to its modules.
    std::string provides_link_name;
    /// @brief the ports and capabilities of the hardware. Absent when the scan did not
    /// read them, which keeps the stored value.
    std::optional<synnax::ni::device::Hardware> hardware;
};

/// @brief returns the chassis among the scanned hardware.
std::vector<synnax::ni::chassis::Chassis>
found_chassis(const std::vector<Device> &scanned);

/// @brief returns the key that matches scanned hardware to its stored resource: the
/// serial number, or the resource name when the hardware has no serial number.
std::string match_key(const Device &scanned);

/// @brief returns the key of the chassis of a module.
/// @param module the match key of the module.
/// @param chassis the match key of the scanned chassis whose link the module connects
/// to.
/// @returns nothing when the module sits under its rack.
using ChassisKey = std::function<std::optional<
    synnax::ni::chassis::Key>(const std::string &module, const std::string &chassis)>;

/// @brief returns the modules and standalone devices among the scanned hardware.
std::vector<synnax::ni::device::Device>
found_devices(const std::vector<Device> &scanned, const ChassisKey &chassis_key);

/// @brief returns whether the Core refuses alias as the alias of a device. NI-DAQmx
/// reads a comma, a colon, or a slash in an alias as a separator.
bool refused_alias(const std::string &alias);

/// @brief keeps the NI chassis and devices of a rack in step with the hardware that a
/// scan finds. A scanned device whose alias the Core refuses is not created. A stored
/// one keeps its stored alias and gets a warning status that names the alias. Resources
/// is safe for concurrent use.
class Resources {
    common::Sync<synnax::ni::chassis::Chassis> chassis;
    common::Sync<synnax::ni::device::Device> devices;
    std::mutex mu;
    /// @brief the match keys of the devices whose refused alias has been logged, so
    /// the warning logs once each time a device gets such an alias. Requires mu.
    std::unordered_set<std::string> refused;

    /// @brief applies the rules for a refused alias to the found devices.
    void refuse_aliases(std::vector<synnax::ni::device::Device> &found);

public:
    Resources(
        std::unique_ptr<common::Store<synnax::ni::chassis::Chassis>> chassis,
        std::unique_ptr<common::Store<synnax::ni::device::Device>> devices,
        synnax::rack::Key rack
    );

    /// @brief the channels whose frames go to on_signal.
    static const std::vector<std::string> SIGNALS;

    /// @brief tracks the devices that the Core holds on the rack, so that
    /// stored_hardware sees them before the first sync.
    x::errors::Error load();

    /// @brief saves the scanned hardware: the chassis first, then the devices under
    /// them.
    /// @returns the error of the chassis sync, which skips the device sync, or the
    /// error of the device sync.
    x::errors::Error sync(const std::vector<Device> &scanned);

    /// @brief returns the stored hardware of the scanned device, if the Driver holds
    /// the device.
    [[nodiscard]] std::optional<synnax::ni::device::Hardware>
    stored_hardware(const Device &scanned);

    /// @brief tracks the chassis and devices that the series on ch sets or deletes.
    /// @throws std::invalid_argument when ch is not in SIGNALS.
    void on_signal(const synnax::channel::Channel &ch, const x::telem::Series &series);
};
}
