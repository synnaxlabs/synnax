// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <optional>
#include <string>
#include <type_traits>
#include <unordered_map>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/synnax.h"
#include "x/cpp/json/json.h"
#include "x/cpp/lib/lazy.h"
#include "x/cpp/thread/rt/rt.h"

#include "driver/common/common.h"
#include "driver/common/holders.h"
#include "driver/common/sample_clock.h"
#include "driver/common/write_task.h"
#include "driver/ni/daqmx/sugared.h"
#include "driver/ni/hardware/hardware.h"
#include "driver/ni/names.h"
#include "driver/ni/syscfg/sugared.h"
#include "driver/task/task.h"

namespace driver::ni {
inline const std::vector UNREACHABLE_ERRORS = {
    daqmx::DEVICE_DISCONNECTED,
    daqmx::RESOURCE_NOT_AVAILABLE,
    daqmx::DEVICE_DISCONNECTED_2,
    daqmx::ADC_CONVERSION_ERROR
};
inline const std::vector REQUIRES_RESTART_ERRORS = {
    daqmx::RESOURCE_RESERVED,
    daqmx::ROUTING_ERROR
};

inline x::errors::Error translate_error(const x::errors::Error &err) {
    if (!err) return err;
    LOG(WARNING) << "[ni] task encountered error: " << err;
    if (err.matches(UNREACHABLE_ERRORS)) return daqmx::TEMPORARILY_UNREACHABLE;
    if (err.matches(REQUIRES_RESTART_ERRORS)) return daqmx::REQUIRES_RESTART;
    if (err.matches(daqmx::APPLICATION_TOO_SLOW))
        return {x::errors::Error(
            errors::CRITICAL_HARDWARE_ERROR,
            "The network cannot keep up with the stream rate. Make the sample rate a "
            "higher multiple of the stream rate."
        )};
    return err;
}

/// @brief the failed tries in a row after which a write task stops: about 17 minutes at
/// one try each second. A write task keeps its DAQmx task, so it can need a restart
/// after a module returns.
constexpr int MAX_WRITE_RETRIES = 1000;

/// @brief groups the positions of keys by key, in order of first appearance.
inline std::vector<std::vector<std::size_t>>
group_by_key(const std::vector<std::string> &keys) {
    std::vector<std::vector<std::size_t>> groups;
    std::unordered_map<std::string, std::size_t> group_of;
    for (std::size_t i = 0; i < keys.size(); i++) {
        const auto [it, added] = group_of.try_emplace(keys[i], groups.size());
        if (added) groups.emplace_back();
        groups[it->second].push_back(i);
    }
    return groups;
}

/// @brief creates and configures one DAQmx task for each group of channels in
/// cfg.daqmx_tasks(). More than one task runs behind SourceSinkT::Split as one.
/// @returns the hardware, or the first DAQmx error. A failure clears the tasks it
/// created.
template<typename HardwareT, typename SourceSinkT, typename ConfigT>
std::pair<std::unique_ptr<typename SourceSinkT::Hardware>, x::errors::Error>
make_hardware(
    const std::shared_ptr<daqmx::SugaredAPI> &dmx,
    const std::string &name,
    const ConfigT &cfg
) {
    const auto groups = cfg.daqmx_tasks();
    auto split = std::make_unique<typename SourceSinkT::Split>();
    for (std::size_t i = 0; i < groups.size(); i++) {
        // DAQmx rejects two live tasks with one name.
        const auto task_name = groups.size() == 1
                                 ? name
                                 : name + " [" + std::to_string(i) + "]";
        TaskHandle handle = nullptr;
        if (const auto err = dmx->CreateTask(task_name.c_str(), &handle))
            return {nullptr, err};
        // The hardware owns the handle from here, so a failed apply still clears it.
        auto hw = std::make_unique<HardwareT>(dmx, handle);
        if (const auto err = cfg.apply(dmx, handle, groups[i])) return {nullptr, err};
        split->parts.push_back({std::move(hw), groups[i]});
    }
    if (split->parts.size() == 1)
        return {std::move(split->parts[0].hw), x::errors::NIL};
    return {std::move(split), x::errors::NIL};
}

/// @brief retrieves the alias of the device of each channel, in channel order.
/// @param keys the device key of each channel.
/// @returns the aliases, or an empty vector after adding a field error to cfg.
inline std::vector<std::string> retrieve_aliases(
    const std::shared_ptr<synnax::Synnax> &client,
    x::json::Parser &cfg,
    const std::vector<std::optional<::synnax::ni::device::Key>> &keys
) {
    std::vector<::synnax::ni::device::Key> dev_keys;
    dev_keys.reserve(keys.size());
    for (const auto &key: keys) {
        if (!key.has_value()) {
            cfg.field_err("device", "every channel must name a device");
            return {};
        }
        dev_keys.push_back(*key);
    }
    auto [devices, err] = client->ni.devices.retrieve(
        ::synnax::ni::device::Where{.key = dev_keys}
    );
    if (err) {
        cfg.field_err("device", "failed to retrieve devices for task: " + err.data());
        return {};
    }
    std::unordered_map<::synnax::ni::device::Key, std::string> by_key;
    for (const auto &dev: devices)
        by_key[dev.key] = dev.alias;
    std::vector<std::string> aliases;
    aliases.reserve(dev_keys.size());
    for (const auto &key: dev_keys) {
        const auto it = by_key.find(key);
        if (it == by_key.end()) {
            cfg.field_err(
                "device",
                "failed to retrieve devices for task: device " + key.to_string() +
                    " not found"
            );
            return {};
        }
        aliases.push_back(it->second);
    }
    return aliases;
}

/// @brief a factory for instantiating and operating NI data acquisition, control,
/// and device scanning tasks.
class Factory final : public task::Factory {
    /// @brief the NI-DAQmx library that read and write tasks use.
    std::shared_ptr<x::lib::Lazy<daqmx::SugaredAPI>> dmx;
    /// @brief the System Configuration library that the scanner uses.
    std::shared_ptr<x::lib::Lazy<syscfg::SugaredAPI>> syscfg;
    std::shared_ptr<x::thread::rt::Manager> rt_manager;
    common::TimingConfig timing_cfg;
    /// @brief the claims of the write tasks on their outputs.
    common::OutputClaims outputs;

public:
    /// @param rt_manager gives the loop thread of each clocked write task a real-time
    /// core. Nullptr runs the loops as normal threads.
    Factory(
        x::lib::Lazy<daqmx::SugaredAPI>::Loader load_dmx,
        x::lib::Lazy<syscfg::SugaredAPI>::Loader load_syscfg,
        std::shared_ptr<x::thread::rt::Manager> rt_manager,
        common::TimingConfig timing_cfg = common::TimingConfig{}
    );

    /// @brief creates a new NI factory that loads the NI-DAQmx and System Configuration
    /// libraries on first use.
    static std::unique_ptr<Factory> create(
        std::shared_ptr<x::thread::rt::Manager> rt_manager,
        common::TimingConfig timing_cfg = common::TimingConfig{}
    );

    /// @brief implements task::Factory to process task configuration requests.
    std::pair<std::unique_ptr<task::Task>, bool> configure_task(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task,
        const std::string &cmd_key,
        x::breaker::Breaker &cancel
    ) override;

    /// @brief implements task::Factory to configure initial tasks such as the
    /// device scanner.
    std::vector<std::pair<synnax::task::Task, std::unique_ptr<task::Task>>>
    configure_initial_tasks(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::rack::Rack &rack,
        x::breaker::Breaker &cancel
    ) override;

    /// @brief configures a read or write task.
    /// @param source_sink_args are passed to the constructor of SourceSinkT after its
    /// configuration and hardware maker.
    template<
        typename HardwareT,
        typename ConfigT,
        typename SourceSinkT,
        typename TaskT,
        typename... SourceSinkArgs>
    std::pair<common::ConfigureResult, x::errors::Error> configure(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task,
        SourceSinkArgs &&...source_sink_args
    ) {
        common::ConfigureResult result;
        auto [cfg, cfg_err] = ConfigT::parse(ctx->client, task, this->timing_cfg);
        if (cfg_err) return {std::move(result), cfg_err};
        result.auto_start = cfg.auto_start;
        auto [dmx, dmx_err] = this->dmx->get();
        if (dmx_err) return {std::move(result), dmx_err};
        const std::string dmx_task_name = task.name + " (" + task.key.to_string() + ")";
        typename SourceSinkT::MakeHardware make_hw = [dmx, dmx_task_name](
                                                         const ConfigT &run_cfg
                                                     ) {
            return make_hardware<HardwareT, SourceSinkT>(dmx, dmx_task_name, run_cfg);
        };
        result.task = std::make_unique<TaskT>(
            task,
            ctx,
            std::is_same_v<TaskT, common::WriteTask>
                ? common::write_retry_config(task.name, MAX_WRITE_RETRIES)
                : x::breaker::default_config(task.name),
            std::make_unique<SourceSinkT>(
                std::move(cfg),
                std::move(make_hw),
                std::forward<SourceSinkArgs>(source_sink_args)...
            )
        );
        return {std::move(result), x::errors::NIL};
    }

    std::string name() override { return INTEGRATION_NAME; }

    std::pair<common::ConfigureResult, x::errors::Error> configure_scan(
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task
    );
};
}
