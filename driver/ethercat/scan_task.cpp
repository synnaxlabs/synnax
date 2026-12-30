// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <format>
#include <iterator>
#include <map>
#include <optional>
#include <ranges>
#include <set>
#include <stdexcept>
#include <string>
#include <tuple>
#include <utility>
#include <vector>

#include "absl/log/log.h"
#include "absl/log/vlog_is_on.h"

#include "x/cpp/strings/strings.h"
#include "x/cpp/telem/telem.h"
#include "x/cpp/uuid/uuid.h"

#include "driver/ethercat/errors/errors.h"
#include "driver/ethercat/master/master.h"
#include "driver/ethercat/scan_task.h"
#include "driver/ethercat/slaves.h"

namespace driver::ethercat {
namespace {
using SlaveStatus = synnax::ethercat::slave::Status;

/// An interface that had no slaves is probed again this many scans later.
constexpr size_t EMPTY_INTERFACE_PROBE_INTERVAL = 6;
/// An interface with a slave whose PDO discovery failed is discovered again this many
/// scans later.
constexpr size_t PDO_REDISCOVERY_INTERVAL = 6;

std::string get_pdo_error_guidance(const std::string &error) {
    if (error.contains("SII") || error.contains("fallback"))
        return "PDO order may be unreliable. Verify data correctness after configuration.";
    return "Channels can use only the entries a scan discovers. The Driver tries again "
           "while no task uses the port.";
}

/// @brief sets the variant, message, description, and connection of status from the
/// condition of an enabled slave on a running bus.
void set_live_status(const slave::Health &health, SlaveStatus &status) {
    if (health.operational()) {
        status.variant = synnax::status::VARIANT_SUCCESS;
        status.message = "Operational";
        return;
    }
    if (health.refusal) {
        status.variant = synnax::status::VARIANT_ERROR;
        status.message = "Failed to start";
        status.description = "It " + health.refusal->reason +
                             ". The other devices on the network started without it. "
                             "The Driver tries it again the next time the network "
                             "starts.";
        if (!health.refusal->advice.empty())
            status.description.append(" ").append(health.refusal->advice);
        return;
    }
    if (health.lost) {
        status.variant = synnax::status::VARIANT_ERROR;
        status.message = "Not responding";
        status.description = "Check the power and cabling of the device.";
        return;
    }
    if (!health.dc_restore_error.empty()) {
        status.variant = synnax::status::VARIANT_ERROR;
        status.message = "Failed to restore the distributed clock";
        status.description = "The device lost its clock settings, and the Driver "
                             "could not set them again: " +
                             health.dc_restore_error +
                             ". The Driver keeps the device out of OP and tries "
                             "again. If the error stays, check the power and cabling "
                             "of the device.";
        return;
    }
    const auto in_state = "The device is in " + slave::to_string(health.state) + ".";
    if (health.faulted) {
        status.variant = synnax::status::VARIANT_ERROR;
        status.message = "Device reports an error";
        if (!health.startup_error.empty())
            status.description = errors::sentence(health.startup_error);
        else if (!health.al_status.empty())
            status.description = errors::sentence(health.al_status);
        else
            status.description = "The device gives no error code. With IgH, the "
                                 "kernel log (dmesg) shows it.";
        status.description.append(" ").append(in_state);
        return;
    }
    status.variant = synnax::status::VARIANT_WARNING;
    status.message = "Not operational";
    status.description = in_state + " The Driver is returning it to OP.";
}

/// @brief describes a PDO discovery error and what the user can do about it.
std::string pdo_error_description(const std::string &error) {
    return errors::sentence(error) + " " + get_pdo_error_guidance(error);
}

/// @brief returns time to the minute in UTC, such as "2026-11-13 21:40 UTC".
std::string utc_minute(const x::telem::Timestamp time) {
    const auto iso = time.iso8601();
    return iso.substr(0, 10) + " " + iso.substr(11, 5) + " UTC";
}

/// @brief whether the stored settings and the found settings hold one mode, or either
/// holds none.
bool same_mode(
    const std::optional<synnax::ethercat::slave::Settings> &found,
    const std::optional<synnax::ethercat::slave::Settings> &stored
) {
    if (!found || !stored || !found->mode || !stored->mode) return true;
    return found->mode->value == stored->mode->value;
}

/// @brief whether the catalog of the slave marks an entry that only other software
/// reads, so a scan can show that a switch to Synnax took effect.
bool marks_entries(const slave::Properties &props) {
    if (!props.settings || !props.settings->contains("channels")) return false;
    for (const auto &channel: props.settings->at("channels"))
        for (const auto &entry: channel.at("entries"))
            if (entry.contains("only_read_by")) return true;
    return false;
}

/// @brief sets status to a warning when other software sets up the slave in a way that
/// keeps Synnax from using it, when the slave must restart to finish the switch at
/// switch_time or left Synnax mode after it, or when Synnax is on the wrong bus of the
/// slave. restarted_at is the last restart of the slave that the master saw. Returns
/// whether it set one.
bool set_setup_status(
    const slave::Properties &props,
    const std::optional<x::telem::Timestamp> &restarted_at,
    const x::telem::Timestamp switch_time,
    SlaveStatus &status
) {
    const auto none = x::json::json::object();
    const auto &mode = props.settings && props.settings->contains("mode")
                         ? props.settings->at("mode")
                         : none;
    const auto bus = mode.value("bus", 0);
    auto reader = props.only_reader();
    if (reader.empty()) reader = mode.value("only_read_by", "");
    // The entries of a catalog that marks none show no switch, so only a restart of the
    // slave after the switch shows that it took effect.
    const bool unconfirmed = mode.contains("switch") && mode.at("switch").empty() &&
                             !marks_entries(props) && restarted_at &&
                           *restarted_at < switch_time;
    const bool reverted = switch_time != x::telem::Timestamp(0) &&
                          mode.contains("switch") && !mode.at("switch").empty();
    if (props.switched() || unconfirmed) {
        status.message = "Waiting for a power restart";
        if (unconfirmed)
            status.description = "Synnax cannot tell if the switch took effect until "
                                 "the device restarts. ";
        status.description += bus == 2 ? "Connect Synnax to EtherCAT bus 1 IN, then "
                                         "restart the power of the device."
                                       : "Restart the power of the device.";
    } else if (reverted) {
        if (reader.empty()) reader = mode.value("shared_with", "");
        const auto at = utc_minute(switch_time);
        status.message = reader.empty() ? "Left Synnax mode"
                                        : "Set up for " + reader + " again";
        status
            .description = reader.empty()
                             ? std::format(
                                   "The device was switched to Synnax at {}, and then "
                                   "went to {}.",
                                   at,
                                   mode.value("unlisted", false)
                                       ? "a mode that its catalog does not list"
                                       : "another mode"
                               )
                             : std::format(
                                   "The device was switched to Synnax at {}, and then "
                                   "went back to {} mode.",
                                   at,
                                   reader
                               );
        status.description += " Switch it to Synnax again in Configure.";
    } else if (!reader.empty()) {
        status.message = "Set up for " + reader;
        status.description = "Synnax cannot read its data.";
        if (!mode.empty())
            status.description += " In Configure, switch the device to Synnax.";
    } else if (bus == 2 && !mode.value("shared", false)) {
        status.message = "Connected to EtherCAT bus 2 IN";
        status.description = "In Synnax only mode, the device uses EtherCAT bus 1 IN. "
                             "Connect Synnax to bus 1 IN.";
    } else
        return false;
    status.variant = synnax::status::VARIANT_WARNING;
    return true;
}

/// @brief adds a failed settings read to the description of status as a warning.
void add_settings_error(const std::string &error, SlaveStatus &status) {
    if (error.empty()) return;
    if (!status.description.empty()) status.description += ' ';
    status.description += "Failed to read the settings: " + error;
    if (!error.ends_with('.')) status.description += '.';
    status.description += " The Driver tries again while no task uses the port.";
    status.variant = synnax::status::VARIANT_WARNING;
}

/// @brief warns on status when the card holds a mode whose sync mode its SII does not
/// list, and the user chose no sync mode. lists_modes tells whether the SII lists any.
void add_unlisted_op_mode(
    const slave::Properties &saved,
    const bool lists_modes,
    SlaveStatus &status
) {
    if (saved.config.op_mode || !saved.settings) return;
    const auto mode = saved.settings->find("mode");
    if (mode == saved.settings->end() || !mode->contains("unlisted_assign_activate"))
        return;
    const auto aa = mode->at("unlisted_assign_activate").get<uint16_t>();
    if (!status.description.empty()) status.description += ' ';
    status.description += std::format(
        "The mode of the module needs the sync mode with assign activate value "
        "{:#06x}, ",
        aa
    );
    status.description += !lists_modes
                            ? "but the module lists no sync modes. The Driver uses SM "
                              "sync, and the module can refuse to start."
                            : "but the module does not list it. The Driver uses "
                              "another sync mode, and the module can refuse to start. "
                              "Choose a sync mode for the device.";
    status.variant = synnax::status::VARIANT_WARNING;
}

/// @brief whether the master read the identity of the slave. A slave whose EEPROM read
/// failed, as while it restarts, has none.
bool has_identity(const slave::DiscoveryResult &slave) {
    return slave.properties.vendor_id != 0 || slave.properties.product_code != 0;
}

/// @brief returns the slave that a scan found on the master with key master, with the
/// fields of a new slave, and the error of its settings read, or an empty string.
std::pair<SlaveResource, std::string> to_slave(
    const slave::DiscoveryResult &found,
    const synnax::rack::Key rack,
    const synnax::ethercat::master::Key &master
) {
    const auto &p = found.properties;
    auto [s, err] = from_properties(p);
    s.rack = rack;
    s.master = master;
    s.name = std::string(x::strings::trim_unicode(s.name));
    if (s.name.empty()) s.name = "EtherCAT module " + std::to_string(p.position);
    auto settings_error = found.status.settings_error;
    if (err && settings_error.empty())
        settings_error = common::config_err_description(err);
    return {std::move(s), settings_error};
}

/// @brief returns the stored slave that s matches: the one with its key, or with no
/// key, the one of its model with its serial number.
const SlaveResource *
find_stored(const SlaveResource &s, const std::vector<SlaveResource> &stored) {
    const auto it = std::ranges::find_if(stored, [&](const SlaveResource &st) {
        if (!s.key.is_nil()) return st.key == s.key;
        return s.serial != 0 && st.serial == s.serial && st.vendor_id == s.vendor_id &&
               st.product_code == s.product_code;
    });
    return it == stored.end() ? nullptr : &*it;
}

/// @brief returns the status of a slave with the fields of merged that a scan found
/// as found. health holds the live condition of each enabled slave on a running bus,
/// pdos_kept tells whether the slave keeps the PDOs of an earlier scan, and
/// settings_error is the error of the settings read, or empty.
SlaveStatus slave_status(
    const SlaveResource &merged,
    const slave::DiscoveryResult &found,
    const std::vector<slave::Health> &health,
    const bool pdos_kept,
    const std::string &settings_error
) {
    const auto &p = found.properties;
    const auto &sts = found.status;
    auto saved = properties(merged, p.network, p.position);
    saved.config = config(merged);
    SlaveStatus status;
    const auto live = std::ranges::find(health, p.position, &slave::Health::position);
    const auto switch_time = merged.switched_at.value_or(x::telem::Timestamp(0));
    if (merged.disabled) {
        status.message = "Device disabled";
        status.variant = synnax::status::VARIANT_DISABLED;
    } else if (live != health.end())
        set_live_status(*live, status);
    else if (sts.starting) {
        status.message = "Starting up";
        status.description = "The module was not ready when the Driver scanned the "
                             "network. The Driver reads it again on a later scan. If "
                             "the module stays in this status, restart its power.";
        status.variant = synnax::status::VARIANT_WARNING;
    } else if (set_setup_status(saved, found.restarted_at, switch_time, status)) {
        add_settings_error(settings_error, status);
        add_unlisted_op_mode(saved, !merged.op_modes.empty(), status);
    } else if (
        !sts.pdo_discovery_error.empty() && saved.input_pdos.empty() &&
        saved.output_pdos.empty()
    ) {
        status.message = "Failed to discover PDOs";
        status.description = pdo_error_description(sts.pdo_discovery_error);
        status.variant = synnax::status::VARIANT_WARNING;
    } else {
        const auto objects = [](const std::vector<pdo::Properties> &pdos) {
            return std::to_string(std::ranges::count_if(pdos, [](const auto &e) {
                return !e.is_padding();
            }));
        };
        status.message = "Discovered (" + objects(saved.input_pdos) + " inputs, " +
                         objects(saved.output_pdos) + " outputs)";
        status.variant = synnax::status::VARIANT_SUCCESS;
        if (!sts.pdo_discovery_error.empty()) {
            // A fallback, such as the SII after a failed CoE read, gives PDOs and an
            // error.
            status.description = pdo_error_description(sts.pdo_discovery_error);
            if (pdos_kept)
                status
                    .description += " The device keeps the PDOs of an earlier scan in "
                                    "place of the PDOs of this scan.";
            status.variant = synnax::status::VARIANT_WARNING;
        }
        add_settings_error(settings_error, status);
        add_unlisted_op_mode(saved, !merged.op_modes.empty(), status);
    }
    return status;
}
/// @brief calls set with each resource that a set signal in series carries.
template<typename D, typename F>
void each_set(const x::telem::Series &series, const F &set) {
    for (const auto &sample: series.strings()) {
        x::json::Parser parser(sample);
        const auto res = D::parse(parser);
        if (!parser.ok()) {
            LOG(WARNING) << SCAN_LOG_PREFIX
                         << "failed to parse a set signal: " << parser.error();
            continue;
        }
        set(res);
    }
}
}

Scanner::Scanner(
    std::shared_ptr<task::Context> ctx,
    synnax::task::Task task,
    ScanTaskConfig cfg,
    std::shared_ptr<engine::Pool> pool,
    DisableFilter disable_filter
):
    ctx(std::move(ctx)),
    task(std::move(task)),
    cfg(cfg),
    pool(std::move(pool)),
    disable_filter(std::move(disable_filter)),
    masters(
        std::make_unique<MasterStore>(this->ctx->client),
        this->task.rack.value(),
        SCAN_LOG_PREFIX
    ),
    slaves(
        std::make_unique<SlaveStore>(this->ctx->client),
        this->task.rack.value(),
        SCAN_LOG_PREFIX
    ),
    master_store(this->ctx->client),
    slave_store(this->ctx->client) {}

common::ScannerConfig Scanner::config() const {
    return common::ScannerConfig{
        .log_prefix = SCAN_LOG_PREFIX,
        .signals = {
            synnax::ethercat::master::SET_CHANNEL,
            synnax::ethercat::master::DELETE_CHANNEL,
            synnax::ethercat::slave::SET_CHANNEL,
            synnax::ethercat::slave::DELETE_CHANNEL,
        },
    };
}

x::errors::Error Scanner::scan(const common::ScannerContext &scan_ctx) {
    std::set<std::string> failures;
    std::vector<std::pair<std::string, std::string>> blocked;
    // A scan that ends early finds no filter to report.
    const auto fail = [this](const x::errors::Error &err) -> x::errors::Error {
        std::lock_guard lock(this->mu);
        this->filtered.clear();
        return err;
    };
    const auto rack = this->task.rack.value();
    const auto &client = this->ctx->client->ethercat;
    const auto [stored_masters, masters_err] = client.masters.retrieve(
        synnax::ethercat::master::Where{.rack = rack}
    );
    if (masters_err) return fail(masters_err);
    const auto since = this->slaves.signals();
    const auto [stored_slaves, slaves_err] = client.slaves.retrieve(
        synnax::ethercat::slave::Where{.rack = rack}
    );
    if (slaves_err) return fail(slaves_err);
    // Whether the Core holds a slave on the interface, or with configured, a slave that
    // the user configured.
    const auto holds_slaves_on = [&](const std::string &interface,
                                     const bool configured) {
        const auto m = std::ranges::find(
            stored_masters,
            interface,
            &MasterResource::interface
        );
        if (m == stored_masters.end()) return false;
        return std::ranges::any_of(stored_slaves, [&](const SlaveResource &s) {
            return s.master == m->key && (!configured || !s.identifier.empty());
        });
    };
    const auto masters = this->pool->enumerate();
    VLOG(1) << SCAN_LOG_PREFIX << "scanning " << masters.size() << " masters";
    std::vector<std::string> turned_off;
    {
        std::lock_guard lock(this->mu);
        turned_off = std::exchange(this->turned_off, {});
    }
    // A full interval gives the user time to answer the Windows prompt.
    for (const auto &key: turned_off)
        this->next_probes[key] = {
            .due = scan_ctx.count + EMPTY_INTERFACE_PROBE_INTERVAL
        };

    std::vector<Bus> buses;
    for (const auto &master_info: masters) {
        const auto &key = master_info.key;
        if (const auto it = this->next_probes.find(key);
            it != this->next_probes.end() && scan_ctx.count < it->second.due) {
            if (!it->second.failure.empty())
                blocked.emplace_back(key, it->second.failure);
            continue;
        }
        const auto due = this->next_rediscoveries.find(key);
        const bool scheduled = due != this->next_rediscoveries.end();
        const bool rediscover = scheduled && scan_ctx.count >= due->second;
        auto [slaves, err] = rediscover ? this->pool->rediscover(key)
                                        : this->pool->discover(key);
        // One permission covers every master (CAP_NET_RAW for SOEM, one udev rule for
        // all IgH devices), so the other masters fail the same way.
        if (err.matches(errors::PERMISSION_DENIED)) return fail(err);
        // The modules of a configured network can come back at any scan, as after a
        // power restart.
        if (err.matches(errors::NO_SLAVES_FOUND) && holds_slaves_on(key, true)) {
            this->next_probes.erase(key);
            if (err.matches(errors::REPLIES_BLOCKED)) {
                blocked.emplace_back(key, err.data());
                continue;
            }
            // The master tells how to fix a port with no link.
            if (err.matches(errors::NO_LINK)) {
                failures.insert(err.data());
                continue;
            }
            const auto [engine, acquire_err] = this->pool->acquire(key);
            failures.insert(
                acquire_err ? acquire_err.data()
                            : "No module answered on " + engine->name() +
                                  ". Check the cable and the power of the first module."
            );
            continue;
        }
        if (err.matches(errors::NO_SLAVES_FOUND)) {
            auto &probe = this->next_probes[key];
            probe.due = scan_ctx.count + EMPTY_INTERFACE_PROBE_INTERVAL;
            probe.failure = err.matches(errors::REPLIES_BLOCKED) ? err.data() : "";
            if (!probe.failure.empty()) blocked.emplace_back(key, probe.failure);
            continue;
        }
        this->next_probes.erase(key);
        if (err) {
            failures.insert(err.data());
            continue;
        }
        const auto [engine, acquire_err] = this->pool->acquire(key);
        if (acquire_err) return fail(acquire_err);
        buses.push_back({
            .interface = key,
            .name = engine->name(),
            .slaves = std::move(slaves),
            .health = this->pool->health(key),
            .rediscover = rediscover,
            .scheduled = scheduled,
        });
    }

    std::vector<MasterResource> found_masters;
    found_masters.reserve(buses.size());
    for (const auto &bus: buses) {
        const auto name = x::strings::trim_unicode(bus.name);
        found_masters.push_back({
            .rack = rack,
            .name = name.empty() ? bus.interface : std::string(name),
            .interface = bus.interface,
            .network_name = bus.name,
        });
    }
    // The slaves of a refused master wait for the Core to accept it.
    if (const auto err = this->masters.sync(found_masters)) {
        if (!err.matches(common::REFUSED_ERROR)) return fail(err);
        failures.insert(err.data());
    }

    std::vector<std::optional<MasterResource>> bus_masters;
    std::vector<std::vector<SlaveResource>> found(buses.size());
    std::vector<std::vector<std::string>> settings_errors(buses.size());
    std::vector<SlaveResource> rack_found;
    for (std::size_t i = 0; i < buses.size(); i++) {
        auto &m = bus_masters.emplace_back(
            this->masters.get(this->master_store.match_key(found_masters[i]))
        );
        if (!m.has_value()) continue;
        for (const auto &slave: buses[i].slaves) {
            auto [s, settings_error] = to_slave(slave, rack, m->key);
            rack_found.push_back(s);
            found[i].push_back(std::move(s));
            settings_errors[i].push_back(std::move(settings_error));
        }
    }
    std::vector<SlaveResource> all;
    std::vector<std::optional<Found>> orders(buses.size());
    for (std::size_t i = 0; i < buses.size(); i++) {
        const auto &bus = buses[i];
        const auto &m = bus_masters[i];
        if (!m.has_value()) continue;
        auto res = this->found_slaves(
            bus,
            std::move(found[i]),
            settings_errors[i],
            *m,
            stored_slaves,
            rack_found
        );
        const auto &key = bus.interface;
        if (res.unidentified.empty())
            this->unidentified.erase(key);
        else if (bus.rediscover) {
            auto &[seen, reported] = this->unidentified[key];
            reported.clear();
            std::set<uint16_t> positions;
            for (const auto &[position, failure]: res.unidentified) {
                if (seen.contains(position)) reported.emplace(position, failure);
                positions.insert(position);
            }
            seen = std::move(positions);
        }
        if (const auto it = this->unidentified.find(key);
            it != this->unidentified.end())
            for (const auto &[position, failure]: it->second.reported)
                failures.insert(failure);
        if (!res.rediscovery_needed)
            this->next_rediscoveries.erase(key);
        else if (!bus.scheduled || bus.rediscover)
            this->next_rediscoveries[key] = scan_ctx.count + PDO_REDISCOVERY_INTERVAL;
        orders[i] = res;
        all.insert(all.end(), res.slaves.begin(), res.slaves.end());
    }
    const bool found_none = all.empty();
    std::vector<std::pair<std::string, bool>> scanned_disabled;
    scanned_disabled.reserve(all.size());
    for (const auto &s: all)
        scanned_disabled.emplace_back(this->slave_store.match_key(s), s.disabled);
    if (const auto err = this->slaves.sync(std::move(all), since)) {
        if (!err.matches(common::REFUSED_ERROR)) return fail(err);
        failures.insert(err.data());
    }
    // A user can enable or disable a slave after the scan read it.
    for (const auto &[match, disabled]: scanned_disabled)
        if (const auto got = this->slaves.get(match);
            got.has_value() && got->disabled != disabled)
            this->set_enabled_status(*got);
    for (std::size_t i = 0; i < buses.size(); i++) {
        if (!orders[i].has_value()) continue;
        const auto &bus_slaves = orders[i]->slaves;
        const auto &positions = orders[i]->positions;
        const auto &m = *bus_masters[i];
        std::vector<synnax::ethercat::slave::Key> order;
        for (std::size_t pos = 0; pos < positions.size(); pos++) {
            if (const auto &index = positions[pos]; index.has_value()) {
                const auto got = this->slaves.get(
                    this->slave_store.match_key(bus_slaves[*index])
                );
                if (!got.has_value()) break;
                order.push_back(got->key);
                continue;
            }
            // A left out slave keeps its stored key, so a module that is slow to
            // identify keeps its place.
            const bool kept = pos < m.slaves.size() &&
                              std::ranges::none_of(
                                  bus_slaves,
                                  [&](const auto &s) { return s.key == m.slaves[pos]; }
                              );
            order.push_back(kept ? m.slaves[pos] : x::uuid::create());
        }
        if (order.size() != positions.size() || order == m.slaves) continue;
        if (const auto err = this->master_store.write_bus_order(m.key, order))
            return fail(err);
    }

    // A filter on an adapter with no slaves can hide a bus only when no adapter shows a
    // slave, or when the Core holds slaves from the adapter.
    std::vector<std::string> filtered;
    {
        std::lock_guard lock(this->mu);
        for (const auto &[key, failure]: blocked) {
            // A command during this scan started to turn the filter off.
            if (std::ranges::find(this->turned_off, key) != this->turned_off.end())
                continue;
            if (found_none || holds_slaves_on(key, false)) {
                failures.insert(failure);
                filtered.push_back(key);
            }
        }
        this->filtered = std::move(filtered);
    }
    if (failures.empty()) return x::errors::NIL;
    std::string desc;
    for (const auto &failure: failures)
        desc += (desc.empty() ? "" : " ") + errors::sentence(failure);
    return x::errors::Error(common::PARTIAL_SCAN_ERROR, desc);
}

Scanner::Found Scanner::found_slaves(
    const Bus &bus,
    std::vector<SlaveResource> found,
    const std::vector<std::string> &settings_errors,
    const MasterResource &stored,
    const std::vector<SlaveResource> &stored_slaves,
    const std::vector<SlaveResource> &rack
) const {
    std::vector<SlaveResource> on_master;
    std::ranges::copy_if(
        stored_slaves,
        std::back_inserter(on_master),
        [&](const auto &s) { return s.master == stored.key; }
    );
    const auto stored_at = [&](const std::size_t pos) {
        if (pos >= stored.slaves.size()) return on_master.end();
        return std::ranges::find(on_master, stored.slaves[pos], &SlaveResource::key);
    };
    // A slave whose serial number the master could not read takes the serial number of
    // the stored slave of its model at its position, unless a found slave would take
    // that stored slave by its serial number.
    for (std::size_t pos = 0; pos < found.size(); pos++) {
        if (!bus.slaves[pos].serial_unread()) continue;
        auto &s = found[pos];
        const auto st = stored_at(pos);
        if (st == on_master.end() || st->vendor_id != s.vendor_id ||
            st->product_code != s.product_code)
            continue;
        const auto same_unit = [&](const SlaveResource &o) {
            return o.vendor_id == st->vendor_id && o.product_code == st->product_code &&
                   o.serial == st->serial;
        };
        // The master gives serial number 0 to a slave whose serial number repeats on
        // its bus, so a reader at a stored slave of its model with serial number 0 has
        // a fixed serial number. It keeps serial number 0 and matches by position.
        const auto matches_by_position = [&](const std::size_t i) {
            if (bus.slaves[i].serial_unread() || !same_unit(found[i])) return false;
            const auto at = stored_at(i);
            return at != on_master.end() && at->serial == 0 &&
                   at->vendor_id == st->vendor_id &&
                   at->product_code == st->product_code;
        };
        std::vector<std::size_t> cleared;
        std::ranges::copy_if(
            std::views::iota(std::size_t{0}, found.size()),
            std::back_inserter(cleared),
            matches_by_position
        );
        for (const auto i: cleared)
            found[i].serial = 0;
        if (st->serial == 0 || !cleared.empty() ||
            std::ranges::count_if(rack, same_unit) != 1 ||
            std::ranges::count_if(on_master, same_unit) > 1)
            s.serial = st->serial;
    }
    assign_bus_keys(found, stored, on_master, rack);
    Found out;
    for (std::size_t i = 0; i < found.size(); i++) {
        const auto &d = bus.slaves[i];
        const auto &sts = d.status;
        const auto position = d.properties.position;
        auto s = std::move(found[i]);
        if (!has_identity(d)) {
            LOG(WARNING) << SCAN_LOG_PREFIX << "slave " << position << " on "
                         << bus.interface << " has no identity, rediscovering";
            out.rediscovery_needed = true;
            out.positions.emplace_back();
            out.unidentified.emplace(
                position,
                "Module " + std::to_string(position) + " on " + bus.name +
                    " gives no identity. Restart its power."
            );
            continue;
        }
        const auto *st = find_stored(s, stored_slaves);
        if (sts.starting || d.serial_unread()) {
            if (sts.starting)
                LOG(INFO) << SCAN_LOG_PREFIX << "slave " << position << " on "
                          << bus.interface << " is below PRE-OP, rediscovering";
            else
                LOG(WARNING) << SCAN_LOG_PREFIX << "slave " << position << " on "
                             << bus.interface << " gave no serial number ("
                             << sts.serial_error << "), rediscovering";
            out.rediscovery_needed = true;
            if (st == nullptr) {
                out.positions.emplace_back();
                if (!sts.starting)
                    out.unidentified.emplace(
                        position,
                        "Module " + std::to_string(position) + " on " + bus.name +
                            " gave no serial number (" + sts.serial_error +
                            "). Restart its power."
                    );
                continue;
            }
        }
        const auto &settings_error = settings_errors[i];
        bool pdos_kept = false;
        if (st != nullptr) {
            // The master reads nothing through the mailbox of a starting slave, so its
            // stored fields stay.
            if (sts.starting) {
                s.revision = st->revision;
                s.pdos = st->pdos;
                s.op_modes = st->op_modes;
                s.settings = st->settings;
            }
            if (!sts.serial_error.empty()) s.serial = st->serial;
            // An incomplete PDO read keeps the stored PDOs, unless the slave now holds
            // another mode.
            const bool holds_pdos = !st->pdos.inputs.empty() ||
                                    !st->pdos.outputs.empty();
            pdos_kept = !sts.starting && !sts.pdo_discovery_error.empty() &&
                        holds_pdos && same_mode(s.settings, st->settings);
            if (pdos_kept) {
                LOG(WARNING) << SCAN_LOG_PREFIX << "slave " << position << " on "
                             << bus.interface << " keeps its stored PDOs: "
                             << sts.pdo_discovery_error;
                s.pdos = st->pdos;
            }
        }
        {
            std::lock_guard lock(this->switch_mu);
            if (const auto it = this->switches.find(s.key);
                it != this->switches.end() && it->second.of(d.properties))
                s.switched_at = it->second.at;
        }
        const auto merged = st != nullptr ? merge_identity(*st, s) : s;
        s.status = slave_status(merged, d, bus.health, pdos_kept, settings_error);
        s.disabled = merged.disabled;
        out.rediscovery_needed |= !merged.disabled &&
                                  (!sts.pdo_discovery_error.empty() ||
                                   !settings_error.empty());
        out.positions.emplace_back(out.slaves.size());
        out.slaves.push_back(std::move(s));
    }
    keep_bound_pdos(out.slaves, on_master);
    return out;
}

void Scanner::on_signal(
    const synnax::channel::Channel &ch,
    const x::telem::Series &series
) {
    if (ch.name == synnax::ethercat::master::SET_CHANNEL)
        each_set<MasterResource>(series, [this](const auto &m) {
            this->masters.on_set(m);
        });
    else if (ch.name == synnax::ethercat::slave::SET_CHANNEL)
        each_set<SlaveResource>(series, [this](const SlaveResource &s) {
            const auto before = this->slaves.get(this->slave_store.match_key(s));
            this->slaves.on_set(s);
            if (s.rack != this->task.rack) return;
            // A slave that a scan just created is not tracked by its key yet.
            const bool was_disabled = before.has_value() && before->disabled;
            if (s.disabled != was_disabled) this->set_enabled_status(s);
        });
    else if (ch.name == synnax::ethercat::master::DELETE_CHANNEL)
        for (const auto &key: series.uuids())
            this->masters.on_delete(key);
    else if (ch.name == synnax::ethercat::slave::DELETE_CHANNEL)
        for (const auto &key: series.uuids())
            this->slaves.on_delete(key);
    else
        throw std::invalid_argument("unknown EtherCAT signal channel " + ch.name);
}

void Scanner::set_enabled_status(const SlaveResource &s) const {
    // The write replaces the whole status, so it keeps the connected flag of the last
    // scan.
    const auto [stored, stored_err] = this->ctx->client->statuses.retrieve_by_owner<
        synnax::ethercat::slave::StatusDetails>(
        synnax::ethercat::slave::resource_id(s.key)
    );
    const bool connected = !stored_err && stored.details.connected;
    SlaveStatus status{
        .name = s.name,
        .variant = s.disabled ? synnax::status::VARIANT_DISABLED
                              : synnax::status::VARIANT_SUCCESS,
        .message = s.disabled ? "Device disabled" : "Device enabled",
        .details = {.rack = s.rack, .slave = s.key, .connected = connected},
        .owner = synnax::ethercat::slave::resource_id(s.key),
    };
    if (const auto err = this->ctx->client->statuses.set(status))
        LOG(WARNING) << SCAN_LOG_PREFIX << "failed to update slave status: " << err;
}

bool Scanner::exec(
    synnax::task::Command &cmd,
    const synnax::task::Task &,
    const std::shared_ptr<task::Context> &
) {
    if (cmd.type == TEST_INTERFACE_CMD_TYPE) {
        this->test_interface(cmd);
        return true;
    }
    if (cmd.type == SET_STANDALONE_CMD_TYPE) {
        this->set_standalone(cmd);
        return true;
    }
    if (cmd.type == DISABLE_DEWESOFT_FILTER_CMD_TYPE) {
        this->disable_dewesoft_filter(cmd);
        return true;
    }
    return false;
}

std::optional<x::json::json::object_t> Scanner::status_data() const {
    std::lock_guard lock(this->mu);
    if (this->filtered.empty()) return std::nullopt;
    return x::json::json::object_t{{"filtered", this->filtered}};
}

synnax::task::Status Scanner::command_status(const synnax::task::Command &cmd) const {
    return synnax::task::Status{
        .name = this->task.name,
        .variant = synnax::status::VARIANT_ERROR,
        .details =
            synnax::task::StatusDetails{
                .running = true,
                .cmd = cmd.key,
                .config_hash = this->task.config_hash,
            },
        .owner = synnax::task::resource_id(this->task.key),
    };
}

void Scanner::disable_dewesoft_filter(const synnax::task::Command &cmd) {
    auto task_status = this->command_status(cmd);
    task_status.message = "Failed to turn off the DewesoftX filter";
    std::vector<std::string> interfaces;
    {
        std::lock_guard lock(this->mu);
        interfaces = this->filtered;
    }
    if (interfaces.empty())
        task_status.description = "The DewesoftX filter blocks no adapter.";
    else if (const auto err = this->disable_filter(interfaces)) {
        task_status.description = err.data();
        task_status.details.data = this->status_data();
    } else {
        {
            std::lock_guard lock(this->mu);
            this->filtered.clear();
            this->turned_off = std::move(interfaces);
        }
        task_status.variant = synnax::status::VARIANT_SUCCESS;
        task_status.message = "Started to turn off the DewesoftX filter";
        task_status.description = "If Windows asks for administrator access on the "
                                  "computer that runs the Driver, click Yes. Synnax "
                                  "looks for modules on the adapter again within a "
                                  "few scans.";
    }
    this->ctx->set_status(task_status);
}

void Scanner::test_interface(const synnax::task::Command &cmd) const {
    x::json::Parser parser(cmd.args);
    TestInterfaceArgs args(parser);

    auto task_status = this->command_status(cmd);

    if (!parser.ok()) {
        LOG(WARNING) << SCAN_LOG_PREFIX << "test_interface: failed to parse command";
        task_status.message = "Failed to parse test command";
        task_status.description = common::config_err_description(parser.error());
        task_status.details.data = parser.error_json();
        this->ctx->set_status(task_status);
        return;
    }

    VLOG(1) << SCAN_LOG_PREFIX << "testing interface " << args.interface;
    auto [engine, err] = this->pool->acquire(args.interface);
    std::vector<slave::DiscoveryResult> slaves;
    if (!err) std::tie(slaves, err) = engine->discover();
    if (err) {
        VLOG(1) << SCAN_LOG_PREFIX << "test_interface failed for "
                << args.interface << ": " << err.message();
        task_status.message = "Failed to probe interface";
        task_status.description = errors::sentence(err.data());
        this->ctx->set_status(task_status);
        return;
    }

    VLOG(1) << SCAN_LOG_PREFIX << "test_interface: found " << slaves.size()
            << " slaves on " << args.interface;
    task_status.variant = synnax::status::VARIANT_SUCCESS;
    task_status.message = "Found " + std::to_string(slaves.size()) + " modules on " +
                          engine->name();
    this->ctx->set_status(task_status);
}

void Scanner::set_standalone(const synnax::task::Command &cmd) {
    x::json::Parser parser(cmd.args);
    const SetStandaloneArgs args(parser);
    auto task_status = this->command_status(cmd);
    const auto fail = [&](const std::string &description) {
        task_status.message = "Failed to switch the device";
        task_status.description = errors::sentence(description);
        this->ctx->set_status(task_status);
    };
    if (!parser.ok()) {
        task_status.details.data = parser.error_json();
        fail(common::config_err_description(parser.error()));
        return;
    }
    const auto &client = this->ctx->client->ethercat;
    const auto [dev, dev_err] = client.slaves.retrieve(args.device);
    if (dev_err) {
        fail(dev_err.message());
        return;
    }
    const auto [m, m_err] = client.masters.retrieve(dev.master);
    if (m_err) {
        fail(m_err.message());
        return;
    }
    auto found = properties(dev, m);
    if (!found) {
        fail("module " + dev.name + " is not on the bus of " + m.name);
        return;
    }
    auto &saved = *found;
    saved.config = ethercat::config(dev);
    const auto [engine, engine_err] = this->pool->acquire(saved.network);
    if (engine_err) {
        fail(engine_err.data());
        return;
    }
    std::vector<slave::StartupParameter> written;
    uint16_t position = 0;
    uint64_t serial = 0;
    std::string network;
    std::pair<uint16_t, uint8_t> mode_object;
    const auto err = engine->configure(
        saved,
        [&](const slave::DiscoveryResult &found)
            -> std::pair<std::vector<slave::StartupParameter>, x::errors::Error> {
            const auto &props = found.properties;
            position = props.position;
            serial = props.serial;
            network = props.network;
            if (!props.settings || !props.settings->contains("mode"))
                return {
                    {},
                    x::errors::Error(
                        errors::SLAVE_CONFIG_ERROR,
                        "Synnax does not know how to switch this device."
                    )
                };
            std::vector<slave::StartupParameter> parameters;
            x::json::Parser mode(props.settings->at("mode"));
            mode_object = {
                mode.field<uint16_t>("index"),
                mode.field<uint8_t>("sub_index"),
            };
            mode.iter("switch", [&parameters](x::json::Parser &param) {
                parameters.push_back(slave::StartupParameter::parse(param));
            });
            if (!mode.ok())
                return {
                    {},
                    x::errors::Error(
                        errors::SLAVE_CONFIG_ERROR,
                        common::config_err_description(mode.error())
                    )
                };
            written = parameters;
            return {std::move(parameters), x::errors::NIL};
        }
    );
    if (written.empty()) {
        if (err) {
            fail(err.data());
            return;
        }
        task_status.variant = synnax::status::VARIANT_SUCCESS;
        task_status.message = "Switched " + dev.name + " to Synnax only";
        task_status.description = std::format(
            "The device in slot {} already runs Synnax only.",
            position
        );
        this->ctx->set_status(task_status);
        return;
    }
    const auto sets_mode = [&mode_object](const slave::StartupParameter &p) {
        return std::pair{p.index, p.sub_index} == mode_object;
    };
    const auto mode = std::ranges::find_if(written, sets_mode);
    if (mode == written.end()) {
        fail(err ? err.data() : "the switch does not set the mode of the device");
        return;
    }
    const auto [held, held_err] = engine->read(position, mode->index, mode->sub_index);
    if (held_err || static_cast<double>(held) != mode->value) {
        if (err)
            fail(err.data());
        else if (held_err)
            fail(held_err.data());
        else
            fail(std::format("the device holds mode {} after the switch", held));
        return;
    }
    {
        std::lock_guard lock(this->switch_mu);
        this->switches[dev.key] = {
            .at = x::telem::Timestamp::now(),
            .serial = serial,
            .network = network,
            .position = position,
        };
    }
    // configure also returns the error of its scan after the write.
    if (err.matches(errors::STARTUP_PARAMETER_REJECTED)) {
        task_status.variant = synnax::status::VARIANT_WARNING;
        task_status.message = "Switched " + dev.name +
                              " to Synnax until a power restart";
        task_status.description = std::format(
            "The device in slot {} did not save the switch, so it goes back to its "
            "saved mode when its power restarts. {}",
            position,
            errors::sentence(err.data())
        );
        this->ctx->set_status(task_status);
        return;
    }
    // A save can outlast the write timeout, so no response leaves the save unknown.
    if (err.matches(errors::STARTUP_PARAMETER_ERROR)) {
        task_status.variant = synnax::status::VARIANT_WARNING;
        task_status.message = "Switched " + dev.name +
                              " to Synnax with no confirmed save";
        task_status.description = std::format(
            "The device in slot {} did not confirm the save of the switch, so it can "
            "go back to its saved mode when its power restarts. {}",
            position,
            errors::sentence(err.data())
        );
        this->ctx->set_status(task_status);
        return;
    }
    // The other parameters save the mode. What a save object reads after a save
    // differs by device, so the Driver only logs it.
    if (VLOG_IS_ON(1))
        for (const auto &save: written) {
            if (sets_mode(save)) continue;
            const auto [flag, flag_err] = engine->read(
                position,
                save.index,
                save.sub_index
            );
            VLOG(1) << SCAN_LOG_PREFIX << dev.name << " reads "
                    << (flag_err ? flag_err.data() : std::to_string(flag)) << " at "
                    << save.to_string() << " after the switch";
        }
    // configure discovered the slave again, with the entries of its new mode.
    const auto [slaves, discover_err] = engine->discover();
    const auto after = std::ranges::find(
        slaves,
        position,
        [](const slave::DiscoveryResult &s) { return s.properties.position; }
    );
    task_status.variant = synnax::status::VARIANT_SUCCESS;
    task_status.message = "Switched " + dev.name + " to Synnax only";
    const bool restart = err || discover_err || after == slaves.end() ||
                         !after->status.settings_error.empty() ||
                         !marks_entries(after->properties) ||
                         !after->properties.only_reader().empty();
    task_status.description = restart
                                ? std::format(
                                      "Restart the power of the device in slot {} to "
                                      "finish.",
                                      position
                                  )
                                : std::format(
                                      "The device in slot {} runs Synnax only now.",
                                      position
                                  );
    this->ctx->set_status(task_status);
}
}
