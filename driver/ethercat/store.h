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
#include <utility>
#include <vector>

#include "client/cpp/ethercat/master/master.h"
#include "client/cpp/ethercat/slave/slave.h"
#include "client/cpp/status/types.gen.h"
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
/// switched_at when found holds none, as only a switch sets it, and the stored settings
/// when found holds none, as a failed read gives none.
inline SlaveResource merge_identity(SlaveResource stored, const SlaveResource &found) {
    stored.rack = found.rack;
    stored.serial = found.serial;
    stored.vendor_id = found.vendor_id;
    stored.product_code = found.product_code;
    stored.revision = found.revision;
    stored.master = found.master;
    stored.pdos = found.pdos;
    stored.op_modes = found.op_modes;
    if (found.settings.has_value()) stored.settings = found.settings;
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
        .settings = s.settings,
        .switched_at = s.switched_at,
    };
}

/// @brief returns a set of each identity field that differs between stored and merged.
/// A field that merged lacks gets a null value.
template<typename D>
std::vector<x::patch::Set> identity_sets(const D &stored, const D &merged) {
    return common::diff_sets(identity(stored).to_json(), identity(merged).to_json());
}

/// @brief gives a key to each found slave that matches by bus position, and to each
/// found slave whose serial number a stored slave holds, so that match_key and find
/// use the key. A slave matches by bus position when it has no serial number, when its
/// serial number repeats among the found slaves of its model on the rack or on its
/// master, or among the stored slaves, as on hardware with a fixed serial number, or
/// when its bus position
/// holds a stored slave of its model with no serial number and no stored slave has its
/// serial number. It takes the key of a stored slave of its model with no serial number
/// or with its own: first the one at its bus position, then one that no position
/// claimed, and a new key when none is left. found holds the slaves of one master in
/// bus order, stored_slaves the stored slaves of that master, and rack the found slaves
/// of every master on the rack.
inline void assign_bus_keys(
    std::vector<SlaveResource> &found,
    const MasterResource &stored,
    const std::vector<SlaveResource> &stored_slaves,
    const std::vector<SlaveResource> &rack
) {
    const auto same_model = [](const SlaveResource &a, const SlaveResource &b) {
        return a.vendor_id == b.vendor_id && a.product_code == b.product_code;
    };
    const auto same_serial = [&](const SlaveResource &a, const SlaveResource &b) {
        return same_model(a, b) && a.serial == b.serial;
    };
    const auto stored_at = [&](const std::size_t pos) {
        if (pos >= stored.slaves.size()) return stored_slaves.end();
        return std::ranges::find_if(stored_slaves, [&](const auto &st) {
            return st.key == stored.slaves[pos];
        });
    };
    const auto by_position = [&](const std::size_t pos) {
        const auto &s = found[pos];
        if (s.serial == 0) return true;
        const auto repeats = [&](const std::vector<SlaveResource> &slaves) {
            return std::ranges::count_if(slaves, [&](const auto &o) {
                       return same_serial(o, s);
                   }) > 1;
        };
        if (repeats(rack) || repeats(found) || repeats(stored_slaves)) return true;
        const auto at = stored_at(pos);
        return at != stored_slaves.end() && at->serial == 0 && same_model(*at, s) &&
               std::ranges::none_of(stored_slaves, [&](const auto &st) {
                   return same_serial(st, s);
               });
    };
    std::vector<synnax::ethercat::slave::Key> claimed;
    const auto available = [&](const SlaveResource &st, const SlaveResource &s) {
        return same_model(st, s) && (st.serial == 0 || st.serial == s.serial) &&
               std::ranges::find(claimed, st.key) == claimed.end();
    };
    std::vector<SlaveResource *> unmatched;
    for (std::size_t pos = 0; pos < found.size(); pos++) {
        auto &s = found[pos];
        if (!by_position(pos)) {
            const auto it = std::ranges::find_if(stored_slaves, [&](const auto &st) {
                return same_serial(st, s);
            });
            if (it != stored_slaves.end()) s.key = it->key;
            continue;
        }
        const auto at = stored_at(pos);
        if (at == stored_slaves.end() || !available(*at, s)) {
            unmatched.push_back(&s);
            continue;
        }
        s.key = at->key;
        claimed.push_back(at->key);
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

/// @brief keeps the stored PDOs of each found slave whose new PDOs leave out an entry
/// that a read or write binding of its stored slave addresses, and gives that slave a
/// warning status. The Core refuses a binding to an entry that the slave lacks. Call
/// it after assign_bus_keys, which sets the keys it matches by.
inline void keep_bound_pdos(
    std::vector<SlaveResource> &found,
    const std::vector<SlaveResource> &stored_slaves
) {
    const auto holds = [](const auto &entries, const auto &binding) {
        return std::ranges::any_of(entries, [&](const auto &e) {
            return e.index == binding.index && e.sub_index == binding.sub_index;
        });
    };
    const auto drops = [&](const SlaveResource &s, const SlaveResource &st) {
        return std::ranges::any_of(
                   st.read_bindings,
                   [&](const auto &b) { return !holds(s.pdos.inputs, b); }
               ) ||
               std::ranges::any_of(st.write_bindings, [&](const auto &b) {
                   return !holds(s.pdos.outputs, b);
               });
    };
    for (auto &s: found) {
        if (s.key.is_nil()) continue;
        const auto st = std::ranges::find_if(stored_slaves, [&](const auto &o) {
            return o.key == s.key;
        });
        if (st == stored_slaves.end() || !drops(s, *st)) continue;
        s.pdos = st->pdos;
        auto &status = s.status.emplace();
        status.variant = synnax::status::VARIANT_WARNING;
        status.message = "PDO map changed";
        status.description = "The slave no longer has PDO entries that its channels "
                             "use. Reconfigure the slave to use its new PDO map.";
    }
}

/// @brief returns the most recently reported row. Two Drivers that first find the same
/// hardware in one scan window can each create it.
template<typename D>
D pick(std::vector<D> matches) {
    const auto reported = [](const D &d) {
        return d.status.has_value() ? d.status->time : x::telem::Timestamp(0);
    };
    const auto it = std::ranges::max_element(matches, [&](const D &a, const D &b) {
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
        return {pick(std::move(matches)), x::errors::NIL};
    }

    x::errors::Error create(std::vector<MasterResource> &created) override {
        return this->masters().create(created, {.rename_if_taken = true});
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
/// on its rack by key when assign_bus_keys set one, and else by serial number, vendor
/// ID, and product code.
class SlaveStore final : public common::Store<SlaveResource> {
    std::shared_ptr<synnax::Synnax> client;

    [[nodiscard]] const synnax::ethercat::slave::Client &slaves() const {
        return this->client->ethercat.slaves;
    }

public:
    explicit SlaveStore(std::shared_ptr<synnax::Synnax> client):
        client(std::move(client)) {}

    [[nodiscard]] std::string match_key(const SlaveResource &s) const override {
        if (!s.key.is_nil()) return s.key.to_string();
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
        using synnax::ethercat::slave::Where;
        const auto where = !found.key.is_nil() ? Where{.key = found.key}
                                               : Where{
                                                     .serial = found.serial,
                                                     .vendor_id = found.vendor_id,
                                                     .product_code = found.product_code,
                                                     .rack = found.rack,
                                                 };
        auto [matches, err] = this->slaves().retrieve(where, {.include_status = true});
        if (err || matches.empty()) return {std::nullopt, err};
        return {pick(std::move(matches)), x::errors::NIL};
    }

    x::errors::Error create(std::vector<SlaveResource> &created) override {
        return this->slaves().create(created, {.rename_if_taken = true});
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
            st.details.rack = s.rack;
            st.details.slave = s.key;
        }
        return this->client->statuses.set(statuses);
    }
};
}
