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
#include <condition_variable>
#include <list>
#include <memory>
#include <mutex>
#include <optional>
#include <set>
#include <string>
#include <thread>
#include <unordered_map>
#include <unordered_set>
#include <vector>

#include "client/cpp/channel/channel.h"
#include "client/cpp/task/task.h"
#include "x/cpp/errors/errors.h"
#include "x/cpp/json/json.h"
#include "x/cpp/telem/frame.h"

#include "driver/common/input.h"
#include "driver/common/status.h"
#include "driver/task/task.h"

namespace driver::common {
/// @brief returns the hash of all that makes the value of in before its tare: its
/// settings and its curve. A stored tare applies only while this hash stays the same.
std::string hash(const Input &in);

/// @brief how long a tare waits for the values of its channels.
constexpr std::chrono::minutes MAX_TARE_WAIT{2};

/// @brief how long after MAX_TARE_WAIT the Core can still store the tare. A command is
/// answered within the sum of both, so a client that waits longer gets the answer.
constexpr std::chrono::seconds MAX_TARE_STORE{20};

/// @brief subtracts from each channel the average of its samples in the first frame
/// after its tare. The Core stores each tare before it applies, so a tare that applies
/// is still there after a deploy or a restart. The thread that reads never waits for
/// the Core.
class Tare {
    /// @brief a channel that can take a tare.
    struct Tareable {
        std::string name;
        /// @brief the hash of the input that fills the channel.
        std::string input;
        /// @brief whether the channel holds floats, so it is not digital.
        bool is_float;
    };

    /// @brief a command that waits for values or for the Core.
    struct Request {
        std::string cmd_key;
        /// @brief what the answer to a failed command says.
        std::string failure;
        /// @brief the channels that had no value yet.
        std::unordered_set<synnax::channel::Key> waiting;
        /// @brief when the wait for values ends. The Core has MAX_TARE_STORE more.
        std::chrono::steady_clock::time_point deadline;
        /// @brief the tares that the Core does not store yet.
        std::vector<synnax::task::Tare> measured;
        /// @brief the channels whose tares the Core did not remove yet.
        std::vector<synnax::channel::Key> cleared;
        bool answered = false;

        /// @returns true when the writer has something to send or to answer.
        [[nodiscard]] bool ready() const {
            return this->waiting.empty() || !this->measured.empty() ||
                   !this->cleared.empty();
        }
    };

    /// @brief an answer to a command whose channels had no value.
    struct Answer {
        std::string cmd_key;
        x::errors::Error err;
    };

    std::shared_ptr<task::Context> ctx;
    StatusHandler &state;
    const std::chrono::steady_clock::duration max_wait;
    /// @brief the number channels of the task.
    std::unordered_map<synnax::channel::Key, Tareable> channels;

    /// @brief guards every member below. Never held during a call to the Core.
    std::mutex mu;
    std::condition_variable cv;
    /// @brief the offsets that apply, each stored in the Core.
    std::unordered_map<synnax::channel::Key, double> offsets;
    /// @brief the commands with no answer, oldest first. Only the writer removes one.
    std::list<Request> requests;
    /// @brief names the channels that lost their tare in the last deploy.
    std::set<std::string> lost;
    /// @brief the channels of the stored tares that no longer apply. The Core removes
    /// them once the task is installed.
    std::vector<synnax::channel::Key> stale;
    /// @brief why the task could not read its tares again after a deploy.
    x::errors::Error read_err;
    /// @brief whether the task runs, so that its channels get values.
    bool running = false;
    bool closing = false;
    /// @brief sends the requests to the Core. Starts with the first one.
    std::thread writer;

    /// @returns the channels that args name, which can be none.
    [[nodiscard]] std::pair<std::vector<synnax::channel::Key>, x::errors::Error>
    parse_keys(const x::json::json::object_t &args) const;

    /// @brief applies the stored tares, except one whose input changed or whose channel
    /// the task does not read. Requires mu.
    void load(const std::vector<synnax::task::Tare> &stored);

    /// @brief queues req for the writer, and starts its time. Requires mu.
    void push(Request req);

    /// @brief ends the wait of req for values. Requires mu.
    /// @returns the channels that had none, for the answer. Empty when req does not
    /// wait or has its answer.
    std::set<std::string> stop_waiting(Request &req);

    /// @brief sends the requests in order until the tare closes.
    void write();

    /// @brief stores tares and removes the tares of cleared in the Core.
    /// @returns an error that says so when it is not known whether the Core did.
    [[nodiscard]] x::errors::Error send(
        const std::vector<synnax::task::Tare> &tares,
        const std::vector<synnax::channel::Key> &cleared,
        std::chrono::steady_clock::time_point deadline
    ) const;

    /// @brief waits until a request changes, or ends the wait of the requests whose
    /// time is up.
    /// @param lock holds mu.
    void wait(std::unique_lock<std::mutex> &lock);

    /// @brief shows or hides the warning about the tares that the last deploy found.
    void show_warning();

public:
    /// @brief applies the tares that the task had when the Driver read it, except one
    /// whose input changed. Sends nothing to the Core.
    /// @param inputs the inputs of the task. Only number channels take a tare.
    /// @param state answers the commands. It must outlive the tare.
    /// @param max_wait how long a command waits for values.
    Tare(
        std::shared_ptr<task::Context> ctx,
        const std::vector<Input> &inputs,
        StatusHandler &state,
        std::chrono::steady_clock::duration max_wait = MAX_TARE_WAIT
    );

    ~Tare();

    Tare(const Tare &) = delete;
    Tare &operator=(const Tare &) = delete;

    /// @brief tares the channels that args name, or all float channels, with their next
    /// values. Without the limit to floats, a digital input that is on would read as
    /// off. Answers cmd_key once the Core stores every tare, or with an error when
    /// the task does not run. A channel tares as soon as it has a value, so one that is
    /// silent does not hold the others back. The answer names the channels that had no
    /// value in time, and they keep their old tare. Gives up on the Core at last
    /// MAX_TARE_STORE after that.
    void tare(const std::string &cmd_key, const x::json::json::object_t &args);

    /// @brief removes the tares of the channels that args name, or of all channels.
    /// Answers cmd_key once the Core removed them.
    void clear(const std::string &cmd_key, const x::json::json::object_t &args);

    /// @brief removes the stored tares that no longer apply from the Core. Call once
    /// the task is installed, because a build that fails must remove nothing.
    /// @param replaced whether the task replaced a live instance. That one can have
    /// changed the tares, so this reads them again first.
    void installed(bool replaced);

    /// @brief starts to take tares, and shows which channels lost theirs in the last
    /// deploy. Call before the first transform of a run.
    void begin_run();

    /// @brief answers each command that waits for a value with an error, because the
    /// task stopped, and forgets which channels lost their tare. Does nothing when no
    /// run began.
    void end_run();

    /// @brief measures the tares that wait for a value from fr, then subtracts the
    /// offset of each channel in fr.
    void transform(const x::telem::Frame &fr);
};
}
