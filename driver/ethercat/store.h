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
#include <format>
#include <memory>
#include <optional>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/ethercat/master/master.h"
#include "client/cpp/ethercat/slave/slave.h"
#include "client/cpp/synnax.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/patch/types.gen.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/sync.h"

namespace driver::ethercat {
using MasterResource = synnax::ethercat::master::Master;
using SlaveResource = synnax::ethercat::slave::Slave;

/// @brief returns stored with the identity group of found. It keeps the stored bus
/// order, as the scan writes the bus order only after it syncs the slaves.
inline MasterResource
merge_identity(MasterResource stored, const MasterResource &found) {
    stored.rack = found.rack;
    stored.interface = found.interface;
    stored.network_name = found.network_name;
    return stored;
}

/// @brief returns stored with the identity group of found. It keeps the stored
/// switched_at when found holds none, as only a switch sets it.
inline SlaveResource merge_identity(SlaveResource stored, const SlaveResource &found) {
    stored.rack = found.rack;
    stored.serial = found.serial;
    stored.vendor_id = found.vendor_id;
    stored.product_code = found.product_code;
    stored.revision = found.revision;
    stored.master = found.master;
    stored.pdos = found.pdos;
    stored.op_modes = found.op_modes;
    if (found.switched_at.has_value()) stored.switched_at = found.switched_at;
    return stored;
}

/// @brief returns the identity group of the master.
inline synnax::ethercat::master::Identity identity(const MasterResource &m) {
    return {
        .rack = m.rack,
        .interface = m.interface,
        .network_name = m.network_name,
        .slaves = m.slaves,
    };
}

/// @brief returns the identity group of the slave.
inline synnax::ethercat::slave::Identity identity(const SlaveResource &s) {
    return {
        .rack = s.rack,
        .serial = s.serial,
        .vendor_id = s.vendor_id,
        .product_code = s.product_code,
        .revision = s.revision,
        .master = s.master,
        .pdos = s.pdos,
        .op_modes = s.op_modes,
        .switched_at = s.switched_at,
    };
}

/// @brief returns a set of each identity field that differs between stored and merged.
/// A field that merged lacks gets a null value.
template<typename D>
std::vector<x::patch::Set> identity_sets(const D &stored, const D &merged) {
    return common::diff_sets(identity(stored).to_json(), identity(merged).to_json());
}

/// @brief sets the serial number of each slave whose vendor ID, product code, and
/// serial number repeat in found to 0, so that assign_bus_keys keys it by bus position.
/// Hardware with a fixed serial number repeats it. found holds the slaves of one rack.
inline void clear_repeated_serials(std::vector<SlaveResource> &found) {
    const auto identity_key = [](const SlaveResource &s) {
        return std::format("{}:{}:{}", s.vendor_id, s.product_code, s.serial);
    };
    std::unordered_map<std::string, std::size_t> counts;
    for (const auto &s: found)
        if (s.serial != 0) counts[identity_key(s)]++;
    for (auto &s: found)
        if (s.serial != 0 && counts[identity_key(s)] > 1) s.serial = 0;
}

/// @brief gives each found slave with no serial number the key of a stored slave with
/// no serial number and the same vendor ID and product code: first the one at its bus
/// position, then one that no position claimed, and a new key when none is left. found
/// holds the slaves of one master in bus order, and stored_slaves the stored slaves of
/// that master.
inline void assign_bus_keys(
    std::vector<SlaveResource> &found,
    const MasterResource &stored,
    const std::vector<SlaveResource> &stored_slaves
) {
    std::vector<synnax::ethercat::slave::Key> claimed;
    const auto available = [&](const SlaveResource &st, const SlaveResource &s) {
        return st.serial == 0 && st.vendor_id == s.vendor_id &&
               st.product_code == s.product_code &&
               std::ranges::find(claimed, st.key) == claimed.end();
    };
    std::vector<SlaveResource *> unmatched;
    for (std::size_t pos = 0; pos < found.size(); pos++) {
        auto &s = found[pos];
        if (s.serial != 0) continue;
        auto it = stored_slaves.end();
        if (pos < stored.slaves.size())
            it = std::ranges::find_if(stored_slaves, [&](const auto &st) {
                return st.key == stored.slaves[pos] && available(st, s);
            });
        if (it == stored_slaves.end()) {
            unmatched.push_back(&s);
            continue;
        }
        s.key = it->key;
        claimed.push_back(it->key);
    }
    for (auto *s: unmatched) {
        const auto it = std::ranges::find_if(stored_slaves, [&](const auto &st) {
            return available(st, *s);
        });
        if (it == stored_slaves.end()) {
            s->key = x::uuid::create();
            continue;
        }
        s->key = it->key;
        claimed.push_back(it->key);
    }
}

/// @brief returns the row on the rack of found, or else the most recently reported
/// one. Two Drivers that first find the same hardware in one scan window can each
/// create it.
template<typename D>
D pick(std::vector<D> matches, const D &found) {
    const auto reported = [](const D &d) {
        return d.status.has_value() ? d.status->time : x::telem::TimeStamp(0);
    };
    const auto it = std::ranges::max_element(matches, [&](const D &a, const D &b) {
        if ((a.rack == found.rack) != (b.rack == found.rack))
            return b.rack == found.rack;
        return reported(a) < reported(b);
    });
    return std::move(*it);
}

/// @brief stores EtherCAT masters in a Core. It matches a found master to a stored
/// one by its rack and interface, since racks reuse interface names.
class MasterStore final : public common::Store<MasterResource> {
    std::shared_ptr<synnax::Synnax> client;

    [[nodiscard]] const synnax::ethercat::master::Client &masters() const {
        return this->client->ethercat.masters;
    }

public:
    explicit MasterStore(std::shared_ptr<synnax::Synnax> client):
        client(std::move(client)) {}

    [[nodiscard]] std::string match_key(const MasterResource &m) const override {
        return std::format("{}:{}", m.rack, m.interface);
    }

    [[nodiscard]] MasterResource
    merge_identity(MasterResource stored, const MasterResource &found) const override {
        return ethercat::merge_identity(std::move(stored), found);
    }

    std::pair<std::vector<MasterResource>, x::errors::Error>
    retrieve(const synnax::rack::Key rack) override {
        return this->masters().retrieve(
            synnax::ethercat::master::Where{.rack = rack},
            {.include_status = true}
        );
    }

    std::pair<std::optional<MasterResource>, x::errors::Error>
    find(const MasterResource &found) override {
        auto [matches, err] = this->masters().retrieve(
            synnax::ethercat::master::Where{
                .interface = found.interface,
                .rack = found.rack,
            },
            {.include_status = true}
        );
        if (err || matches.empty()) return {std::nullopt, err};
        return {pick(std::move(matches), found), x::errors::NIL};
    }

    x::errors::Error create(std::vector<MasterResource> &created) override {
        return this->masters().create(created);
    }

    x::errors::Error update_identity(
        const MasterResource &stored,
        const MasterResource &merged
    ) override {
        const auto sets = identity_sets(stored, merged);
        if (sets.empty()) return x::errors::NIL;
        const std::vector<synnax::ethercat::master::Action> actions(
            sets.begin(),
            sets.end()
        );
        return this->masters().dispatch(merged.key, actions);
    }

    x::errors::Error set_statuses(const std::vector<MasterResource> &present) override {
        std::vector<synnax::ethercat::master::Status> statuses;
        statuses.reserve(present.size());
        for (const auto &m: present) {
            auto &st = statuses.emplace_back(m.status.value());
            st.owner = synnax::ethercat::master::resource_id(m.key);
            st.details = {.rack = m.rack, .master = m.key};
        }
        return this->client->statuses.set(statuses);
    }

    /// @brief writes the bus order of the master with the given key.
    [[nodiscard]] x::errors::Error write_bus_order(
        const synnax::ethercat::master::Key &key,
        const std::vector<synnax::ethercat::slave::Key> &slaves
    ) const {
        auto order = x::json::json::array();
        for (const auto &s: slaves)
            order.push_back(s.to_string());
        return this->masters().dispatch(
            key,
            {synnax::ethercat::master::set({.path = {"slaves"}, .value = order})}
        );
    }
};

/// @brief stores EtherCAT slaves in a Core. It matches a found slave to a stored one
/// by serial number, vendor ID, and product code. A slave with no serial number
/// matches by key, which assign_bus_keys sets from its bus position.
class SlaveStore final : public common::Store<SlaveResource> {
    std::shared_ptr<synnax::Synnax> client;

    [[nodiscard]] const synnax::ethercat::slave::Client &slaves() const {
        return this->client->ethercat.slaves;
    }

public:
    explicit SlaveStore(std::shared_ptr<synnax::Synnax> client):
        client(std::move(client)) {}

    [[nodiscard]] std::string match_key(const SlaveResource &s) const override {
        if (s.serial == 0) return s.key.to_string();
        return std::format("{}:{}:{}", s.vendor_id, s.product_code, s.serial);
    }

    [[nodiscard]] SlaveResource
    merge_identity(SlaveResource stored, const SlaveResource &found) const override {
        return ethercat::merge_identity(std::move(stored), found);
    }

    std::pair<std::vector<SlaveResource>, x::errors::Error>
    retrieve(const synnax::rack::Key rack) override {
        return this->slaves().retrieve(
            synnax::ethercat::slave::Where{.rack = rack},
            {.include_status = true}
        );
    }

    std::pair<std::optional<SlaveResource>, x::errors::Error>
    find(const SlaveResource &found) override {
        synnax::ethercat::slave::Where where;
        if (found.serial == 0)
            where.key = found.key;
        else {
            where.serial = found.serial;
            where.vendor_id = found.vendor_id;
            where.product_code = found.product_code;
        }
        auto [matches, err] = this->slaves().retrieve(where, {.include_status = true});
        if (err || matches.empty()) return {std::nullopt, err};
        return {pick(std::move(matches), found), x::errors::NIL};
    }

    x::errors::Error create(std::vector<SlaveResource> &created) override {
        return this->slaves().create(created);
    }

    x::errors::Error
    update_identity(const SlaveResource &stored, const SlaveResource &merged) override {
        const auto sets = identity_sets(stored, merged);
        if (sets.empty()) return x::errors::NIL;
        const std::vector<synnax::ethercat::slave::Action> actions(
            sets.begin(),
            sets.end()
        );
        return this->slaves().dispatch(merged.key, actions);
    }

    x::errors::Error set_statuses(const std::vector<SlaveResource> &present) override {
        std::vector<synnax::ethercat::slave::Status> statuses;
        statuses.reserve(present.size());
        for (const auto &s: present) {
            auto &st = statuses.emplace_back(s.status.value());
            st.owner = synnax::ethercat::slave::resource_id(s.key);
            st.details = {.rack = s.rack, .slave = s.key};
        }
        return this->client->statuses.set(statuses);
    }
};
}
