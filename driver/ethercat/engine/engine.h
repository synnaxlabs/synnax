// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <atomic>
#include <chrono>
#include <condition_variable>
#include <cstdint>
#include <functional>
#include <map>
#include <memory>
#include <mutex>
#include <optional>
#include <set>
#include <string>
#include <thread>
#include <tuple>
#include <utility>
#include <vector>

#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/loop/loop.h"
#include "x/cpp/telem/frame.h"
#include "x/cpp/thread/rt/rt.h"

#include "driver/ethercat/master/master.h"
#include "driver/ethercat/telem/telem.h"

namespace driver::ethercat::engine {
/// @brief the values that a task writes to the CoE objects of each slave, keyed by
/// position, in the order they are written.
using Settings = std::map<uint16_t, std::vector<slave::StartupParameter>>;

/// @brief the settings that the Core saved for one slave.
struct SavedSlave {
    slave::Identity identity;
    slave::Config config;
};

/// @brief Configuration for the Engine.
struct Config {
    /// @brief lends the cycle thread an RT core while the bus runs. Without it, the
    /// cycle thread runs at normal priority.
    std::shared_ptr<x::thread::rt::Manager> rt_manager;
    /// @brief how the engine retries starting the bus before open_reader or open_writer
    /// returns the error. A refused state change, a rejected startup parameter, or a
    /// slave config error fails the start at once. start_timeout can stop the retries
    /// before max_retries.
    x::breaker::Config start_retry{
        .name = "ethercat_engine",
        .base_interval = x::telem::MILLISECOND * 100,
        .max_retries = 10,
        .scale = 1.5f,
        .max_interval = x::telem::SECOND * 5
    };
    /// @brief the longest a task start can take from begin_start(), with its waits for
    /// another task that starts the bus. The engine tries a failed start again only
    /// while one more try, as long as the longest failed try so far, ends inside it.
    /// Set it to the task operation timeout, so that a failed start returns its own
    /// error. A try runs past it while the slaves keep reaching OP, and a wait for such
    /// a try does not count against it.
    x::telem::TimeSpan start_timeout = x::telem::MINUTE;
    /// @brief the clocks the bus cycle waits on and stamps frames with.
    x::loop::HostClock host_clock;
    /// @brief returns the saved settings of the slaves. An open_reader or open_writer
    /// that finds the bus stopped calls it outside the engine's lock, so it can run on
    /// several threads at once. Only an open that then starts the bus uses the result,
    /// and only that open fails on an error. The bus start finds each saved slave with
    /// slave::locate, and fails when two saved slaves that find one slave have
    /// different settings. A slave on the bus with no saved settings runs with the
    /// defaults of slave::Config.
    std::function<std::pair<std::vector<SavedSlave>, x::errors::Error>()>
        slave_configs =
            [] { return std::pair{std::vector<SavedSlave>{}, x::errors::NIL}; };

    Config() = default;
};

/// @brief runs the cyclic process data exchange of one EtherCAT network and shares it
/// among tasks. The bus starts when the first reader or writer opens and stops when the
/// last one closes. Opening or closing one never interrupts the others.
class Engine {
public:
    /// @brief a step of a task start, such as a scan of the network.
    struct Step {
        /// @brief what the start does now, in one short line.
        std::string message;
        /// @brief why, in full sentences, or empty.
        std::string description;
        /// @brief how long the step may run before the task warns.
        x::telem::TimeSpan limit;
    };

    /// @brief the time limit, the cancel, and the steps of one task start.
    struct Start {
        /// @brief the time at which the start fails. The Engine moves it back by each
        /// wait for another start that brings slaves to OP.
        mutable std::chrono::steady_clock::time_point deadline;
        /// @brief ends the start when it stops.
        x::breaker::Breaker &cancel;
        /// @brief receives each step of the start, or nullptr. The engine calls it with
        /// its lock held, so it must not block.
        std::function<void(const Step &)> report;
        /// @brief whether the start waited for another call on the network. The Engine
        /// sets it.
        mutable bool blocked = false;
    };

private:
    Config config;
    /// @brief the network interface of the bus.
    std::string iface;
    std::shared_ptr<master::Master> master;
    /// @brief what messages to the user call the network.
    std::string network_name;
    /// @brief the slaves of the latest discovery, with the layouts of the running bus.
    std::vector<slave::DiscoveryResult> slaves;
    /// @brief the vendor, product, and serial number of a slave, and its position when
    /// it has no serial number.
    using RestartKey = std::tuple<uint32_t, uint32_t, uint64_t, uint16_t>;
    /// @brief guards restarts, which the supervisor writes without mu.
    std::mutex restarts_mu;
    /// @brief the last restart of a slave, and its position at its last discovery.
    struct Restart {
        x::telem::Timestamp at;
        uint16_t position = 0;
        /// @brief whether the serial number read of the slave failed at its last
        /// discovery.
        bool unread = false;
    };
    /// @brief the last restart of each slave in slaves.
    std::map<RestartKey, Restart> restarts;
    /// @brief the process data of the running bus. Written only while the bus is
    /// stopped, so the cycle thread reads it without a lock.
    master::Image image;
    /// @brief a slave that the running bus started without.
    struct LeftOut {
        std::string name;
        slave::Refusal refusal;
    };
    /// @brief the slaves that the running bus started without, keyed by position.
    /// Written only while the bus is stopped, so the supervisor reads it without a
    /// lock.
    std::map<uint16_t, LeftOut> left_out;
    /// @brief the positions of the slaves that the running bus does not check: those it
    /// started without, and those that their settings disable.
    std::set<uint16_t> unchecked;

    struct Outage;
    /// @brief the entries of one reader and the samples the cycle thread hands it.
    struct Input {
        /// @brief where one entry sits in the input image and in a sample.
        struct Entry {
            size_t image_byte = 0;
            size_t sample_offset = 0;
            /// @brief the number of image bytes the entry spans.
            size_t length = 0;
            telem::Decoder decoder;
        };
        std::vector<Entry> entries;
        /// @brief a slave that holds entries of the reader.
        struct Slave {
            uint16_t position = 0;
            std::string name;
            /// @brief set when a cycle dropped a sample because the slave was out.
            std::atomic<bool> lost{false};
            /// @brief whether the slave did not respond at the latest dropped sample.
            std::atomic<bool> silent{false};
        };
        /// @brief the slaves of the entries, in ascending position.
        std::vector<Slave> slaves;
        /// @brief what the reader writes to the slaves.
        Settings settings;
        /// @brief the startup parameters that the bus did not apply, as sentences.
        std::string unapplied;
        x::telem::Rate rate;
        size_t samples_per_read;
        size_t sample_size = 0;
        size_t capacity = 0;
        std::unique_ptr<uint8_t[]> samples;
        std::unique_ptr<x::telem::Timestamp[]> times;
        alignas(64) std::atomic<uint64_t> head{0};
        alignas(64) std::atomic<uint64_t> tail{0};
        /// @brief samples dropped because their cycle failed.
        std::atomic<uint64_t> failed_samples{0};
        /// @brief samples dropped because the reader fell behind.
        std::atomic<uint64_t> overflowed_samples{0};
        std::mutex mu;
        std::condition_variable cv;
        std::atomic<bool> waiting{false};
        /// @brief cycles left until the next sample. Used only by the cycle thread.
        size_t countdown = 0;

        /// @param bus the slaves of the running bus, which name the slaves of the
        /// entries.
        Input(
            const std::vector<pdo::Entry> &entries,
            const std::vector<pdo::Offset> &offsets,
            const std::vector<slave::DiscoveryResult> &bus,
            x::telem::Rate rate,
            size_t samples_per_read
        );

        /// @brief copies this reader's entries from the input image into the buffer.
        /// Called only by the cycle thread.
        void push(const uint8_t *image, x::telem::Timestamp time);

        /// @brief marks each slave of the reader in positions as lost, and records
        /// whether it responds, by whether it is in silent.
        /// @returns true when the reader has a slave in positions. Called only by the
        /// cycle thread.
        bool lose(
            const std::vector<uint16_t> &positions,
            const std::vector<uint16_t> &silent
        );
    };

    /// @brief the entries of one writer and the value each takes when the writer
    /// closes.
    struct Output {
        std::vector<pdo::Entry> entries;
        x::telem::Rate rate;
        std::vector<pdo::Offset> offsets;
        std::vector<x::telem::SampleValue> stop_values;
        /// @brief the startup parameters that the bus did not apply, as sentences.
        std::string unapplied;
        /// @brief a slave that holds entries of the writer.
        struct Slave {
            uint16_t position = 0;
            std::string name;
            /// @brief true while the slave is out of OP.
            std::atomic<bool> out{false};
            /// @brief true while the slave does not respond.
            std::atomic<bool> silent{false};
            /// @brief set when the slave returns to OP, and cleared by open_tx().
            std::atomic<bool> returned{false};
        };
        /// @brief the slaves of the entries, in ascending position.
        std::vector<Slave> slaves;
        /// @brief the newest command of one entry, guarded by write_mu.
        struct Command {
            /// @brief the index of the slave of the entry in slaves.
            size_t slave = 0;
            /// @brief when the command arrived, or nullopt once the slave took it or
            /// the engine dropped it.
            std::optional<hs_clock::time_point> at;
            /// @brief the write_version of the command.
            uint64_t version = 0;
            /// @brief true from a drop until the slave takes a later command.
            bool dropped = false;
            /// @brief true from a drop until take_drops() returns it or a later command
            /// comes.
            bool untaken_drop = false;
        };
        /// @brief the newest command of each entry, by index.
        std::vector<Command> commands;
        /// @brief called after a slave of the writer leaves or returns to OP, or stops
        /// or starts to respond, and after a change to the dropped commands.
        std::function<void()> changed;
        /// @brief true from a change to the dropped commands until the reporter calls
        /// changed. Guarded by write_mu.
        bool drops_changed = false;

        /// @brief records which slaves of the writer are out of OP, and which of them
        /// do not respond. Calls changed after a change. Called only by the supervisor.
        void update(const Outage &out);
    };

    /// @brief what the cycle thread reads each cycle: the bus rate and the readers due
    /// a sample every decimation cycles.
    struct Schedule {
        x::telem::Rate rate;
        std::vector<std::pair<std::shared_ptr<Input>, size_t>> inputs;
    };

    /// @brief guards inputs, outputs, and starting and stopping the bus. Lock it before
    /// write_mu, outputs_mu, and schedule_mu.
    mutable std::mutex mu;
    std::vector<std::shared_ptr<Input>> inputs;
    std::vector<std::shared_ptr<Output>> outputs;
    /// @brief a change to outputs holds it, write_mu, and mu, so any of them guards a
    /// read of outputs. Lock it before outage_mu.
    std::mutex outputs_mu;

    /// @brief runs while the bus cycles. Stopping it wakes the supervisor.
    x::breaker::Breaker bus;
    /// @brief the number of times the bus stopped, guarded by mu.
    uint64_t stops = 0;
    /// @brief the Configure settings of each slave at the last bus start, keyed by
    /// position and guarded by mu.
    std::map<uint16_t, slave::Config> device_configs;
    /// @brief true while the slaves move to OP, when the working counter is expected to
    /// fall short.
    std::atomic<bool> starting{false};
    /// @brief true while a start holds mu in activate(), which ends once the slaves
    /// stop reaching OP.
    std::atomic<bool> activating{false};
    /// @brief the number of open_reader and open_writer calls in progress. One that
    /// starts the bus holds mu for up to start_timeout, or longer while the slaves keep
    /// reaching OP.
    std::atomic<size_t> opens{0};
    /// @brief the bus rate in millihertz, or zero when the bus is not running.
    std::atomic<uint64_t> cycle_mhz{0};
    std::thread cycle_thread;
    std::thread supervisor_thread;
    /// @brief tells the writers about the dropped commands, since the supervisor can
    /// wait seconds for a recovery and the cycle thread must not block.
    std::thread reporter_thread;
    /// @brief wakes the reporter when it is not 0. The cycle thread sets it without a
    /// lock.
    std::atomic<int> drops_changed{0};

    std::mutex schedule_mu;
    std::shared_ptr<const Schedule> schedule;
    /// @brief the schedule the cycle thread last let go of. The next publish frees it,
    /// so the cycle thread never frees a closed reader's buffer.
    std::shared_ptr<const Schedule> retired;
    std::atomic<uint64_t> schedule_version{0};

    std::mutex write_mu;
    /// @brief holds the latest command or stop value of each output entry. Zeroed when
    /// the bus starts.
    std::vector<uint8_t> write_staging;
    std::vector<uint8_t> write_active;
    /// @brief holds the latest value of each output entry that its slave took, which
    /// the entry goes back to when the engine drops a command.
    std::vector<uint8_t> write_taken;
    /// @brief a copy of write_staging that becomes write_taken for the slaves in OP
    /// once a frame at least as new came back, and its version and time.
    std::vector<uint8_t> write_unconfirmed;
    uint64_t unconfirmed_version = 0;
    hs_clock::time_point unconfirmed_at;
    /// @brief the version of the latest command or stop value of each output entry, by
    /// the bit where the entry starts. Writers can share an entry.
    std::vector<uint64_t> entry_versions;
    /// @brief counts the transactions, so a frame tells which commands it holds.
    uint64_t write_version = 0;
    /// @brief the write_version of write_active. Used only by the cycle thread.
    uint64_t active_version = 0;
    /// @brief the write_version of the latest frame that passed each slave in OP.
    std::atomic<uint64_t> passed_version{0};
    /// @brief when the oldest command of a slave out of OP gets too old, or nullopt.
    /// Guarded by write_mu.
    std::optional<hs_clock::time_point> next_drop;

    mutable std::mutex health_mu;
    std::vector<slave::Health> slave_health;

    /// @brief the enabled slaves that the latest state read found out of OP.
    struct Outage {
        /// @brief the positions of the slaves, in ascending order.
        std::vector<uint16_t> positions;
        /// @brief the positions of the slaves that do not respond, in ascending order.
        std::vector<uint16_t> silent;
        /// @brief the positions of the slaves that give no inputs, in ascending order:
        /// lost, below SAFE-OP, or in SAFE-OP with a failed clock restore.
        std::vector<uint16_t> inputless;
        /// @brief how far the slaves keep the working counter from a full cycle: the
        /// whole share of an inputless slave, and the output part of any other.
        uint32_t shortfall = 0;
        /// @brief the output parts alone. A slave that recovery brings to SAFE-OP gives
        /// its inputs again before the supervisor sees its new state.
        uint32_t least_shortfall = 0;

        bool operator==(const Outage &) const = default;
    };
    std::mutex outage_mu;
    Outage outage;
    std::atomic<uint64_t> outage_version{0};

    mutable std::mutex cycle_err_mu;
    /// @brief why the latest failed cycle failed.
    x::errors::Error cycle_err;

    void run();
    void supervise();
    /// @brief calls changed of each writer whose dropped commands changed, each time
    /// that drops_changed wakes it, until the bus stops.
    void report_drops();
    /// @brief wakes the reporter. Takes no lock, so the cycle thread can call it.
    void wake_reporter();
    /// @param mhz the bus rate in millihertz.
    /// @param settings the startup parameters of the opening task, keyed by position on
    /// the bus.
    /// @param start fails the start at its deadline, and ends the waits between tries
    /// when its cancel stops.
    [[nodiscard]] x::errors::Error start_locked(
        uint64_t mhz,
        const std::vector<SavedSlave> &saved,
        const Settings &settings,
        const Start &start
    );
    /// @brief returns the Configure settings of each slave on the latest scan, keyed by
    /// position. A slave in left_out is disabled.
    /// @returns errors::SLAVE_CONFIG_ERROR when two saved slaves that find one slave on
    /// the scan have different settings, or errors::ACTIVATION_ERROR when the serial
    /// number of that slave is unread and one of the two has a serial number, since a
    /// new scan can tell them apart.
    [[nodiscard]] std::pair<std::map<uint16_t, slave::Config>, x::errors::Error>
    plan_locked(const std::vector<SavedSlave> &saved) const;
    void stop_locked();
    /// @brief returns err, the error of the last pass of a failed start, as a sentence,
    /// then a sentence for each slave in left_out. The error ends with each distinct
    /// advice of the refusals in refused and left_out.
    static x::errors::Error start_error(
        const x::errors::Error &err,
        const std::map<uint16_t, slave::Refusal> &refused,
        const std::map<uint16_t, LeftOut> &left_out
    );
    /// @brief scans the stopped bus again. Requires mu.
    std::pair<std::vector<slave::DiscoveryResult>, x::errors::Error>
    rediscover_locked();
    /// @brief scans the bus. When no slave answers, forgets the slaves, so that each
    /// one gets a new restart time when a scan finds it again. Requires mu.
    std::pair<std::vector<slave::DiscoveryResult>, x::errors::Error> scan_locked();
    /// @brief scans the stopped bus again, with restarted as the slaves that restarted
    /// since the last scan. Requires mu.
    std::pair<std::vector<slave::DiscoveryResult>, x::errors::Error>
    rescan_locked(const std::set<uint16_t> &restarted);
    /// @brief returns how the bus changed since the last scan of the master, or no
    /// change when the master has no scan or cannot see a restart. Requires mu.
    std::pair<master::Change, x::errors::Error> changed_locked();
    /// @brief records now as the restart time of each slave in slaves that restarted
    /// names or that the last scan did not find, and gives each slave in slaves its
    /// time. Forgets the slaves that slaves lacks. Requires mu.
    void track_restarts_locked(const std::set<uint16_t> &restarted);
    [[nodiscard]] static RestartKey restart_key(const slave::Properties &props);
    /// @brief locks mu without waiting behind an open_reader or open_writer.
    /// @returns errors::SLAVE_CONFIG_ERROR at once while a task opens or runs the bus.
    std::pair<std::unique_lock<std::mutex>, x::errors::Error> lock_stopped();
    /// @brief returns the slave settings while the bus is stopped, read after the bus
    /// last stopped, or empty settings while it runs. Unlocks lock while the loader
    /// runs, since the loader can block, and locks it again as lock_for() does.
    /// @returns the error of lock_for() with lock unlocked when it cannot lock again.
    [[nodiscard]] std::pair<std::vector<SavedSlave>, x::errors::Error>
    read_slave_configs(std::unique_lock<std::mutex> &lock, const Start &start) const;
    [[nodiscard]] std::vector<x::telem::Rate> read_rates_locked() const;
    [[nodiscard]] std::vector<x::telem::Rate> write_rates_locked() const;
    /// @param mhz the bus rate in millihertz.
    void publish_schedule_locked(uint64_t mhz);
    /// @brief returns the bus rate in millihertz for tasks at reads and writes: the
    /// slowest rate they allow, or the current rate while a slave runs DC sync.
    /// @returns errors::RATE_MISMATCH when no rate serves them, or when a slave runs DC
    /// sync and the current rate does not serve them.
    [[nodiscard]] std::pair<uint64_t, x::errors::Error> rate_locked(
        const std::vector<x::telem::Rate> &reads,
        const std::vector<x::telem::Rate> &writes
    ) const;
    /// @brief stops the bus when no reader or writer is open, and otherwise moves it to
    /// the rate that rate_locked() gives the open ones.
    void reschedule_locked();
    /// @brief copies the staged outputs into the process image. Waits for write_mu when
    /// wait is true, and otherwise keeps the last outputs while a writer holds it.
    /// @param full whether the latest frame passed every slave. A slave that the
    /// supervisor still sees out may then be back with its command, so the drop waits
    /// for the supervisor.
    void write_outputs(bool wait, bool full);
    /// @brief drops each command that a slave out of OP did not take within
    /// common::MAX_COMMAND_AGE, and sets next_drop. Leaves an entry that another writer
    /// commanded later as it is. Requires write_mu.
    void drop_commands_locked(hs_clock::time_point now);
    /// @brief records which commands the slaves in OP took, and drops the old commands
    /// of the others. Called only by the supervisor, after a check that began when
    /// passed was the passed_version.
    void settle_commands(uint64_t passed);
    /// @brief returns why the latest failed cycle failed. A working counter error also
    /// names each slave that the latest check found out of OP. Call it only while the
    /// bus runs.
    [[nodiscard]] x::errors::Error cycle_error() const;
    /// @brief returns the offset of each entry in the process image.
    /// @returns errors::STATE_CHANGE_REFUSED for an entry on a left-out slave, or
    /// errors::PDO_MAPPING_ERROR when the image does not hold an entry.
    [[nodiscard]] std::pair<std::vector<pdo::Offset>, x::errors::Error>
    offsets_locked(const std::vector<pdo::Entry> &entries) const;
    /// @brief what join_locked() gives a new reader or writer.
    struct Joined {
        /// @brief the bus rate in millihertz.
        uint64_t mhz = 0;
        /// @brief the offset of each entry in the process image.
        std::vector<pdo::Offset> offsets;
        /// @brief why the bus did not apply the startup parameters of a slave that
        /// another program sets up, or an empty string.
        std::string unapplied;
    };
    /// @brief returns the bus rate and the offset of each entry once the bus runs at a
    /// rate that also serves rate as a read rate, or as a write rate when output is
    /// true. Starts the bus when it is stopped, with settings among the startup
    /// parameters, and stops it again on an error. Writes settings to a running bus.
    /// Fails with errors::SETTING_CONFLICT as check_settings_locked() does.
    [[nodiscard]] std::pair<Joined, x::errors::Error> join_locked(
        std::unique_lock<std::mutex> &lock,
        const std::vector<pdo::Entry> &entries,
        x::telem::Rate rate,
        bool output,
        const Settings &settings,
        const Start &start
    );
    /// @brief locks lock, a lock of mu, and polls it so that the wait ends at the
    /// deadline of start or when its cancel stops.
    /// @returns x::errors::CANCELLED when the cancel stops, or errors::ACTIVATION_ERROR
    /// when the deadline passes first.
    [[nodiscard]] x::errors::Error
    lock_for(std::unique_lock<std::mutex> &lock, const Start &start) const;
    std::pair<std::vector<slave::DiscoveryResult>, x::errors::Error> discover_locked();
    /// @brief returns the slaves of the running bus, and has the master read each
    /// starting slave again first. Requires mu.
    std::pair<std::vector<slave::DiscoveryResult>, x::errors::Error>
    running_slaves_locked();
    /// @returns errors::SETTING_CONFLICT when an open reader sets an object in settings
    /// to another value, apart from a slave that another program sets up.
    [[nodiscard]] x::errors::Error
    check_settings_locked(const Settings &settings) const;

    /// @brief whether another program sets up the slave at position, by the last scan.
    [[nodiscard]] bool shared_locked(uint16_t position) const;
    void close_input(const std::shared_ptr<Input> &input);
    void close_output(const std::shared_ptr<Output> &output);
    /// @brief returns the position of each slave of entries in ascending order, with
    /// the name that bus gives it.
    static std::vector<std::pair<uint16_t, std::string>> slaves_of(
        const std::vector<pdo::Entry> &entries,
        const std::vector<slave::DiscoveryResult> &bus
    );
    /// @brief the sentence that the warning of a reader or writer gives a slave out of
    /// OP, which is silent when it does not respond.
    static std::string
    out_of_op(uint16_t position, const std::string &name, bool silent);

public:
    /// @brief reads the samples the bus collects for a set of input entries.
    class Reader {
        Engine &engine;
        std::shared_ptr<Input> input;
        /// @brief the decoded values of one entry in a read.
        std::vector<uint8_t> values;
        /// @brief why samples were dropped, and when warning() last saw such a drop.
        struct Drop {
            std::string reason;
            std::chrono::steady_clock::time_point at;
        };
        Drop failed;
        Drop overflowed;
        /// @brief the drop of each slave in input->slaves, by index.
        std::vector<Drop> slave_drops;

    public:
        Reader(Engine &engine, std::shared_ptr<Input> input);
        ~Reader();

        Reader(const Reader &) = delete;
        Reader &operator=(const Reader &) = delete;

        /// @brief blocks until a full read of samples is ready, writes each entry's
        /// samples to the series of the same index in the frame, and writes the time of
        /// each sample's cycle to times. Returns early with fewer samples when the bus
        /// delivers less than a read within twice its duration. Returns NIL with no
        /// samples when the breaker stops, or when the bus lost a slave of the reader
        /// for the whole read. A cycle that only the slaves out of OP fall short in
        /// drops the samples of only the readers of those slaves.
        /// @returns errors::CYCLE_FAILED when failed cycles dropped every sample, or
        /// errors::CYCLE_OVERRUN when the bus delivered nothing.
        [[nodiscard]] x::errors::Error read(
            const x::breaker::Breaker &brk,
            x::telem::Frame &frame,
            x::telem::Series &times
        );

        /// @brief explains, in full sentences, why samples were dropped, or returns an
        /// empty string when none were. Each reason stays in the warning for 10 seconds
        /// after the last call that saw it, so a task that keeps dropping keeps one
        /// warning.
        [[nodiscard]] std::string warning();

        /// @brief returns why the bus did not apply startup parameters when the reader
        /// opened, in full sentences, or an empty string.
        [[nodiscard]] const std::string &unapplied() const {
            return this->input->unapplied;
        }
    };

    /// @brief proxy for writing output data to the EtherCAT cycle engine. The engine
    /// drops a command that its slave does not take within common::MAX_COMMAND_AGE, and
    /// the entry goes back to the latest value that the slave took. Destroying the
    /// writer leaves its entries at their stop values until another writer commands
    /// them or the bus stops, and the bus sends them before the slaves leave OP.
    class Writer {
        Engine &engine;
        std::shared_ptr<Output> output;

    public:
        /// @brief a PDO entry a writer commands.
        struct Entry {
            /// @brief the entry's location and type in the process image.
            pdo::Entry entry;
            /// @brief the value the entry takes when the writer closes.
            x::telem::SampleValue stop_value;
        };

        /// @brief RAII batch writer that holds the write lock for multiple writes.
        class Transaction {
            Engine &engine;
            std::unique_lock<std::mutex> lock;
            const Writer &writer;
            /// @brief when the transaction started.
            hs_clock::time_point at;

        public:
            explicit Transaction(const Writer &writer);
            Transaction(const Transaction &) = delete;
            Transaction &operator=(const Transaction &) = delete;
            Transaction(Transaction &&) = delete;
            Transaction &operator=(Transaction &&) = delete;

            /// @brief writes a value to a specific PDO entry by index.
            /// @param at when the command arrived, from which the engine ages it.
            /// Without it, the age counts from the start of the transaction.
            [[nodiscard]] x::errors::Error write(
                size_t pdo_index,
                const x::telem::SampleValue &value,
                std::optional<hs_clock::time_point> at = std::nullopt
            ) const;
        };

        Writer(Engine &engine, std::shared_ptr<Output> output);
        ~Writer();

        Writer(const Writer &) = delete;
        Writer &operator=(const Writer &) = delete;

        /// @brief creates a transaction for writing multiple PDO entries under a lock.
        /// Ends the warning of each slave of the writer that returned to OP.
        [[nodiscard]] Transaction open_tx() const;

        /// @brief returns why the bus did not apply startup parameters when the writer
        /// opened, in full sentences, or an empty string.
        [[nodiscard]] const std::string &unapplied() const {
            return this->output->unapplied;
        }
        /// @brief explains, in full sentences, which slaves of the writer are out of
        /// OP, and which returned since the latest open_tx(), or returns an empty
        /// string. Thread-safe. Do not call it while a transaction is open.
        [[nodiscard]] std::string warning() const;

        /// @brief returns the index of each entry whose slave did not take a command in
        /// time and has taken no later one. Thread-safe. Do not call it while a
        /// transaction is open.
        [[nodiscard]] std::vector<size_t> dropped() const;

        /// @brief an entry whose command the engine dropped.
        struct Drop {
            /// @brief the index of the entry.
            size_t entry = 0;
            /// @brief the latest value that the slave took, as the type of the entry.
            x::telem::SampleValue taken;
        };

        /// @brief returns each command dropped since the last call that no later
        /// command of the writer replaced. Thread-safe. Do not call it while a
        /// transaction is open.
        [[nodiscard]] std::vector<Drop> take_drops() const;
    };

    /// @brief constructs an Engine that runs the bus of master on the network interface
    /// iface.
    Engine(
        std::string iface,
        std::shared_ptr<master::Master> master,
        Config config = {}
    );

    ~Engine();

    Engine(const Engine &) = delete;
    Engine &operator=(const Engine &) = delete;

    /// @brief returns a start that fails Config::start_timeout from now, or when cancel
    /// stops.
    /// @param report receives each step of the start, or nullptr. It must not block.
    [[nodiscard]] Start begin_start(
        x::breaker::Breaker &cancel,
        std::function<void(const Step &)> report = nullptr
    ) const;

    /// @brief opens a reader that collects a sample of the entries every 1 /
    /// sample_rate seconds and returns samples_per_read samples per read. Starts the
    /// bus when it is not running. Writes settings to the slaves before the first
    /// sample: in PRE-OP when it starts the bus, and on the running bus otherwise. The
    /// slaves keep the settings when the reader closes. A slave that another program
    /// sets up gets no settings.
    /// @returns errors::RATE_MISMATCH when sample_rate is under 0.001 Hz, when no bus
    /// rate suits every open task, or when a slave runs DC sync and its fixed bus rate
    /// does not suit the reader. errors::PDO_MAPPING_ERROR when an entry is not in the
    /// process image. errors::SETTING_CONFLICT when an open reader sets an object to
    /// another value, or when the master cannot change a setting on the running bus.
    /// errors::STARTUP_PARAMETER_ERROR when a slave rejects or fails to read a
    /// setting on the running bus, or the error that kept the bus from starting.
    /// errors::ACTIVATION_ERROR when the deadline of start passes before the bus
    /// starts, and x::errors::CANCELLED when its cancel stops first.
    [[nodiscard]] std::pair<std::unique_ptr<Reader>, x::errors::Error> open_reader(
        const std::vector<pdo::Entry> &entries,
        x::telem::Rate sample_rate,
        size_t samples_per_read,
        const Start &start,
        const Settings &settings = {}
    );

    /// @brief opens a writer for the entries. The bus cycles at least as fast as
    /// execution_rate while the writer is open. Starts the bus when it is not running.
    /// An entry that a closed writer left at its stop value keeps that value until the
    /// new writer commands one. A slave out of OP takes the latest values when it
    /// returns, apart from the commands that the engine dropped. The engine calls
    /// changed on a thread of its own after a slave of the writer leaves or returns to
    /// OP, and after a change to Writer::dropped(). Writer::warning() then tells which
    /// slave. Two calls never overlap. changed must not block or call the engine.
    /// @returns errors::RATE_MISMATCH when no bus rate suits every open task, or when a
    /// slave runs DC sync and its fixed bus rate does not suit the writer.
    /// errors::PDO_MAPPING_ERROR when an entry is not in the process image, or the
    /// error that kept the bus from starting. errors::ACTIVATION_ERROR and
    /// x::errors::CANCELLED as open_reader gives them.
    [[nodiscard]] std::pair<std::unique_ptr<Writer>, x::errors::Error> open_writer(
        const std::vector<Writer::Entry> &entries,
        x::telem::Rate execution_rate,
        const Start &start,
        std::function<void()> changed = nullptr
    );

    /// @brief returns the name that messages to the user give the network, as
    /// master::Master::name() gave it when the engine was made.
    [[nodiscard]] const std::string &name() const { return this->network_name; }

    /// @brief returns true while the bus runs.
    [[nodiscard]] bool running() const { return this->bus.running(); }

    /// @brief returns the rate the bus cycles at, or zero when it is not running.
    [[nodiscard]] x::telem::Rate cycle_rate() const;

    /// @brief returns the slaves on the bus. While the bus is stopped, discovers them
    /// again when they changed since the last discovery, as when a slave restarts or is
    /// plugged in. While it runs, reads each starting slave again. Thread-safe.
    [[nodiscard]] std::pair<std::vector<slave::DiscoveryResult>, x::errors::Error>
    discover();

    /// @brief returns the slaves on the bus as discover() does, for a task start.
    /// @returns errors::ACTIVATION_ERROR when the deadline of start passes while
    /// another task starts the bus, and x::errors::CANCELLED when its cancel stops
    /// first.
    [[nodiscard]] std::pair<std::vector<slave::DiscoveryResult>, x::errors::Error>
    discover(const Start &start);

    /// @brief returns the slaves on the bus, and discovers them again while the bus is
    /// stopped. Thread-safe.
    [[nodiscard]] std::pair<std::vector<slave::DiscoveryResult>, x::errors::Error>
    rediscover();

    /// @brief returns the parameters to write to a slave that configure found, or the
    /// error that stops the write.
    using Parameters = std::function<
        std::pair<std::vector<slave::StartupParameter>, x::errors::Error>(
            const slave::DiscoveryResult &
        )>;

    /// @brief finds slave on the stopped bus by its vendor, product, and serial number,
    /// or by its position when it has no serial number. Then writes what parameters
    /// returns for it, and discovers the slaves again so that they show the change.
    /// Writes nothing when parameters returns none. Thread-safe.
    /// @returns errors::SLAVE_CONFIG_ERROR at once while a task opens or runs the bus,
    /// or when slave is not on the bus. Otherwise the error of parameters or the write.
    [[nodiscard]] x::errors::Error
    configure(const slave::Properties &slave, const Parameters &parameters);

    /// @brief reads an object of at most four bytes from the slave at position on the
    /// running bus, as an unsigned value. Thread-safe.
    /// @returns coe::read_error() when the read fails.
    [[nodiscard]] std::pair<uint32_t, x::errors::Error>
    read(uint16_t position, uint16_t index, uint8_t sub_index);

    /// @brief returns the latest condition of each enabled slave, then each left-out
    /// slave with its refusal, or an empty list when the bus is not running.
    [[nodiscard]] std::vector<slave::Health> health() const;
};
}
