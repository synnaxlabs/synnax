// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <chrono>
#include <cstdint>
#include <functional>
#include <map>
#include <optional>
#include <set>
#include <span>
#include <string>
#include <tuple>
#include <utility>
#include <vector>

#include "x/cpp/loop/loop.h"
#include "x/cpp/telem/telem.h"

#include "driver/ethercat/errors/errors.h"
#include "driver/ethercat/igh/api.h"
#include "driver/ethercat/igh/ecrt.h"
#include "driver/ethercat/master/dc.h"
#include "driver/ethercat/master/master.h"
#include "driver/ethercat/pdo/pdo.h"
#include "driver/ethercat/slave/slave.h"

namespace driver::ethercat::igh {
/// @brief the most startup parameters that Master::write adds to one slave on a running
/// bus. IgH writes each again at every restart of the slave.
constexpr size_t RUNNING_ADDITION_LIMIT = 64;

/// @brief how the IgH master waits for its slaves.
struct Config {
    /// @brief how long a slave that was below PRE-OP at the scan gets to reach PRE-OP
    /// before activation, enabled or not. The default is the PreopTimeout of the ESI
    /// files.
    x::telem::TimeSpan pre_op_timeout = x::telem::SECOND * 2;
    /// @brief how long the slaves get, after activation or after the latest slave
    /// reached OP, for another slave to reach OP. IgH moves the slaves to OP one at a
    /// time, and some take up to 9 s.
    x::telem::TimeSpan op_timeout = x::telem::SECOND * 10;
    /// @brief the host clock that the master waits on.
    x::loop::HostClock clock;
};

/// @brief IgH EtherLab implementation of the Master interface.
class Master final : public master::Master {
    /// @brief API wrapper for dynamic library loading.
    std::shared_ptr<API> api;
    /// @brief IgH master index (typically 0, configured in /etc/ethercat.conf).
    unsigned int master_index;
    /// @brief how long the master waits for the slaves.
    Config cfg;

    // Non-owning pointers managed by IgH kernel module via ecrt_release_master().

    /// @brief IgH master handle from ecrt_open_master().
    ec_master_t *ec_master;

    /// @brief the process data of one enabled slave. Its own domain gives the working
    /// counter of the slave alone.
    struct Domain {
        uint16_t position = 0;
        ec_domain_t *handle = nullptr;
        ec_slave_config_t *config = nullptr;
        /// @brief the domain memory, valid only after activation.
        uint8_t *data = nullptr;
        /// @brief where the domain starts in the inputs and outputs.
        size_t offset = 0;
        size_t size = 0;
        master::WorkingCounterShare share;
        /// @brief whether the latest receive() found the full working counter.
        bool complete = false;
        /// @brief whether the latest send() left the domain out, since IgH reported
        /// the slave below SAFE-OP.
        bool skipped = false;

        /// @brief returns where the domain ends in the inputs and outputs.
        [[nodiscard]] size_t end() const { return this->offset + this->size; }
    };
    /// @brief the domain of each enabled slave with process data, in position order.
    std::vector<Domain> domains;
    /// @brief a copy of each domain that the latest receive() processed, as the image
    /// inputs.
    std::vector<uint8_t> inputs;
    /// @brief the image outputs, which send() copies to each domain that it queues.
    std::vector<uint8_t> outputs;
    /// @brief cached slave information populated during initialization.
    std::vector<slave::DiscoveryResult> cached_slaves;
    /// @brief the positions of the slaves whose CoE dictionary IgH reads.
    std::set<uint16_t> dictionaries;
    /// @brief the configuration of each enabled slave, in position order.
    std::vector<std::pair<uint16_t, ec_slave_config_t *>> slave_configs;
    /// @brief the last value that IgH writes to each object when its slave restarts,
    /// by position, index, and sub-index.
    std::map<std::tuple<uint16_t, uint16_t, uint8_t>, std::vector<uint8_t>>
        startup_values;
    /// @brief how many startup parameters write() added to each slave on the running
    /// bus, by position.
    std::map<uint16_t, size_t> running_additions;
    /// @brief whether the master has been initialized.
    bool initialized;
    /// @brief whether the master has been activated.
    bool activated;
    /// @brief what shortfall() returns.
    std::optional<uint32_t> latest_shortfall;
    /// @brief what inputless() returns.
    std::vector<uint16_t> latest_inputless;
    /// @brief what the latest check() returned.
    std::vector<slave::Health> latest_health;
    /// @brief what the latest receive() returns.
    x::errors::Error received;
    /// @brief the position of the first slave with a distributed clock, which IgH makes
    /// the reference clock.
    std::optional<uint16_t> reference_clock;
    /// @brief the DC registers of each enabled slave in a DC mode.
    std::vector<master::DCSetup> dc_setups;
    /// @brief what to add to a steady time in nanoseconds to get the application time:
    /// the host time in nanoseconds since master::DC_EPOCH.
    int64_t app_offset = 0;
    /// @brief the application time of the latest send().
    uint64_t sent_at = 0;
    /// @brief whether IgH aligned the slave clocks to the application time.
    bool clocks_aligned = false;
    /// @brief what dc_time() returns.
    std::optional<x::telem::Timestamp> latest_dc;
    /// @brief whether the latest check() found a slave with its AL error flag set.
    bool faulted = false;
    /// @brief the resets that recover() asked for since check() last found every slave
    /// in OP.
    size_t resets = 0;
    /// @brief when recover() can ask for the next reset.
    std::chrono::steady_clock::time_point next_reset;

public:
    /// @brief constructs an IgH master with the given API and master index.
    explicit Master(
        std::shared_ptr<API> api,
        unsigned int master_index = 0,
        Config cfg = {}
    );

    ~Master() override;

    Master(const Master &) = delete;
    Master &operator=(const Master &) = delete;

    /// @brief returns the key of the master, such as "igh:0".
    [[nodiscard]] std::string name() const override {
        return "igh:" + std::to_string(this->master_index);
    }

    /// @brief does what master::Master::scan does, but leaves the master unreserved, so
    /// IgH keeps scanning the bus and changed() sees the slaves that come and go. Waits
    /// up to 10 s for a scan that IgH runs. Returns errors::NO_SLAVES_FOUND when no
    /// slave answers.
    std::pair<std::vector<slave::DiscoveryResult>, x::errors::Error> scan() override;

    /// @brief does what master::Master::changed does, and also reports a change while
    /// IgH scans the bus.
    std::pair<master::Change, x::errors::Error> changed() override;

    [[nodiscard]] bool restarts_visible() const override { return false; }

    /// @brief does what master::Master::activate does, and keeps the reference clock on
    /// the host clock. It reserves the master, then returns errors::ACTIVATION_ERROR
    /// when another program reserved it, no network port is attached to it, or the
    /// slaves changed since the scan. It refuses a used slave with no identity as the
    /// SOEM master does. Also returns errors::SLAVE_CONFIG_ERROR when a slave whose
    /// SYNC0 events mark data has a SYNC1 shift that is not a whole number of SYNC0
    /// cycles, since IgH would start its SYNC0 events off the grid. The IgH master
    /// moves the slaves to OP on its own, so a slave below OP with its AL error flag
    /// set counts as a refusal. Once every slave below OP has the flag, the master
    /// tries them once more with a reset, then returns the refusals without waiting for
    /// Config::op_timeout.
    master::Activation activate(
        const master::Plan &plan,
        const std::function<void(const master::Image &)> &start_cycle
    ) override;

    void deactivate() override;

    const x::errors::Error &receive() override;

    x::errors::Error send() override;

    /// @brief reports each configured slave. While IgH scans the bus again, which it
    /// does when a slave loses power, it reads no slave state. A slave whose domain
    /// still answers then keeps the health of the previous check(), and so does a slave
    /// with no domain, which gives no other sign.
    std::vector<slave::Health> check(const x::breaker::Breaker &breaker) override;

    /// @brief resets the master when the latest check() found a slave with its AL error
    /// flag set, since IgH configures such a slave again only after a reset. It brings
    /// the other slaves back to OP by itself. The resets back off until a check() finds
    /// every slave in OP. Does not block.
    /// @returns false.
    bool recover(const x::breaker::Breaker &breaker) override;

    /// @brief does what master::Master::write does. On a running bus, it writes only
    /// the parameters that the slave does not hold, and adds each parameter to the
    /// startup parameters of the slave unless IgH already ends them with its value.
    /// @returns errors::SETTING_CONFLICT when the slave has no configuration, already
    /// has RUNNING_ADDITION_LIMIT parameters added on the running bus, or IgH refuses
    /// to add one. After a refusal, the slave holds its old value again.
    /// errors::STARTUP_PARAMETER_ERROR when the slave rejects or fails to read one.
    x::errors::Error write(
        uint16_t position,
        const std::vector<slave::StartupParameter> &parameters
    ) override;

    std::pair<uint32_t, x::errors::Error>
    read(uint16_t position, uint16_t index, uint8_t sub_index) override;

    [[nodiscard]] std::optional<uint32_t> shortfall() const override {
        return this->latest_shortfall;
    }

    /// @brief returns the slaves whose domain gave no working counter in the latest
    /// receive(), or none when no slave answered. A slave with only outputs counts too,
    /// so that the engine can explain its share of the shortfall.
    [[nodiscard]] std::span<const uint16_t> inputless() const override {
        return this->latest_inputless;
    }

    /// @brief does what master::Master::dc_time does, but returns nullopt when no slave
    /// runs a DC mode, until a slave gives a working counter, since IgH aligns the
    /// slave clocks to the host clock only after activation, and for a frame that
    /// carried no time.
    [[nodiscard]] std::optional<x::telem::Timestamp> dc_time() const override {
        return this->latest_dc;
    }

private:
    /// @brief opens the master and reads each slave on the bus.
    x::errors::Error initialize();

    /// @brief names the entries of each slave from the CoE dictionary that IgH read
    /// from it. IgH reads the dictionaries in the background after its scan, so a later
    /// call can name more entries. Makes no bus traffic.
    void read_dictionaries();

    /// @brief returns the application time now.
    [[nodiscard]] uint64_t app_time() const;

    /// @brief waits until every enabled slave reaches OP, until no slave reaches OP for
    /// Config::op_timeout, or until the cancel of plan stops. Reports each slave that
    /// reaches OP to the progress of plan.
    /// @returns errors::STATE_CHANGE_REFUSED with the refusals when every slave below
    /// OP still has its AL error flag set after a reset, or when one has it at
    /// Config::op_timeout. errors::STATE_CHANGE_ERROR when none has it at the timeout.
    /// x::errors::CANCELLED once the cancel of plan stops.
    master::Activation wait_for_op(const master::Plan &plan);

    /// @brief reads the CoE objects of each starting slave that has reached PRE-OP.
    /// Returns how many slaves are still starting.
    size_t read_started();

    /// @brief waits up to Config::pre_op_timeout for each slave that was starting at
    /// the scan to reach PRE-OP, and reads its CoE objects once it does.
    void read_starting();

    /// @brief waits until IgH has read the CoE dictionary of each of slaves, as IgH
    /// lets an SDO transfer use the mailbox of a slave while it reads the dictionary.
    /// Stops waiting once IgH reads no more of the dictionaries for 5 s.
    void await_dictionaries(const std::vector<slave::DiscoveryResult *> &slaves);

    /// @brief reads the CoE serial number and the settings of each of slaves once IgH
    /// has read their dictionaries.
    void read_coe(const std::vector<slave::DiscoveryResult *> &slaves);

    /// @brief returns true when every slave at positions has its AL error flag set.
    [[nodiscard]] bool refusing(const std::vector<uint16_t> &positions) const;

    /// @brief builds the activation for the slaves at pending that are still below OP,
    /// or returns no error when all of them reached OP since the last poll. timed_out
    /// tells whether the wait reached Config::op_timeout.
    master::Activation op_error(const std::vector<uint16_t> &pending, bool timed_out);

    /// @brief reads the PDO layout a slave holds after its startup parameters, since a
    /// parameter can change it, and makes that layout the slave's config and cached
    /// layout.
    x::errors::Error configure_assigned_pdos(uint16_t position, ec_slave_config_t *sc);

    /// @brief registers every PDO entry that a slave maps in a new domain of the slave,
    /// recording in image the offset of each entry or the reason the master rejected
    /// it.
    /// @returns errors::ACTIVATION_ERROR when IgH fails to create the domain.
    x::errors::Error register_pdo_entries(
        const slave::Properties &slave,
        ec_slave_config_t *sc,
        master::Image &image
    );

    /// @brief returns true when the slave at position has a domain that gave no working
    /// counter in the latest receive().
    [[nodiscard]] bool silent(uint16_t position) const;

    /// @brief writes data to the object of param on the slave with a direct SDO
    /// download.
    /// @returns errors::STARTUP_PARAMETER_ERROR with the abort reason when the slave
    /// rejects it.
    x::errors::Error download(
        const slave::Properties &slave,
        const slave::StartupParameter &param,
        std::span<const uint8_t> data
    );

    /// @brief writes a slave's startup parameters and adds them to its config, so the
    /// master writes them again at each move to SAFE-OP.
    x::errors::Error add_startup_parameters(
        const slave::Properties &slave,
        ec_slave_config_t *sc,
        const std::vector<slave::StartupParameter> &parameters
    );

    /// @brief appends the PDO entries that IgH scanned for a sync manager of a slave.
    /// Returns PDO_DISCOVERY_ERROR when IgH fails to give a part of the layout.
    x::errors::Error append_scanned_pdos(slave::Properties &props, uint8_t sync_index);
};

/// @brief IgH-based implementation of master::Manager.
class Manager final : public master::Manager {
    std::shared_ptr<API> api;

public:
    /// @brief creates a manager whose masters make their IgH calls through api.
    explicit Manager(std::shared_ptr<API> api): api(std::move(api)) {}

    /// @brief opens the IgH manager.
    /// @returns errors::MASTER_INIT_ERROR when the IgH device is missing, or the error
    /// of loading the IgH library.
    static std::pair<std::unique_ptr<Manager>, x::errors::Error> open();

    [[nodiscard]] std::vector<master::Info> enumerate() override;

    [[nodiscard]] std::pair<std::shared_ptr<master::Master>, x::errors::Error>
    create(const std::string &key) override;
};

}
