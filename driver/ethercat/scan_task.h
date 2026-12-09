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
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <set>
#include <string>
#include <unordered_map>
#include <utility>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/device/device.h"
#include "client/cpp/ethercat/slave/slave.h"
#include "client/cpp/task/task.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/series.h"
#include "x/cpp/telem/telem.h"

#include "driver/common/scan_task.h"
#include "driver/common/sync.h"
#include "driver/ethercat/ethercat.h"
#include "driver/ethercat/slave/slave.h"
#include "driver/ethercat/store.h"
#include "driver/task/task.h"

namespace driver::ethercat {

/// @brief log prefix for scan task messages.
const std::string SCAN_LOG_PREFIX = "[ethercat.scan_task] ";

/// @brief command type for testing a master.
const std::string TEST_INTERFACE_CMD_TYPE = "test_interface";

/// @brief command type for switching a slave to standalone mode, in which only Synnax
/// sets it up and reads its data. The slave changes after a power restart.
const std::string SET_STANDALONE_CMD_TYPE = "set_standalone";

/// @brief command type for turning off the DewesoftX "EthercatDAQ Filter" on each
/// interface whose replies the last scan found it blocks.
const std::string DISABLE_DEWESOFT_FILTER_CMD_TYPE = "disable_dewesoft_filter";

/// @brief turns off the DewesoftX filter on the adapters of the interfaces.
using DisableFilter = std::function<x::errors::Error(const std::vector<std::string> &)>;

/// @brief configuration for the EtherCAT scan task.
struct ScanTaskConfig : common::ScanTaskConfig {
    ScanTaskConfig() = default;

    explicit ScanTaskConfig(x::json::Parser &cfg): common::ScanTaskConfig(cfg) {}
};

/// @brief arguments for the test_interface command.
struct TestInterfaceArgs {
    /// @brief master key to test (e.g., "igh:0" or "eth0").
    std::string interface;

    explicit TestInterfaceArgs(x::json::Parser &parser):
        interface(parser.field<std::string>("interface")) {}
};

/// @brief arguments for the set_standalone command.
struct SetStandaloneArgs {
    /// @brief key of the slave to switch.
    synnax::ethercat::slave::Key device;

    explicit SetStandaloneArgs(x::json::Parser &parser):
        device(parser.field<synnax::ethercat::slave::Key>("device")) {}
};

/// @brief scanner implementation for EtherCAT device discovery.
class Scanner final : public common::Scanner {
public:
    Scanner(
        std::shared_ptr<task::Context> ctx,
        synnax::task::Task task,
        ScanTaskConfig cfg,
        std::shared_ptr<engine::Pool> pool,
        DisableFilter disable_filter
    );

    /// @brief returns scanner configuration for common::ScanTask.
    [[nodiscard]] common::ScannerConfig config() const override;

    /// @brief finds the masters and slaves of the rack and saves them. It returns no
    /// devices, as it saves them itself. Returns common::PARTIAL_SCAN_ERROR, naming
    /// each interface it could not scan or whose replies a filter blocks, after it
    /// saves the slaves of the others.
    std::pair<std::vector<synnax::device::Device>, x::errors::Error>
    scan(const common::ScannerContext &ctx) override;

    /// @brief returns the interfaces whose replies the last scan found the DewesoftX
    /// filter blocks, as "filtered", or std::nullopt when it found none.
    [[nodiscard]] std::optional<x::json::json::object_t> status_data() const override;

    /// @brief handles EtherCAT-specific commands.
    bool exec(
        synnax::task::Command &cmd,
        const synnax::task::Task &task,
        const std::shared_ptr<task::Context> &ctx
    ) override;

    /// @brief tracks the masters and slaves that the series on ch sets or deletes, and
    /// sets the status of a slave that a user enabled or disabled.
    /// @throws std::invalid_argument when ch is not a signal of config().
    void on_signal(
        const synnax::channel::Channel &ch,
        const x::telem::Series &series
    ) override;

private:
    std::shared_ptr<task::Context> ctx;
    synnax::task::Task task;
    ScanTaskConfig cfg;
    std::shared_ptr<engine::Pool> pool;
    DisableFilter disable_filter;
    common::Sync<MasterResource> masters;
    common::Sync<SlaveResource> slaves;
    /// @brief writes the bus order of each master.
    MasterStore master_store;
    /// @brief gives the match key of each slave in slaves.
    SlaveStore slave_store;
    mutable std::mutex mu;
    /// @brief the interfaces whose replies the last scan found the DewesoftX filter
    /// blocks. Guarded by mu.
    std::vector<std::string> filtered;
    /// @brief the interfaces whose filter a command started to turn off since the last
    /// scan. Guarded by mu.
    std::vector<std::string> turned_off;
    /// @brief when to probe again an interface that had no slaves.
    struct Probe {
        /// @brief the scan count at which to probe the interface.
        size_t due = 0;
        /// @brief why the interface had no slaves, which each scan reports until the
        /// next probe, or empty when there is nothing for the user to fix.
        std::string failure;
    };
    /// @brief the next probe of each interface that had no slaves.
    std::unordered_map<std::string, Probe> next_probes;
    /// @brief the scan count at which to discover again each interface with an enabled
    /// slave whose PDO discovery failed.
    std::unordered_map<std::string, size_t> next_rediscoveries;
    /// @brief the slaves on one interface that the scan cannot add: those with no
    /// identity, and those with an unread serial number and no stored device.
    struct Unidentified {
        /// @brief the positions of the slaves unidentified at the last rediscovery.
        std::set<uint16_t> seen;
        /// @brief the failure of each slave unidentified at each of the last two
        /// rediscoveries. A restart clears by the next rediscovery, so only these are
        /// reported.
        std::map<uint16_t, std::string> reported;
    };
    /// @brief the unidentified slaves on each interface.
    std::unordered_map<std::string, Unidentified> unidentified;
    /// @brief a switch to Synnax only of a module.
    struct Switch {
        x::telem::TimeStamp at;
        uint64_t serial = 0;
        std::string network;
        uint16_t position = 0;

        /// @brief whether the switch is of the module with props. A module with no
        /// serial number is known by its slot.
        [[nodiscard]] bool of(const slave::Properties &props) const {
            if (props.serial != this->serial) return false;
            return this->serial != 0 ||
                   (props.network == this->network && props.position == this->position);
        }
    };
    /// @brief guards switches, which set_standalone() writes while a scan reads it.
    mutable std::mutex switch_mu;
    /// @brief the last switch of each slave, keyed by slave key. Each scan writes its
    /// time to the slave while the slave holds the switched module, so that the scan is
    /// its only writer.
    std::unordered_map<synnax::ethercat::slave::Key, Switch> switches;

    /// @brief a bus that a scan found slaves on.
    struct Bus {
        /// @brief the interface of the master, such as eth0.
        std::string interface;
        /// @brief the name of the network that the user knows, such as "Ethernet 2".
        std::string name;
        /// @brief the slaves on the bus, in bus order.
        std::vector<slave::DiscoveryResult> slaves;
        /// @brief the live condition of each enabled slave while a task runs the bus.
        std::vector<slave::Health> health;
        /// @brief whether the scan discovered the bus again.
        bool rediscover = false;
        /// @brief whether a rediscovery of the bus was due at a later scan.
        bool scheduled = false;
    };

    /// @brief the slaves that a scan saves for one bus.
    struct Found {
        /// @brief the slaves to save, with their keys and statuses.
        std::vector<SlaveResource> slaves;
        /// @brief the index in slaves of the slave at each bus position, or none for a
        /// slave that the scan left out.
        std::vector<std::optional<std::size_t>> positions;
        /// @brief why the scan left out each slave that it cannot add, by position.
        std::map<uint16_t, std::string> unidentified;
        /// @brief whether an enabled slave needs another discovery.
        bool rediscovery_needed = false;
    };

    /// @brief returns the slaves of bus on the master stored. found holds the slave at
    /// each position with the fields of a new slave, settings_errors the error of the
    /// settings read of each one, stored_slaves the stored slaves of the rack, and rack
    /// the found slaves of each bus on the rack.
    [[nodiscard]] Found found_slaves(
        const Bus &bus,
        std::vector<SlaveResource> found,
        const std::vector<std::string> &settings_errors,
        const MasterResource &stored,
        const std::vector<SlaveResource> &stored_slaves,
        const std::vector<SlaveResource> &rack
    ) const;

    /// @brief writes the status of s after a user enables or disables it, and keeps
    /// whether the last scan found it.
    void set_enabled_status(const SlaveResource &s) const;

    /// @brief handles the test_interface command.
    void test_interface(const synnax::task::Command &cmd) const;

    /// @brief handles the set_standalone command.
    void set_standalone(const synnax::task::Command &cmd);

    /// @brief handles the disable_dewesoft_filter command. A failed reply keeps the
    /// filtered interfaces in its data, so the user can try again. After a successful
    /// start, scans report no filter on the interfaces until their next probe.
    void disable_dewesoft_filter(const synnax::task::Command &cmd);

    /// @brief returns an error status that answers cmd.
    [[nodiscard]] synnax::task::Status
    command_status(const synnax::task::Command &cmd) const;
};

}
