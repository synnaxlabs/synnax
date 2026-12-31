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
#include <chrono>
#include <condition_variable>
#include <cstring>
#include <deque>
#include <functional>
#include <map>
#include <mutex>
#include <optional>
#include <ranges>
#include <set>
#include <span>
#include <stdexcept>
#include <string>
#include <tuple>
#include <unordered_map>
#include <utility>
#include <vector>

#include "x/cpp/loop/loop.h"

#include "driver/ethercat/coe/coe.h"
#include "driver/ethercat/errors/errors.h"
#include "driver/ethercat/master/master.h"

namespace driver::ethercat::testutil {
/// @brief the SDO abort code of a read of an object that the slave does not have.
constexpr uint32_t OBJECT_MISSING_ABORT = 0x06020000;
/// @brief an in-memory master. Inputs set by a test reach the process image on the next
/// receive(), and outputs become visible to get_output() on the next send(), as they
/// would on a real bus.
class Master final : public master::Master {
    std::vector<slave::DiscoveryResult> slave_list;
    /// @brief what scan() found, which it returns again until deactivate().
    std::vector<slave::DiscoveryResult> scanned;
    /// @brief why the serial number read of each slave fails in the next new scan only.
    std::map<uint16_t, std::string> next_serial_errors;
    /// @brief the AL status text of each faulted slave.
    std::unordered_map<uint16_t, std::string> faults;
    /// @brief why the master could not restore the distributed clock of each slave.
    std::unordered_map<uint16_t, std::string> dc_restore_errors;
    /// @brief why each slave rejected a startup parameter.
    std::unordered_map<uint16_t, std::string> startup_errors;
    std::set<uint16_t> lost_slaves;
    master::Plan latest_plan;
    /// @brief why each slave that refuse() names refuses its state.
    std::map<uint16_t, slave::Refusal> refusing;
    /// @brief the number of starts left that each slave refuses, keyed by position. A
    /// slave in refusing and not here refuses every start.
    std::map<uint16_t, size_t> refusals_left;
    /// @brief the positions that changed() reports as restarted until the next scan.
    std::set<uint16_t> restarted;
    /// @brief whether restarts_visible() returns false.
    bool restarts_hidden = false;
    std::optional<x::telem::TimeSpan> dc_step;
    std::vector<dc::Registers> syncs;
    std::optional<uint16_t> reference_clock;
    /// @brief how many times as fast as the host clock the distributed clock runs, or
    /// nullopt when it does not follow the host clock.
    std::optional<double> host_dc_rate;
    /// @brief the host time at which the distributed clock read master::DC_EPOCH.
    std::optional<x::telem::Timestamp> host_dc_start;
    x::telem::Timestamp last_sent;
    /// @brief a frame that send() sent and no receive() took.
    struct Frame {
        x::telem::Timestamp sent_at;
        /// @brief whether the frame comes back a cycle late.
        bool late = false;
    };
    /// @brief the frames in flight, oldest first.
    std::deque<Frame> frames;
    /// @brief whether the next frame sent comes back a cycle late.
    bool hold_next{false};
    x::telem::Timestamp dc_now;
    pdo::Offsets pdo_offset_cache;
    /// @brief the working counter share of each slave in the latest activation.
    std::map<uint16_t, master::WorkingCounterShare> shares;
    /// @brief the shortfall of each cycle that set_shortfall() sets.
    std::optional<uint32_t> cycle_shortfall;
    /// @brief what shortfall() returns.
    std::optional<uint32_t> latest_shortfall;
    /// @brief what the latest receive() returns.
    x::errors::Error received;
    /// @brief what inputless() returns.
    std::vector<uint16_t> latest_inputless;
    bool initialized{false};
    bool activated{false};
    mutable std::mutex mu;

    x::errors::Error inject_scan_err;
    x::errors::Error inject_activate_err;
    x::errors::Error inject_state_change_err;
    x::errors::Error inject_receive_err;
    x::errors::Error inject_write_err;
    /// @brief the parameters of each write(), in order.
    std::vector<std::pair<uint16_t, std::vector<slave::StartupParameter>>> writes;

    std::unordered_map<uint16_t, slave::State> state_transition_failures;
    /// @brief the value of each object that set_object() or write() gave, by position,
    /// index, and sub-index.
    std::map<std::tuple<uint16_t, uint16_t, uint8_t>, uint32_t> objects;
    /// @brief the error of each write to an object, by index and sub-index.
    std::map<std::pair<uint16_t, uint8_t>, x::errors::Error> write_failures;
    /// @brief the slave that the next write that succeeds replaces, by position.
    std::optional<std::pair<uint16_t, slave::Properties>> replacement;
    /// @brief the objects whose writes the slave answers but does not take, by index
    /// and sub-index.
    std::set<std::pair<uint16_t, uint8_t>> ignored_writes;
    /// @brief the error of each scan after the next write that succeeds.
    x::errors::Error scan_err_after_write;

    std::vector<uint8_t> input_iomap;
    std::vector<uint8_t> output_iomap;
    std::vector<uint8_t> pending_inputs;
    std::vector<uint8_t> sent_outputs;
    size_t input_sz{0};
    size_t output_sz{0};
    std::vector<std::string> calls;
    size_t send_calls{0};
    std::condition_variable sent_cv;
    size_t start_frames{1};
    bool short_until_op{false};
    std::mutex stall_mu;
    std::condition_variable stall_cv;
    bool stalled{false};
    /// @brief whether a receive() waits for resume().
    bool blocked{false};
    /// @brief whether the next receive() stalls, set by step().
    bool stall_next{false};
    /// @brief runs at the start of each scan(), set by on_scan().
    std::function<void()> scan_hook;
    x::loop::HostClock clock;
    x::telem::TimeSpan activate_duration{0};
    /// @brief whether activate() reports each slave that reaches OP to its plan.
    bool op_progress{false};
    /// @brief how many more frames record_dc() asked for.
    size_t frames_to_record{0};
    std::vector<x::telem::Timestamp> recorded;
    std::condition_variable recorded_cv;
    /// @brief what name() returns.
    std::string network_name = "eth0";
    std::mutex activate_mu;
    std::condition_variable activate_cv;
    /// @brief whether each activate() blocks until release_activate().
    bool activate_held{false};
    std::mutex recover_mu;
    std::condition_variable recover_cv;
    /// @brief whether a recover() that finds a slave out of OP waits for
    /// release_recover().
    bool recover_held{false};
    /// @brief the only slave that recover_held holds, or nullopt for each one.
    std::optional<uint16_t> held_position;
    /// @brief the first slave that the next recover() of the round can act on.
    uint16_t next_recovery{0};
    /// @brief the slave whose recovery waits for release_recover().
    std::optional<uint16_t> recovering;
    /// @brief the slaves that the latest check() reported out of OP.
    std::set<uint16_t> checked_out;
    /// @brief the slaves that the latest check() reported lost.
    std::set<uint16_t> checked_lost;
    /// @brief whether an activate() is blocked now.
    bool activating{false};

public:
    /// @param clock stamps the host time at which a frame is sent.
    explicit Master(x::loop::HostClock clock = {}): clock(std::move(clock)) {}

    /// @brief records the DC time of each of the next frames that pass the reference
    /// clock, up to frames of them.
    void record_dc(const size_t frames) {
        std::lock_guard lock(this->mu);
        this->recorded.clear();
        this->frames_to_record = frames;
    }

    /// @brief waits up to 10 s for the frames that record_dc() asked for, then returns
    /// the DC time of each recorded frame.
    std::vector<x::telem::Timestamp> recorded_dc() {
        std::unique_lock lock(this->mu);
        this->recorded_cv.wait_for(lock, std::chrono::seconds(10), [this] {
            return this->frames_to_record == 0;
        });
        return this->recorded;
    }

    /// @brief adds a simulated slave to the mock master.
    void add_slave(slave::Properties props) {
        std::lock_guard lock(this->mu);
        slave::DiscoveryResult result{};
        result.properties = std::move(props);
        result.status.state = slave::State::INIT;
        this->slave_list.push_back(std::move(result));
    }

    /// @brief takes the slave at position off the bus, as when its power is off.
    /// add_slave() puts it back. A scan sees the change only after deactivate().
    void remove_slave(const uint16_t position) {
        std::lock_guard lock(this->mu);
        std::erase_if(this->slave_list, [position](const auto &s) {
            return s.properties.position == position;
        });
    }

    /// @brief replaces the slave at position with props. A scan sees the change only
    /// after deactivate(), as a restarted slave on a real bus.
    void replace_slave(const uint16_t position, slave::Properties props) {
        std::lock_guard lock(this->mu);
        const auto it = std::ranges::find_if(
            this->slave_list,
            [position](const auto &s) { return s.properties.position == position; }
        );
        it->properties = std::move(props);
    }

    /// @brief makes the PDO discovery of the slave at position fail with error and find
    /// no PDOs.
    void fail_pdo_discovery(const uint16_t position, const std::string &error) {
        std::lock_guard lock(this->mu);
        for (auto &slave: this->slave_list)
            if (slave.properties.position == position) {
                slave.status.pdo_discovery_error = error;
                slave.properties.input_pdos.clear();
                slave.properties.output_pdos.clear();
            }
    }

    /// @brief gives the slave at position error and keeps its PDOs, as a master does
    /// when it falls back to the PDOs in the SII.
    void fall_back_pdo_discovery(const uint16_t position, const std::string &error) {
        std::lock_guard lock(this->mu);
        for (auto &slave: this->slave_list)
            if (slave.properties.position == position)
                slave.status.pdo_discovery_error = error;
    }

    /// @brief makes the settings read of the slave at position fail with error.
    void fail_settings_read(const uint16_t position, const std::string &error) {
        std::lock_guard lock(this->mu);
        for (auto &slave: this->slave_list)
            if (slave.properties.position == position)
                slave.status.settings_error = error;
    }

    /// @brief sets the settings that a scan reads from the slave at position.
    void set_settings(const uint16_t position, const x::json::json &settings) {
        std::lock_guard lock(this->mu);
        for (auto &slave: this->slave_list)
            if (slave.properties.position == position)
                slave.properties.settings = settings;
    }

    /// @brief makes the serial number read of the slave at position fail with error,
    /// which gives the slave serial number 0.
    void fail_serial_read(const uint16_t position, const std::string &error) {
        std::lock_guard lock(this->mu);
        for (auto &slave: this->slave_list)
            if (slave.properties.position == position) {
                slave.status.serial_error = error;
                slave.properties.serial = 0;
            }
    }

    /// @brief makes the serial number read of the slave at position fail with error,
    /// and its serial number 0, in the next new scan only.
    void fail_next_serial_read(const uint16_t position, const std::string &error) {
        std::lock_guard lock(this->mu);
        this->next_serial_errors[position] = error;
    }

    /// @brief sets whether the slave at position is below PRE-OP when the master reads
    /// it.
    void set_starting(const uint16_t position, const bool starting) {
        std::lock_guard lock(this->mu);
        for (auto &slave: this->slave_list)
            if (slave.properties.position == position) slave.status.starting = starting;
    }

    /// @brief runs fn at the start of each scan(), so a test can act during a scan.
    void on_scan(std::function<void()> fn) {
        std::lock_guard lock(this->mu);
        this->scan_hook = std::move(fn);
    }

    /// @brief injects an error to be returned by scan().
    void inject_scan_error(const x::errors::Error &err) {
        std::lock_guard lock(this->mu);
        this->inject_scan_err = err;
    }

    /// @brief injects an error to be returned by activate().
    void inject_activate_error(const x::errors::Error &err) {
        std::lock_guard lock(this->mu);
        this->inject_activate_err = err;
    }

    /// @brief injects an error to be returned by write().
    void inject_write_error(const x::errors::Error &err) {
        std::lock_guard lock(this->mu);
        this->inject_write_err = err;
    }

    /// @brief returns the position and parameters of each write(), in order.
    [[nodiscard]] std::vector<std::pair<uint16_t, std::vector<slave::StartupParameter>>>
    written() const {
        std::lock_guard lock(this->mu);
        return this->writes;
    }

    /// @brief makes activate() report each slave that reaches OP, one at a time.
    void report_op_progress() {
        std::lock_guard lock(this->mu);
        this->op_progress = true;
    }

    /// @brief makes each call to activate() take span on the clock of the master.
    void set_activate_duration(const x::telem::TimeSpan span) {
        std::lock_guard lock(this->mu);
        this->activate_duration = span;
    }

    /// @brief makes a recover() that finds a slave out of OP wait for
    /// release_recover().
    /// @param position the only slave whose recovery waits, or nullopt for each one. A
    /// later call moves the hold.
    void hold_recover(const std::optional<uint16_t> position = std::nullopt) {
        std::lock_guard lock(this->recover_mu);
        this->recover_held = true;
        this->held_position = position;
        this->recover_cv.notify_all();
    }

    /// @brief waits until a recover() waits after hold_recover().
    /// @param position the slave whose recovery must wait, or nullopt for any.
    void wait_until_recovering(const std::optional<uint16_t> position = std::nullopt) {
        std::unique_lock lock(this->recover_mu);
        this->recover_cv.wait(lock, [&] {
            return this->recovering &&
                   this->recovering == position.value_or(*this->recovering);
        });
    }

    /// @brief lets the recover() that hold_recover() holds go on.
    void release_recover() {
        {
            std::lock_guard lock(this->recover_mu);
            this->recover_held = false;
        }
        this->recover_cv.notify_all();
    }

    /// @brief makes activate() wait for release_activate() or the cancel of its plan,
    /// which holds a bus start.
    void hold_activate() {
        std::lock_guard lock(this->activate_mu);
        this->activate_held = true;
    }

    /// @brief waits until an activate() waits after hold_activate().
    void wait_until_activating() {
        std::unique_lock lock(this->activate_mu);
        this->activate_cv.wait(lock, [this] { return this->activating; });
    }

    /// @brief lets the activate() that hold_activate() holds go on.
    void release_activate() {
        {
            std::lock_guard lock(this->activate_mu);
            this->activate_held = false;
        }
        this->activate_cv.notify_all();
    }

    /// @brief makes activate() return err after the bus cycle starts, as when a slave
    /// refuses SAFE-OP or OP. A slave that refuse() names fails the start first.
    void inject_state_change_error(const x::errors::Error &err) {
        std::lock_guard lock(this->mu);
        this->inject_state_change_err = err;
    }

    /// @brief makes activate() fail with errors::STATE_CHANGE_REFUSED while the slave
    /// at position is on the bus, as when the slave refuses a state. The slave refuses
    /// only the next starts when starts is set.
    void refuse(
        const uint16_t position,
        slave::Refusal refusal,
        const std::optional<size_t> starts = std::nullopt
    ) {
        std::lock_guard lock(this->mu);
        this->refusing[position] = std::move(refusal);
        if (starts)
            this->refusals_left[position] = *starts;
        else
            this->refusals_left.erase(position);
    }

    /// @brief makes the slaves reach OP only after the cycle sends frames frames. Until
    /// then, receive() returns errors::WORKING_COUNTER_ERROR, as slaves below OP do.
    void set_start_frames(const size_t frames) {
        std::lock_guard lock(this->mu);
        this->start_frames = frames;
        this->short_until_op = true;
    }

    /// @brief makes each receive() take the inputs and return
    /// errors::WORKING_COUNTER_ERROR with shortfall, as when slaves miss the cycle, or
    /// ends that when shortfall is nullopt.
    void set_shortfall(const std::optional<uint32_t> shortfall) {
        std::lock_guard lock(this->mu);
        this->cycle_shortfall = shortfall;
    }

    /// @brief injects an error to be returned by receive().
    void inject_receive_error(const x::errors::Error &err) {
        std::lock_guard lock(this->mu);
        this->inject_receive_err = err;
    }

    /// @brief makes receive() block until resume(), which stalls the bus cycle.
    void stall() {
        std::lock_guard lock(this->stall_mu);
        this->stalled = true;
    }

    /// @brief waits until a receive() blocks after stall().
    void wait_until_stalled() {
        std::unique_lock lock(this->stall_mu);
        this->stall_cv.wait(lock, [this] { return this->blocked; });
    }

    /// @brief makes the next frame sent come back a cycle late: the first receive()
    /// after its send keeps it in flight, and the next one takes it.
    void hold_frame() {
        std::lock_guard lock(this->mu);
        this->hold_next = true;
    }

    /// @brief unblocks receive() after stall().
    void resume() {
        {
            std::lock_guard lock(this->stall_mu);
            this->stalled = false;
            this->blocked = false;
            this->stall_next = false;
        }
        this->stall_cv.notify_all();
    }

    /// @brief lets the receive() that a stall blocks return, and stalls the next one.
    void step() {
        {
            std::lock_guard lock(this->stall_mu);
            this->stalled = false;
            this->blocked = false;
            this->stall_next = true;
        }
        this->stall_cv.notify_all();
    }

    /// @brief clears all injected errors and the refusals that refuse() sets.
    void clear_injected_errors() {
        std::lock_guard lock(this->mu);
        this->refusing.clear();
        this->refusals_left.clear();
        this->inject_scan_err = x::errors::NIL;
        this->inject_activate_err = x::errors::NIL;
        this->inject_state_change_err = x::errors::NIL;
        this->inject_receive_err = x::errors::NIL;
    }

    /// @brief makes a slave fail to reach the target state, both at activation and
    /// during recovery.
    void
    set_slave_transition_failure(const uint16_t position, const slave::State target) {
        std::lock_guard lock(this->mu);
        this->state_transition_failures[position] = target;
    }

    /// @brief clears every transition failure, so check() recovers faulted slaves.
    void clear_transition_failures() {
        std::lock_guard lock(this->mu);
        this->state_transition_failures.clear();
    }

    /// @brief directly sets the state of a specific slave.
    void set_slave_state(const uint16_t position, const slave::State state) {
        std::lock_guard lock(this->mu);
        this->slave(position).status.state = state;
    }

    /// @brief sets the serial number that the next read of the slave at position
    /// gives.
    void set_slave_serial(const uint16_t position, const uint64_t serial) {
        std::lock_guard lock(this->mu);
        this->slave(position).properties.serial = serial;
    }

    /// @brief moves a slave to the state with the AL status error flag set and the
    /// given AL status text, as a slave does when its watchdog trips.
    void fault_slave(
        const uint16_t position,
        const slave::State state,
        const std::string &fault
    ) {
        std::lock_guard lock(this->mu);
        this->slave(position).status.state = state;
        this->faults[position] = fault;
    }

    /// @brief makes check() report that the master could not restore the distributed
    /// clock of a slave, and keep the slave out of OP, until the master deactivates.
    void fail_dc_restore(const uint16_t position, const std::string &error) {
        std::lock_guard lock(this->mu);
        this->dc_restore_errors[position] = error;
    }

    /// @brief makes check() report that the slave rejected a startup parameter, and
    /// keep the slave out of OP, until the master deactivates.
    void fail_startup(const uint16_t position, const std::string &error) {
        std::lock_guard lock(this->mu);
        this->startup_errors[position] = error;
    }

    /// @brief makes check() report a slave as not responding until lost is false.
    void set_slave_lost(const uint16_t position, const bool lost) {
        std::lock_guard lock(this->mu);
        if (lost)
            this->lost_slaves.insert(position);
        else
            this->lost_slaves.erase(position);
    }

    /// @brief returns the log of method calls for verification.
    std::vector<std::string> call_log() const {
        std::lock_guard lock(this->mu);
        return this->calls;
    }

    /// @brief clears the method call log.
    void clear_call_log() {
        std::lock_guard lock(this->mu);
        this->calls.clear();
    }

    /// @brief returns the number of times a method was called.
    size_t call_count(const std::string &method) const {
        std::lock_guard lock(this->mu);
        return std::count(this->calls.begin(), this->calls.end(), method);
    }

    /// @brief makes name() return name, which is "eth0" until then.
    void set_name(std::string name) {
        std::lock_guard lock(this->mu);
        this->network_name = std::move(name);
    }

    [[nodiscard]] std::string name() const override {
        std::lock_guard lock(this->mu);
        return this->network_name;
    }

    std::pair<std::vector<slave::DiscoveryResult>, x::errors::Error> scan() override {
        std::function<void()> hook;
        {
            std::lock_guard lock(this->mu);
            hook = this->scan_hook;
        }
        if (hook) hook();
        std::lock_guard lock(this->mu);
        this->calls.emplace_back("scan");
        if (this->inject_scan_err) return {{}, this->inject_scan_err};
        if (!this->initialized) {
            this->scanned = this->slave_list;
            this->restarted.clear();
            for (auto &slave: this->scanned)
                if (const auto it = this->next_serial_errors.find(
                        slave.properties.position
                    );
                    it != this->next_serial_errors.end()) {
                    slave.status.serial_error = it->second;
                    slave.properties.serial = 0;
                }
            this->next_serial_errors.clear();
        } else
            for (auto &slave: this->scanned) {
                if (!slave.status.starting) continue;
                const auto live = std::ranges::find(
                    this->slave_list,
                    slave.properties.position,
                    [](const slave::DiscoveryResult &s) {
                        return s.properties.position;
                    }
                );
                if (live != this->slave_list.end() && !live->status.starting)
                    slave = *live;
            }
        this->initialized = true;
        return {this->scanned, x::errors::NIL};
    }

    std::pair<master::Change, x::errors::Error> changed() override {
        std::lock_guard lock(this->mu);
        this->calls.emplace_back("changed");
        if (!this->initialized)
            return {{}, x::errors::Error(errors::MASTER_INIT_ERROR, "not initialized")};
        return {
            master::Change{
                .stale = !this->restarted.empty() ||
                         this->slave_list.size() != this->scanned.size(),
                .restarted = this->restarted,
            },
            x::errors::NIL
        };
    }

    bool restarts_visible() const override {
        std::lock_guard lock(this->mu);
        return !this->restarts_hidden;
    }

    /// @brief makes changed() report the slave at position as restarted until the next
    /// scan.
    void restart_slave(const uint16_t position) {
        std::lock_guard lock(this->mu);
        this->restarted.insert(position);
    }

    /// @brief makes restarts_visible() return false, as on the IgH master.
    void hide_restarts() {
        std::lock_guard lock(this->mu);
        this->restarts_hidden = true;
    }

    /// @brief returns the plan of the latest activate().
    [[nodiscard]] master::Plan plan() const {
        std::lock_guard lock(this->mu);
        return this->latest_plan;
    }

    /// @brief returns the settings that the latest activate() gave the slave at
    /// position.
    [[nodiscard]] slave::Config config(const uint16_t position) const {
        std::lock_guard lock(this->mu);
        return this->config_locked(position);
    }

    /// @brief maps the slaves, then moves them to OP once the cycle sends a frame, as
    /// slaves with outputs need. Logs "op" when the slaves reach OP. Fails with
    /// errors::STATE_CHANGE_REFUSED when a slave that refuse() names is on the bus.
    master::Activation activate(
        const master::Plan &plan,
        const std::function<void(const master::Image &)> &start_cycle
    ) override {
        x::telem::TimeSpan duration;
        {
            std::lock_guard lock(this->mu);
            duration = this->activate_duration;
        }
        this->clock.sleep(duration);
        {
            std::unique_lock lock(this->activate_mu);
            this->activating = this->activate_held;
            this->activate_cv.notify_all();
            while (this->activate_held) {
                if (plan.cancel != nullptr && !plan.cancel->running()) {
                    this->activating = false;
                    return {
                        .err = x::errors::Error(
                            x::errors::CANCELLED,
                            "activate canceled"
                        )
                    };
                }
                this->activate_cv.wait_for(lock, std::chrono::milliseconds(1));
            }
            this->activating = false;
        }
        size_t sent = 0;
        master::Image image;
        {
            std::lock_guard lock(this->mu);
            this->calls.emplace_back("activate");
            this->latest_plan = plan;
            if (this->inject_activate_err) return {.err = this->inject_activate_err};
            if (!this->initialized)
                return {
                    .err = x::errors::Error(
                        errors::ACTIVATION_ERROR,
                        "master not initialized"
                    )
                };
            if (this->activated)
                return {
                    .err = x::errors::Error(
                        errors::ACTIVATION_ERROR,
                        "already activated"
                    )
                };
            this->activated = true;
            this->cache_pdo_offsets();
            this->input_iomap.assign(this->input_sz, 0);
            this->output_iomap.assign(this->output_sz, 0);
            this->sent_outputs.assign(this->output_sz, 0);
            sent = this->send_calls;
            image = {
                .inputs = {this->input_iomap.data(), this->input_sz},
                .outputs = {this->output_iomap.data(), this->output_sz},
                .offsets = this->pdo_offset_cache,
                .dc_sync = this->syncs,
                .reference_clock = this->reference_clock,
                .slaves = this->slave_list,
                .working_counter_shares = this->shares,
            };
        }
        start_cycle(image);
        std::unique_lock lock(this->mu);
        if (!this->sent_cv.wait_for(lock, std::chrono::seconds(10), [&] {
                return this->send_calls >= sent + this->start_frames;
            }))
            return {
                .err = x::errors::Error(
                    errors::STATE_CHANGE_ERROR,
                    "failed to reach OP: no process data"
                )
            };
        std::map<uint16_t, slave::Refusal> refused;
        for (const auto &slave: this->slave_list) {
            const auto pos = slave.properties.position;
            if (!this->on_bus(pos)) continue;
            const auto it = this->refusing.find(pos);
            if (it == this->refusing.end()) continue;
            refused.insert(*it);
            if (const auto left = this->refusals_left.find(pos);
                left != this->refusals_left.end() && --left->second == 0) {
                this->refusals_left.erase(left);
                this->refusing.erase(it);
            }
        }
        if (!refused.empty()) {
            return {
                .err = x::errors::Error(
                    errors::STATE_CHANGE_REFUSED,
                    "failed to reach SAFE-OP: " + refused.begin()->second.reason
                ),
                .refusals = std::move(refused),
            };
        }
        if (this->inject_state_change_err)
            return {.err = this->inject_state_change_err};
        this->calls.emplace_back("op");
        this->short_until_op = false;
        for (auto &slave: this->slave_list) {
            const auto pos = slave.properties.position;
            if (!this->on_bus(pos)) continue;
            const auto it = this->state_transition_failures.find(pos);
            slave.status.state = it != this->state_transition_failures.end() &&
                                         it->second == slave::State::OP
                                   ? slave::State::SAFE_OP
                                   : slave::State::OP;
        }
        size_t total = 0;
        if (this->op_progress)
            total = static_cast<size_t>(std::ranges::count_if(
                this->slave_list,
                [this](const slave::DiscoveryResult &slave) {
                    return this->on_bus(slave.properties.position);
                }
            ));
        lock.unlock();
        if (plan.progress)
            for (size_t operational = 1; operational <= total; ++operational)
                plan.progress(operational, total);
        return {};
    }

    void deactivate() override {
        std::lock_guard lock(this->mu);
        this->calls.emplace_back("deactivate");
        this->activated = false;
        this->frames.clear();
        this->initialized = false;
        this->pdo_offset_cache.clear();
        this->input_sz = 0;
        this->output_sz = 0;
        this->faults.clear();
        this->dc_restore_errors.clear();
        this->startup_errors.clear();
        for (auto &slave: this->slave_list)
            slave.status.state = slave::State::INIT;
    }

    const x::errors::Error &receive() override {
        {
            std::unique_lock lock(this->stall_mu);
            if (std::exchange(this->stall_next, false)) this->stalled = true;
            if (this->stalled) {
                this->blocked = true;
                this->stall_cv.notify_all();
                this->stall_cv.wait(lock, [this] { return !this->stalled; });
            }
        }
        std::lock_guard lock(this->mu);
        this->calls.emplace_back("receive");
        this->latest_shortfall.reset();
        auto sent_at = this->last_sent;
        if (!this->frames.empty()) {
            if (this->frames.front().late && this->frames.size() == 1)
                return this->received = x::errors::Error(
                           errors::FRAME_IN_FLIGHT,
                           "frame in flight"
                       );
            sent_at = this->frames.front().sent_at;
            this->frames.pop_front();
        }
        this->latest_inputless.clear();
        for (const auto &slave: this->slave_list) {
            const auto pos = slave.properties.position;
            const auto state = slave.status.state;
            if (this->on_bus(pos) &&
                (this->lost_slaves.contains(pos) ||
                 (state != slave::State::SAFE_OP && state != slave::State::OP)))
                this->latest_inputless.push_back(pos);
        }
        std::ranges::sort(this->latest_inputless);
        if (!this->activated)
            return this->received = x::errors::Error(
                       errors::CYCLIC_ERROR,
                       "not activated"
                   );
        const auto err = this->short_until_op ? x::errors::Error(
                                                    errors::WORKING_COUNTER_ERROR,
                                                    "expected 3, got 1"
                                                )
                                              : this->inject_receive_err;
        if (err && !err.matches(errors::WORKING_COUNTER_ERROR))
            return this->received = err;
        if (this->dc_step) this->dc_now = this->dc_now + *this->dc_step;
        if (this->host_dc_rate && this->host_dc_start) {
            const auto elapsed = sent_at - *this->host_dc_start;
            this->dc_now = master::DC_EPOCH + elapsed * *this->host_dc_rate;
        }
        if (this->frames_to_record > 0 && (this->dc_step || this->host_dc_rate)) {
            this->recorded.push_back(this->dc_now);
            if (--this->frames_to_record == 0) this->recorded_cv.notify_all();
        }
        if (err) return this->received = err;
        std::memcpy(
            this->input_iomap.data(),
            this->pending_inputs.data(),
            std::min(this->pending_inputs.size(), this->input_iomap.size())
        );
        if (!this->cycle_shortfall) return x::errors::NIL;
        this->latest_shortfall = this->cycle_shortfall;
        return this->received = x::errors::Error(
                   errors::WORKING_COUNTER_ERROR,
                   "short by " + std::to_string(*this->cycle_shortfall)
               );
    }

    std::optional<uint32_t> shortfall() const override {
        std::lock_guard lock(this->mu);
        return this->latest_shortfall;
    }

    /// @brief returns the slaves on the bus that are lost or below SAFE-OP at the
    /// latest receive(), as a master that reads their states in each cycle.
    std::span<const uint16_t> inputless() const override {
        return this->latest_inputless;
    }

    std::optional<x::telem::Timestamp> dc_time() const override {
        std::lock_guard lock(this->mu);
        if (!this->dc_step && !this->host_dc_rate) return std::nullopt;
        return this->dc_now;
    }

    /// @brief gives the bus a distributed clock that runs rate times as fast as the
    /// host clock. Each frame passes the reference clock as it is sent, and the next
    /// frame sent passes it at master::DC_EPOCH. A frame with a short working counter
    /// still updates it.
    void set_host_dc(const double rate) {
        std::lock_guard lock(this->mu);
        this->host_dc_rate = rate;
        this->host_dc_start.reset();
    }

    /// @brief sets the reference clock of the image that the next activate() gives.
    void set_reference_clock(const uint16_t position) {
        std::lock_guard lock(this->mu);
        this->reference_clock = position;
    }

    /// @brief sets the DC registers of the image that the next activate() gives.
    void set_dc_sync(const std::vector<dc::Registers> &syncs) {
        std::lock_guard lock(this->mu);
        this->syncs = syncs;
    }

    /// @brief gives the bus a distributed clock that advances by step at each
    /// receive(), or removes it when step is nullopt.
    void set_dc_step(const std::optional<x::telem::TimeSpan> step) {
        std::lock_guard lock(this->mu);
        this->dc_step = step;
    }

    x::errors::Error send() override {
        std::lock_guard lock(this->mu);
        this->calls.emplace_back("send");
        if (!this->activated)
            return x::errors::Error(errors::CYCLIC_ERROR, "not activated");
        this->last_sent = this->clock.now();
        if (this->host_dc_rate && !this->host_dc_start)
            this->host_dc_start = this->last_sent;
        this->frames.push_back({
            .sent_at = this->last_sent,
            .late = std::exchange(this->hold_next, false),
        });
        this->sent_outputs = this->output_iomap;
        this->send_calls++;
        this->sent_cv.notify_all();
        return x::errors::NIL;
    }

    /// @brief reports each slave on the bus.
    std::vector<slave::Health> check(const x::breaker::Breaker &) override {
        std::lock_guard lock(this->mu);
        this->calls.emplace_back("check");
        std::vector<slave::Health> health;
        for (auto &slave: this->slave_list) {
            const auto pos = slave.properties.position;
            if (!this->on_bus(pos)) continue;
            const auto fault = this->faults.find(pos);
            const auto restore = this->dc_restore_errors.find(pos);
            const bool restore_failed = restore != this->dc_restore_errors.end();
            const auto startup = this->startup_errors.find(pos);
            const bool startup_failed = startup != this->startup_errors.end();
            health.push_back({
                .position = pos,
                .state = slave.status.state,
                .faulted = fault != this->faults.end() || restore_failed ||
                           startup_failed,
                .lost = this->lost_slaves.contains(pos),
                .al_status = fault != this->faults.end() ? fault->second : "",
                .dc_restore_error = restore_failed ? restore->second : "",
                .startup_error = startup_failed ? startup->second : "",
            });
        }
        this->checked_out.clear();
        this->checked_lost.clear();
        for (const auto &h: health) {
            if (!h.operational()) this->checked_out.insert(h.position);
            if (h.lost) this->checked_lost.insert(h.position);
        }
        return health;
    }

    /// @brief brings the next slave of the round that the latest check() reported out
    /// of OP to OP, as a recovery step acts on the states that check() read. Skips a
    /// slave that is lost or that check() reported lost, a slave with a failed clock
    /// restore or startup, and a slave that set_slave_transition_failure() keeps from
    /// OP. First waits for release_recover() on each slave that hold_recover() holds,
    /// also on one that it then skips.
    /// @returns true when it brought a slave to OP and another one is still to come, or
    /// false at the end of the round.
    bool recover(const x::breaker::Breaker &breaker) override {
        std::set<uint16_t> out;
        {
            std::lock_guard lock(this->mu);
            out = this->checked_out;
        }
        for (const auto pos: out) {
            if (pos < this->next_recovery) continue;
            {
                std::unique_lock lock(this->recover_mu);
                const auto free = [&] {
                    return !this->recover_held ||
                           this->held_position.value_or(pos) != pos;
                };
                if (!free()) this->recovering = pos;
                this->recover_cv.notify_all();
                this->recover_cv.wait(lock, free);
                this->recovering.reset();
            }
            std::lock_guard lock(this->mu);
            const auto blocked = this->state_transition_failures.find(pos);
            if (!this->on_bus(pos) || this->checked_lost.contains(pos) ||
                this->lost_slaves.contains(pos) ||
                this->dc_restore_errors.contains(pos) ||
                this->startup_errors.contains(pos) || !breaker.running() ||
                (blocked != this->state_transition_failures.end() &&
                 blocked->second == slave::State::OP))
                continue;
            this->slave(pos).status.state = slave::State::OP;
            this->faults.erase(pos);
            const bool more = pos != *out.rbegin();
            this->next_recovery = more ? pos + 1 : 0;
            return more;
        }
        this->next_recovery = 0;
        return false;
    }

    /// @brief records the write, sets each object it names until one that fail_write()
    /// names, and adds the parameters to the slave in the latest plan. Then replaces
    /// the slave as replace_after_write() asks, and fails scans as
    /// fail_scan_after_write() asks. Returns the error that inject_write_error() or
    /// fail_write() set.
    x::errors::Error write(
        const uint16_t position,
        const std::vector<slave::StartupParameter> &parameters
    ) override {
        std::lock_guard lock(this->mu);
        this->calls.emplace_back("write");
        if (this->inject_write_err) return this->inject_write_err;
        this->writes.emplace_back(position, parameters);
        this->latest_plan.slaves[position].add_startup_parameters(parameters);
        for (const auto &param: parameters) {
            if (const auto it = this->write_failures.find(
                    {param.index, param.sub_index}
                );
                it != this->write_failures.end())
                return it->second;
            if (this->ignored_writes.contains({param.index, param.sub_index})) continue;
            this->objects[{position, param.index, param.sub_index}] = static_cast<
                uint32_t>(param.value);
        }
        if (this->scan_err_after_write)
            this->inject_scan_err = std::exchange(
                this->scan_err_after_write,
                x::errors::NIL
            );
        if (this->replacement) {
            const auto [pos, props] = std::move(*this->replacement);
            this->replacement.reset();
            for (auto &slave: this->slave_list)
                if (slave.properties.position == pos) slave.properties = props;
        }
        return x::errors::NIL;
    }

    /// @brief makes each write to index:sub_index fail with err.
    void fail_write(
        const uint16_t index,
        const uint8_t sub_index,
        const x::errors::Error &err
    ) {
        std::lock_guard lock(this->mu);
        this->write_failures[{index, sub_index}] = err;
    }

    /// @brief makes the slave answer each write to index:sub_index but keep its value.
    void ignore_write(const uint16_t index, const uint8_t sub_index) {
        std::lock_guard lock(this->mu);
        this->ignored_writes.insert({index, sub_index});
    }

    /// @brief makes each scan fail with err after the next write that succeeds.
    void fail_scan_after_write(const x::errors::Error &err) {
        std::lock_guard lock(this->mu);
        this->scan_err_after_write = err;
    }

    /// @brief replaces the slave at position with props after the next write that
    /// succeeds, as a slave that maps new entries when it takes a new mode.
    void replace_after_write(const uint16_t position, slave::Properties props) {
        std::lock_guard lock(this->mu);
        this->replacement.emplace(position, std::move(props));
    }

    /// @brief returns the value that set_object() gave the object, or
    /// coe::OBJECT_MISSING.
    std::pair<uint32_t, x::errors::Error> read(
        const uint16_t position,
        const uint16_t index,
        const uint8_t sub_index
    ) override {
        std::lock_guard lock(this->mu);
        this->calls.emplace_back("read");
        const auto it = this->objects.find({position, index, sub_index});
        if (it == this->objects.end())
            return {0, coe::read_error(index, sub_index, OBJECT_MISSING_ABORT)};
        return {it->second, x::errors::NIL};
    }

    /// @brief gives the object of the slave at position the value that read() returns.
    void set_object(
        const uint16_t position,
        const uint16_t index,
        const uint8_t sub_index,
        const uint32_t value
    ) {
        std::lock_guard lock(this->mu);
        this->objects[{position, index, sub_index}] = value;
    }

    /// @brief sets a value in the input image. The bus delivers it at the next
    /// receive().
    template<typename T>
    void set_input(const size_t offset, const T value) {
        std::lock_guard lock(this->mu);
        if (this->pending_inputs.size() < offset + sizeof(T))
            this->pending_inputs.resize(offset + sizeof(T), 0);
        std::memcpy(this->pending_inputs.data() + offset, &value, sizeof(T));
    }

    /// @brief gets a value from the outputs sent at the latest send().
    template<typename T>
    T get_output(const size_t offset) const {
        std::lock_guard lock(this->mu);
        T value{};
        if (offset + sizeof(T) <= this->sent_outputs.size())
            std::memcpy(&value, this->sent_outputs.data() + offset, sizeof(T));
        return value;
    }

private:
    /// @brief whether the slave at position takes part in the current start.
    [[nodiscard]] bool on_bus(const uint16_t position) const {
        return this->config_locked(position).enabled;
    }

    [[nodiscard]] slave::Config config_locked(const uint16_t position) const {
        const auto it = this->latest_plan.slaves.find(position);
        return it == this->latest_plan.slaves.end() ? slave::Config{} : it->second;
    }

    slave::DiscoveryResult &slave(const uint16_t position) {
        for (auto &slave: this->slave_list)
            if (slave.properties.position == position) return slave;
        throw std::out_of_range("no module at position " + std::to_string(position));
    }

    void cache_pdo_offsets() {
        this->pdo_offset_cache.clear();
        this->shares.clear();
        this->input_sz = 0;
        this->output_sz = 0;
        for (const auto &slave: this->slave_list) {
            const auto &props = slave.properties;
            if (!this->on_bus(props.position)) continue;
            if (const master::WorkingCounterShare share{
                    .outputs = props.output_pdos.empty() ? 0U : 2U,
                    .inputs = props.input_pdos.empty() ? 0U : 1U,
                };
                share != master::WorkingCounterShare{})
                this->shares[props.position] = share;
            pdo::compute_offsets(
                this->pdo_offset_cache,
                props.position,
                props.input_pdos,
                true,
                this->input_sz
            );
            for (const auto &pdo: props.input_pdos)
                this->input_sz += pdo.byte_length();
            pdo::compute_offsets(
                this->pdo_offset_cache,
                props.position,
                props.output_pdos,
                false,
                this->output_sz
            );
            for (const auto &pdo: props.output_pdos)
                this->output_sz += pdo.byte_length();
        }
    }
};

class Manager final : public master::Manager {
    std::vector<master::Info> infos;
    std::unordered_map<std::string, std::shared_ptr<Master>> masters;

public:
    /// @brief configures a master to be returned by enumerate() and create().
    void configure(const std::string &key, std::shared_ptr<Master> m) {
        this->infos.push_back({key, "Mock " + key});
        this->masters[key] = std::move(m);
    }

    /// @brief removes a master from enumerate(). As with SOEM, create() still returns
    /// it, and only its scan can fail.
    void unlist(const std::string &key) {
        std::erase_if(this->infos, [&key](const auto &info) {
            return info.key == key;
        });
    }

    [[nodiscard]] std::vector<master::Info> enumerate() override { return this->infos; }

    [[nodiscard]] std::pair<std::shared_ptr<master::Master>, x::errors::Error>
    create(const std::string &key) override {
        auto it = this->masters.find(key);
        if (it != this->masters.end()) return {it->second, x::errors::NIL};
        return {
            nullptr,
            x::errors::Error(
                errors::MASTER_INIT_ERROR,
                "no mock master configured for key: " + key
            )
        };
    }
};
}
