// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <cstdint>
#include <functional>
#include <map>
#include <memory>
#include <optional>
#include <set>
#include <span>
#include <string>
#include <string_view>
#include <unordered_map>
#include <utility>
#include <vector>

#include "x/cpp/breaker/breaker.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/telem/telem.h"

#include "driver/ethercat/dc/dc.h"
#include "driver/ethercat/errors/errors.h"
#include "driver/ethercat/pdo/pdo.h"
#include "driver/ethercat/slave/slave.h"

namespace driver::ethercat::master {
/// @brief the distributed clock epoch, 2000-01-01, as a Unix timestamp.
inline const x::telem::Timestamp DC_EPOCH(x::telem::SECOND * 946684800);

/// @brief the most frames that a master keeps in flight after a send(), so a caller
/// can reserve room for their results.
constexpr size_t MAX_FRAMES_IN_FLIGHT = 32;

/// @brief how long a master keeps a frame in flight after its send(). It is a time,
/// not a count of frames, since an adapter holds frames back for the same time at any
/// rate.
inline const x::telem::TimeSpan MAX_FRAME_AGE = x::telem::MILLISECOND * 10;

/// @brief how many frames a master keeps in flight at any age, so a frame of a slow bus
/// gets more than one receive().
constexpr size_t MIN_FRAMES_IN_FLIGHT = 3;

/// @brief information about an available EtherCAT master or network.
struct Info {
    /// @brief unique identifier for this master (e.g., "igh:0" or "eth0").
    std::string key;
    /// @brief human-readable description.
    std::string description;
};

/// @brief what activate() starts the bus with.
struct Plan {
    /// @brief the period of one bus cycle.
    x::telem::TimeSpan period;
    /// @brief the settings of each slave, keyed by position. A slave missing from it
    /// uses the defaults of slave::Config.
    std::map<uint16_t, slave::Config> slaves;
    /// @brief ends activate() early with x::errors::CANCELLED once it stops, or
    /// nullptr. A master whose wait for OP has no fixed length must obey it.
    const x::breaker::Breaker *cancel = nullptr;
    /// @brief called in activate() with the number of slaves in OP and the number of
    /// slaves each time more reach OP, or nullptr. A master need not call it.
    std::function<void(size_t operational, size_t total)> progress;
};

/// @brief what one slave adds to the working counter of a full cycle.
struct WorkingCounterShare {
    /// @brief what the slave adds when it takes its outputs.
    uint32_t outputs = 0;
    /// @brief what the slave adds when it gives its inputs, which it also does in
    /// SAFE-OP.
    uint32_t inputs = 0;

    bool operator==(const WorkingCounterShare &) const = default;
};

/// @brief the process data of a bus that activate() starts. The spans stay valid until
/// deactivate().
struct Image {
    /// @brief the inputs (TxPDO, slave to master).
    std::span<const uint8_t> inputs;
    /// @brief the outputs (RxPDO, master to slave).
    std::span<uint8_t> outputs;
    /// @brief the offset of each mapped entry.
    pdo::Offsets offsets;
    /// @brief why the master did not map an entry, keyed by entry.
    std::unordered_map<pdo::Key, x::errors::Error, pdo::KeyHash> errors;
    /// @brief the DC registers of each enabled slave whose SYNC0 events the master
    /// starts.
    std::vector<dc::Registers> dc_sync;
    /// @brief the position of the slave whose clock dc_time() reads, or nullopt when
    /// dc_time() reads none.
    std::optional<uint16_t> reference_clock;
    /// @brief the slaves with the layouts that their startup parameters set.
    std::vector<slave::DiscoveryResult> slaves;
    /// @brief what each enabled slave adds to the working counter of a full cycle,
    /// keyed by position. A slave with no process data adds nothing.
    std::map<uint16_t, WorkingCounterShare> working_counter_shares;

    /// @brief returns the offset of entry.
    /// @returns errors::PDO_MAPPING_ERROR when the master did not map the entry, or
    /// mapped it with another bit length.
    [[nodiscard]] std::pair<pdo::Offset, x::errors::Error>
    offset(const pdo::Entry &entry) const {
        const pdo::Key key{
            entry.slave_position,
            entry.index,
            entry.sub_index,
            entry.is_input
        };
        if (const auto it = this->errors.find(key); it != this->errors.end())
            return {{}, it->second};
        return pdo::find_offset(this->offsets, entry);
    }
};

/// @brief the outcome of activate().
struct Activation {
    /// @brief NIL when every enabled slave reached OP.
    x::errors::Error err;
    /// @brief why each slave refused a state, or why the master refused to start it,
    /// keyed by position.
    std::map<uint16_t, slave::Refusal> refusals;
};

/// @brief how the slaves on the bus differ from those of the last scan.
struct Change {
    /// @brief true when another number of slaves answers, a slave restarted, or (IgH)
    /// another model is at a position, so that the bus needs a new scan.
    bool stale = false;
    /// @brief the positions of the slaves that fell below their state at the scan, as
    /// after a restart.
    std::set<uint16_t> restarted;
};

/// @brief abstract interface for an EtherCAT master.
class Master {
public:
    virtual ~Master() = default;

    /// @brief returns the name that messages to the user give the network, such as
    /// "Ethernet 2" for a Windows adapter.
    [[nodiscard]] virtual std::string name() const = 0;

    /// @brief opens the master and discovers the slaves on the bus. Until deactivate(),
    /// a later call finds no new slaves, but reads again each slave that has left INIT
    /// since a read found it starting. Safe to call from one thread while another runs
    /// receive() and send().
    [[nodiscard]]
    virtual std::pair<std::vector<slave::DiscoveryResult>, x::errors::Error> scan() = 0;

    /// @brief compares the slaves on the bus with those of the last scan(). Valid
    /// between scan() and deactivate().
    [[nodiscard]] virtual std::pair<Change, x::errors::Error> changed() = 0;

    /// @brief returns true when changed() reports the slaves that restarted. The IgH
    /// master scans the bus again by itself, so it sees only another number of slaves
    /// or another model at a position, and no restart.
    [[nodiscard]] virtual bool restarts_visible() const = 0;

    /// @brief maps the process data of every enabled slave, calls start_cycle with the
    /// image once send() and receive() work, starts the DC sync of each slave in a DC
    /// mode, then moves the enabled slaves to OP while the caller cycles the bus. After
    /// an error, the caller stops the cycle it started before it calls deactivate().
    /// Valid after scan().
    /// @returns errors::SLAVE_CONFIG_ERROR when the DC mode of a slave gives values its
    /// registers cannot hold at the period, or errors::STATE_CHANGE_REFUSED when a
    /// slave refuses SAFE-OP or OP. errors::ACTIVATION_ERROR with a refusal for a used
    /// slave with no identity, after start_cycle only when another slave has process
    /// data.
    [[nodiscard]] virtual Activation activate(
        const Plan &plan,
        const std::function<void(const Image &)> &start_cycle
    ) = 0;

    /// @brief stops cyclic communication and closes the master.
    virtual void deactivate() = 0;

    /// @brief receives the oldest frame that a send() sent and no receive() took, and
    /// processes its inputs. Returns errors::FRAME_IN_FLIGHT when the frame has not
    /// come back and the master keeps it in flight, so a later receive() takes it.
    /// Each send(), failed or not, gets exactly one result other than FRAME_IN_FLIGHT,
    /// in send order. Once the oldest frame is MAX_FRAME_AGE old and
    /// MIN_FRAMES_IN_FLIGHT frames are in flight, or once MAX_FRAMES_IN_FLIGHT frames
    /// are in flight, the master drops it and returns an error in place of
    /// FRAME_IN_FLIGHT. The error stays valid until the next receive() or deactivate().
    [[nodiscard]] virtual const x::errors::Error &receive() = 0;

    /// @brief queues output data and sends to the EtherCAT network.
    [[nodiscard]] virtual x::errors::Error send() = 0;

    /// @brief returns how far the working counter of the latest receive() fell short of
    /// a full cycle, or nullopt when the master cannot tell. Valid after a receive()
    /// that returns errors::WORKING_COUNTER_ERROR. A lost frame can take more than the
    /// shares of the slaves that missed the cycle.
    [[nodiscard]] virtual std::optional<uint32_t> shortfall() const = 0;

    /// @brief returns the positions, in ascending order, of the enabled slaves whose
    /// inputs in the latest receive() hold no data: a slave that the frames of the
    /// cycle found below SAFE-OP, or whose AL status or process data did not come back.
    /// It can also hold a slave with no inputs whose process data did not come back.
    /// Empty when the master reads no state in each cycle, or no frame came back. Valid
    /// until the next receive(), and only on the thread that calls it.
    [[nodiscard]] virtual std::span<const uint16_t> inputless() const = 0;

    /// @brief returns the distributed clock system time, as a Unix timestamp, at which
    /// the latest received frame passed the reference clock. Returns nullopt when no
    /// enabled slave has a distributed clock or the master does not read it. The DC
    /// clock is not aligned to the host clock. Valid after a receive() that returns
    /// NIL, or errors::WORKING_COUNTER_ERROR while the slaves move to OP. After that, a
    /// short frame can miss the reference clock and leave the previous time.
    [[nodiscard]] virtual std::optional<x::telem::Timestamp> dc_time() const = 0;

    /// @brief reads the condition of each enabled slave. Safe to call from one thread
    /// while another runs receive() and send(). Valid between activate() and
    /// deactivate().
    /// @returns the condition of each enabled slave.
    [[nodiscard]] virtual std::vector<slave::Health>
    check(const x::breaker::Breaker &breaker) = 0;

    /// @brief takes the next step to bring the slaves that the latest check() found out
    /// of OP back to it. A round of calls gives each of these slaves its step, and at
    /// most one step of a call blocks. That step can block for seconds, such as while a
    /// slave restores its clock. Takes no further step once breaker stops. Call it from
    /// the thread that calls check().
    /// @returns true when the caller should call check() and recover() again at once,
    /// or false when it should wait before that.
    virtual bool recover(const x::breaker::Breaker &breaker) = 0;

    /// @brief writes parameters to the slave at position, in order. On a running bus, a
    /// master that can also adds them to the startup parameters of the slave, so it
    /// writes them again when the slave restarts. Safe to call from one thread while
    /// another runs receive() and send(). Valid between scan() and deactivate().
    /// @returns errors::STARTUP_PARAMETER_ERROR when the slave rejects a parameter. The
    /// parameters before it stay on the slave. errors::SETTING_CONFLICT when the master
    /// cannot change a parameter on the running bus.
    [[nodiscard]] virtual x::errors::Error write(
        uint16_t position,
        const std::vector<slave::StartupParameter> &parameters
    ) = 0;

    /// @brief reads an object of at most four bytes from the slave at position, as an
    /// unsigned value. Safe to call from one thread while another runs receive() and
    /// send(). Valid between scan() and deactivate().
    /// @returns coe::read_error() when the read fails.
    [[nodiscard]] virtual std::pair<uint32_t, x::errors::Error>
    read(uint16_t position, uint16_t index, uint8_t sub_index) = 0;
};

/// @brief abstract interface for discovering and creating EtherCAT masters.
class Manager {
public:
    virtual ~Manager() = default;

    /// @brief returns all available EtherCAT masters.
    [[nodiscard]] virtual std::vector<Info> enumerate() = 0;

    /// @brief creates a master for the given key.
    [[nodiscard]] virtual std::pair<std::shared_ptr<Master>, x::errors::Error>
    create(const std::string &key) = 0;
};

}
