// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <map>
#include <optional>
#include <string>
#include <unordered_map>
#include <utility>
#include <variant>
#include <vector>

#include "client/cpp/ethercat/master/types.gen.h"
#include "client/cpp/ethercat/slave/types.gen.h"
#include "client/cpp/synnax.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/common.h"
#include "driver/ethercat/slave/slave.h"

namespace driver::ethercat {
/// @brief returns the properties of slave s on the bus of master m that a task reads:
/// its network, position, identity, PDO entries, and catalog settings. Returns nullopt
/// when m does not list s.
inline std::optional<slave::Properties> properties(
    const ::synnax::ethercat::slave::Slave &s,
    const ::synnax::ethercat::master::Master &m
) {
    const auto at = std::ranges::find(m.slaves, s.key);
    if (at == m.slaves.end()) return std::nullopt;
    slave::Properties props{
        .network = m.interface,
        .position = static_cast<uint16_t>(at - m.slaves.begin() + 1),
        .vendor_id = s.vendor_id,
        .product_code = s.product_code,
        .revision = s.revision,
        .serial = s.serial,
        .name = s.name,
    };
    if (s.settings) props.settings = s.settings->to_json();
    for (const auto &e: s.pdos.inputs)
        props.input_pdos.push_back({
            .pdo_index = e.pdo_index,
            .index = e.index,
            .sub_index = e.sub_index,
            .bit_length = e.bit_length,
            .is_input = true,
            .name = e.name,
            .data_type = e.data_type,
            .pdo_name = e.pdo_name,
        });
    for (const auto &e: s.pdos.outputs)
        props.output_pdos.push_back({
            .pdo_index = e.pdo_index,
            .index = e.index,
            .sub_index = e.sub_index,
            .bit_length = e.bit_length,
            .is_input = false,
            .name = e.name,
            .data_type = e.data_type,
            .pdo_name = e.pdo_name,
        });
    return props;
}

/// @brief returns the settings that the master applies to slave s when the bus starts.
inline slave::Config config(const ::synnax::ethercat::slave::Slave &s) {
    slave::Config cfg{.enabled = !s.disabled};
    if (s.op_mode)
        cfg.op_mode = dc::Choice{
            .index = s.op_mode->index,
            .assign_activate = s.op_mode->assign_activate,
            .cycles = {
                .sync0 = s.op_mode->sync0_cycle.value_or(x::telem::TimeSpan(0)),
                .sync1 = s.op_mode->sync1_cycle.value_or(x::telem::TimeSpan(0)),
            },
        };
    for (const auto &param: s.startup_parameters)
        std::visit(
            [&cfg](const auto &p) {
                cfg.startup_parameters.push_back({
                    .index = p.index,
                    .sub_index = p.sub_index,
                    .data_type = x::telem::DataType::infer<decltype(p.value)>(),
                    .value = static_cast<double>(p.value),
                    .name = p.name,
                });
            },
            param
        );
    return cfg;
}

/// @brief the slaves that the channels of a task name.
struct Slaves {
    /// @brief the network that every slave is on.
    std::string network;
    /// @brief the saved properties of each slave, keyed by slave key.
    std::unordered_map<std::string, slave::Properties> by_key;

    /// @brief returns the slave with slave_key, retrieving it and its master from
    /// client on first use. Sets a field error at path + "device" on cfg and returns
    /// nullptr when slave_key is absent, the Core does not give the slave or its
    /// master, the master does not list the slave, or the slave is on another network
    /// than the slaves before it.
    const slave::Properties *resolve(
        synnax::Synnax &client,
        const std::optional<::synnax::ethercat::slave::Key> &slave_key,
        x::json::Parser &cfg,
        const std::string &path = ""
    ) {
        if (!slave_key.has_value()) {
            cfg.field_err(path + "device", "device must be specified");
            return nullptr;
        }
        const auto key = slave_key->to_string();
        if (const auto it = this->by_key.find(key); it != this->by_key.end())
            return &it->second;
        const auto [s, s_err] = client.ethercat.slaves.retrieve(*slave_key);
        if (s_err) {
            cfg.field_err(path + "device", s_err.data());
            return nullptr;
        }
        const auto [m, m_err] = client.ethercat.masters.retrieve(s.master);
        if (m_err) {
            cfg.field_err(path + "device", m_err.data());
            return nullptr;
        }
        auto props = properties(s, m);
        if (!props) {
            cfg.field_err(
                path + "device",
                "module " + s.name + " is not on the bus of " + m.name
            );
            return nullptr;
        }
        if (this->by_key.empty())
            this->network = props->network;
        else if (props->network != this->network) {
            cfg.field_err(path + "device", "all modules must be on the same network");
            return nullptr;
        }
        return &this->by_key.emplace(key, std::move(*props)).first->second;
    }

    /// @brief finds each slave on bus with slave::bind, then saves the position where
    /// it found each slave.
    /// @returns the position on bus of each slave, keyed by its saved position, or the
    /// error of slave::bind.
    [[nodiscard]] std::pair<std::map<uint16_t, uint16_t>, x::errors::Error>
    bind(const std::vector<slave::DiscoveryResult> &bus) {
        std::vector<slave::Identity> saved;
        saved.reserve(this->by_key.size());
        for (const auto &[_, s]: this->by_key)
            saved.push_back({
                .position = s.position,
                .vendor_id = s.vendor_id,
                .product_code = s.product_code,
                .serial = s.serial,
                .name = s.name,
            });
        const auto [positions, err] = slave::bind(saved, bus);
        if (err) return {{}, err};
        std::map<uint16_t, uint16_t> moves;
        size_t i = 0;
        for (auto &[_, s]: this->by_key) {
            moves[s.position] = positions[i];
            s.position = positions[i++];
        }
        return {moves, x::errors::NIL};
    }
};

/// @brief returns the warning that a task holds while it runs without the startup
/// parameters that unapplied describes, or an empty warning.
inline common::Warning unapplied_warning(const std::string &unapplied) {
    if (unapplied.empty()) return {};
    return {.message = "Skipped startup settings", .description = unapplied};
}
}
