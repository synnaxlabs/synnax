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
#include <atomic>
#include <mutex>
#include <optional>
#include <string>
#include <thread>
#include <unordered_map>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/status/status.h"
#include "client/cpp/synnax.h"
#include "client/cpp/task/json.gen.h"
#include "x/cpp/breaker/breaker.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/filter/types.gen.h"
#include "x/cpp/json/json.h"
#include "x/cpp/loop/loop.h"
#include "x/cpp/strings/strings.h"
#include "x/cpp/thread/thread.h"

#include "driver/common/status.h"
#include "driver/common/sync.h"
#include "driver/errors/errors.h"
#include "driver/pipeline/base.h"
#include "driver/pipeline/control.h"
#include "driver/task/task.h"

namespace driver::common {
/// @brief the default rate to scan for devices.
const auto DEFAULT_SCAN_RATE = x::telem::Rate(x::telem::SECOND * 5);

/// @brief common scan task configuration shared across device discovery tasks.
/// Wraps the schema-generated scan config (rate, disabled) so the field set has a
/// single definition in the Oracle schema.
struct ScanTaskConfig : ::synnax::task::ScanConfig {
    ScanTaskConfig() = default;

    explicit ScanTaskConfig(x::json::Parser &cfg):
        ::synnax::task::ScanConfig(::synnax::task::ScanConfig::parse(cfg)) {}
};

/// @brief reads the key of the server that a status is about.
struct ServerKey {
    template<typename Status>
    const auto &operator()(const Status &status) const {
        return status.details.server;
    }
};

/// @brief sets statuses, named after their servers, and starts each description with a
/// capital. It drops each status whose server is not in current, as a server can move
/// or go away during a slow probe.
/// @param key_of reads the key of the server that a status is about.
template<typename Server, typename Status, typename KeyOf = ServerKey>
x::errors::Error set_server_statuses(
    const synnax::status::Client &client,
    const std::vector<Server> &current,
    std::vector<Status> &statuses,
    const KeyOf &key_of = {}
) {
    std::unordered_map<std::string, const Server *> by_key;
    for (const auto &server: current)
        by_key[server.key.to_string()] = &server;
    std::erase_if(statuses, [&](Status &status) {
        const auto it = by_key.find(key_of(status).to_string());
        if (it == by_key.end()) return true;
        status.name = it->second->name;
        status.description = x::strings::start_sentence(std::move(status.description));
        return false;
    });
    if (statuses.empty()) return x::errors::NIL;
    return client.set(statuses);
}

struct ScannerContext {
    /// @brief the number of scans run before the current one.
    std::size_t count = 0;
};

/// @brief the log prefix of a scanner and the signals that it watches.
struct ScannerConfig {
    /// @brief Log prefix for this scanner (e.g., "[opc] ", "[ni] ").
    std::string log_prefix;
    /// @brief the names of the channels whose frames go to Scanner::on_signal.
    std::vector<std::string> signals;
};

struct Scanner {
    virtual ~Scanner() = default;

    /// @brief Returns the scanner configuration.
    [[nodiscard]] virtual ScannerConfig config() const = 0;

    /// @brief Lifecycle method called when the scan task starts.
    virtual x::errors::Error start() { return x::errors::NIL; }

    /// @brief Lifecycle method called when the scan task stops.
    virtual x::errors::Error stop() { return x::errors::NIL; }

    /// @brief Periodic scan method to discover/update devices. Returns
    /// PARTIAL_SCAN_ERROR when part of the scan fails.
    virtual x::errors::Error scan(const ScannerContext &ctx) = 0;

    /// @brief returns the data that the status of the scan task carries, such as a
    /// problem of the last scan that the user can fix from the Console. The scan task
    /// reads it right after each scan(), and sends it with the result of that scan.
    [[nodiscard]] virtual std::optional<x::json::json::object_t> status_data() const {
        return std::nullopt;
    }

    /// @brief handles a command that the scan task does not know. Returns true when it
    /// handled the command and answered it with its own status.
    virtual bool exec(
        synnax::task::Command &cmd,
        const synnax::task::Task &task,
        const std::shared_ptr<task::Context> &ctx
    ) {
        return false;
    }

    /// @brief called from the signal thread with each series that a channel in
    /// config().signals carries. It runs concurrently with scan() and exec(), so the
    /// scanner synchronizes its own state.
    virtual void
    on_signal(const synnax::channel::Channel &ch, const x::telem::Series &series) {}
};

struct ClusterAPI {
    virtual ~ClusterAPI() = default;

    virtual std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error>
    open_streamer(synnax::framer::StreamerConfig config) = 0;

    virtual std::pair<std::vector<synnax::channel::Channel>, x::errors::Error>
    retrieve_channels(const std::vector<std::string> &names) = 0;
};

struct SynnaxClusterAPI final : ClusterAPI {
    std::shared_ptr<synnax::Synnax> client;
    synnax::channel::Channel state_channel;
    std::unique_ptr<synnax::framer::Writer> state_writer;

    explicit SynnaxClusterAPI(const std::shared_ptr<synnax::Synnax> &client):
        client(client) {}

    std::pair<std::unique_ptr<pipeline::Streamer>, x::errors::Error>
    open_streamer(synnax::framer::StreamerConfig config) override {
        auto [s, err] = this->client->telem.open_streamer(config);
        if (err) return {nullptr, err};
        return {
            std::make_unique<pipeline::SynnaxStreamer>(std::move(s)),
            x::errors::NIL
        };
    }

    std::pair<std::vector<synnax::channel::Channel>, x::errors::Error>
    retrieve_channels(const std::vector<std::string> &names) override {
        return this->client->channels.retrieve(names);
    }
};

class ScanTask final : public task::Task, public pipeline::Base {
    const synnax::task::Task task;
    x::loop::Timer timer;
    const bool is_disabled;
    std::unique_ptr<Scanner> scanner;
    std::shared_ptr<task::Context> ctx;
    /// @brief guards status, start_cmd, stop_cmd, and closed. The scan thread and the
    /// command thread both send the status.
    std::mutex status_mu;
    /// @brief true once a stop before a reconfigure starts. The task can be deleted or
    /// moved, so it sends no more statuses.
    bool closed = false;
    /// @brief the status of the task. It never holds a command key, so a status sent
    /// by one thread cannot answer the command of the other.
    synnax::task::Status status;
    /// @brief the key of the start command that run() answers.
    std::string start_cmd = driver::task::NO_COMMAND;
    /// @brief the key of the stop command that run() answers.
    std::string stop_cmd = driver::task::NO_COMMAND;
    /// @brief whether the scanner answered a command with a status of its own since the
    /// last scan started.
    std::atomic<bool> status_replaced = false;
    /// @brief the error of a scan, with the scanner data read right after it.
    struct ScanResult {
        x::errors::Error err;
        std::optional<x::json::json::object_t> data;
    };
    ScannerContext scanner_ctx;
    std::unique_ptr<ClusterAPI> client;
    std::string log_prefix;

    /// @brief the channels of config().signals by key.
    std::unordered_map<synnax::channel::Key, synnax::channel::Channel> scanner_signals;
    std::unique_ptr<pipeline::Streamer> signal_streamer;
    std::thread signal_thread;
    std::mutex mu;

    /// @brief sends the current status as the answer to cmd_key.
    void send_status(const std::string &cmd_key) {
        std::lock_guard lock(this->status_mu);
        this->send_status_locked(cmd_key);
    }

    /// @brief implements send_status. Requires status_mu.
    void send_status_locked(const std::string &cmd_key) {
        if (this->closed) return;
        this->status.time = x::telem::Timestamp::now();
        this->status.details.cmd = cmd_key;
        this->ctx->set_status(this->status);
        this->status.details.cmd = driver::task::NO_COMMAND;
    }

    /// @brief sets the variant, text, and scanner data of the status, then sends it as
    /// the answer to cmd_key.
    void send_status(
        const std::string &cmd_key,
        const std::string &variant,
        const std::string &message,
        const std::string &description = "",
        const std::optional<x::json::json::object_t> &data = std::nullopt
    ) {
        std::lock_guard lock(this->status_mu);
        this->set_status_locked(cmd_key, variant, message, description, data);
    }

    /// @brief implements send_status with a new variant and text. Requires status_mu.
    void set_status_locked(
        const std::string &cmd_key,
        const std::string &variant,
        const std::string &message,
        const std::string &description = "",
        const std::optional<x::json::json::object_t> &data = std::nullopt
    ) {
        this->status.variant = variant;
        this->status.message = message;
        this->status.description = description;
        this->status.details.data = data;
        this->send_status_locked(cmd_key);
    }

    /// @brief sets whether the status shows the scan task as running.
    void set_running(const bool running) {
        std::lock_guard lock(this->status_mu);
        this->status.details.running = running;
    }

    void set_cmd(std::string &cmd, const std::string &key) {
        std::lock_guard lock(this->status_mu);
        cmd = key;
    }

    /// @brief returns cmd and clears it.
    std::string take_cmd(std::string &cmd) {
        std::lock_guard lock(this->status_mu);
        return std::exchange(cmd, driver::task::NO_COMMAND);
    }

    /// @brief answers a start or a stop that changes nothing with the disabled status,
    /// or with the current status when the scan task is enabled.
    void send_unchanged(const std::string &cmd_key) {
        if (this->is_disabled)
            this->send_status(
                cmd_key,
                synnax::status::VARIANT_DISABLED,
                "Scanner disabled",
                "Enable the scanner to scan for devices."
            );
        else
            this->send_status(cmd_key);
    }

    /// @brief sends a warning when the scan error changes, and a success once scans
    /// recover. replaced is whether a command answer replaced the status before the
    /// scan started, since a scan that started earlier can report stale data.
    void report_scan(const ScanResult &res, const bool replaced) {
        const auto &[err, data] = res;
        // The stop of the Driver cut the scan, and the status of the stop follows.
        if (err.matches(x::errors::CANCELLED)) return;
        std::lock_guard lock(this->status_mu);
        if (err) {
            if (!replaced && this->status.variant == synnax::status::VARIANT_WARNING &&
                this->status.description == err.data() &&
                this->status.details.data == data)
                return;
            LOG(WARNING) << this->log_prefix << "failed to scan for devices: " << err;
            this->set_status_locked(
                driver::task::NO_COMMAND,
                synnax::status::VARIANT_WARNING,
                "Failed to scan for devices",
                err.data(),
                data
            );
        } else if (replaced || this->status.variant != synnax::status::VARIANT_SUCCESS)
            this->set_status_locked(
                driver::task::NO_COMMAND,
                synnax::status::VARIANT_SUCCESS,
                "Scan task running"
            );
    }

    /// @brief starts the thread that passes the signals of the scanner to it.
    x::errors::Error start_signal_monitoring() {
        const auto cfg = this->scanner->config();
        const auto &names = cfg.signals;
        if (names.empty()) return x::errors::NIL;
        auto [channels, err] = this->client->retrieve_channels(names);
        if (err) return err;

        std::vector<synnax::channel::Key> keys;
        for (const auto &name: names)
            if (std::ranges::none_of(channels, [&](const auto &ch) {
                    return ch.name == name;
                }))
                LOG(WARNING) << this->log_prefix << "signal channel " << name
                             << " does not exist";
        for (const auto &ch: channels) {
            keys.push_back(ch.key);
            this->scanner_signals[ch.key] = ch;
        }
        if (keys.empty()) return x::errors::NIL;

        auto [s, open_err] = this->client->open_streamer(
            synnax::framer::StreamerConfig{.channels = keys}
        );
        if (open_err) return open_err;
        this->signal_streamer = std::move(s);
        this->signal_thread = std::thread([this]() { this->signal_thread_run(); });
        VLOG(1) << this->log_prefix << "started signal monitoring";
        return x::errors::NIL;
    }

    /// @brief Stops signal monitoring thread.
    void stop_signal_monitoring() {
        {
            std::lock_guard lock(this->mu);
            if (this->signal_streamer != nullptr) this->signal_streamer->close_send();
        }
        if (this->signal_thread.joinable()) this->signal_thread.join();
    }

    /// @brief passes each series of a scanner signal to the scanner.
    void signal_thread_run() {
        x::thread::set_name(x::thread::suffixed_name(this->task.name, ":sig"));
        do {
            auto [frame, read_err] = this->signal_streamer->read();
            if (read_err) break; // close_send() was called or stream closed.

            for (size_t i = 0; i < frame.size(); i++) {
                const auto &ch_key = frame.channels->at(i);
                const auto &series = frame.series->at(i);

                if (const auto sig = this->scanner_signals.find(ch_key);
                    sig != this->scanner_signals.end() &&
                    task::holds_type_of(sig->second, series))
                    this->scanner->on_signal(sig->second, series);
            }
        } while (true);
        std::lock_guard lock(this->mu);
        if (const auto err = this->signal_streamer->close().skip(x::errors::CANCELLED))
            LOG(ERROR) << this->log_prefix
                       << "failed to close signal streamer: " << err;
        this->signal_streamer = nullptr;
    }

public:
    ScanTask(
        std::unique_ptr<Scanner> scanner,
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task,
        const x::breaker::Config &breaker_config,
        const synnax::task::ScanConfig &cfg,
        std::unique_ptr<ClusterAPI> client
    ):
        Base(breaker_config, task.name),
        task(task),
        timer(cfg.rate),
        is_disabled(cfg.disabled),
        scanner(std::move(scanner)),
        ctx(ctx),
        client(std::move(client)),
        log_prefix(this->scanner->config().log_prefix) {
        if (this->log_prefix.empty())
            throw std::invalid_argument("log_prefix must be provided in ScannerConfig");
        this->key = task.key;
        this->status.name = task.name;
        this->status.owner = synnax::task::resource_id(task.key);
        this->status.details.config_hash = task.config_hash;
        this->status.variant = synnax::status::VARIANT_SUCCESS;
    }

    ScanTask(
        std::unique_ptr<Scanner> scanner,
        const std::shared_ptr<task::Context> &ctx,
        const synnax::task::Task &task,
        const x::breaker::Config &breaker_config,
        const synnax::task::ScanConfig &cfg
    ):
        ScanTask(
            std::move(scanner),
            ctx,
            task,
            breaker_config,
            cfg,
            std::make_unique<SynnaxClusterAPI>(ctx->client)
        ) {}

    void run() override {
        this->set_running(false);
        if (const auto err = this->scanner->start()) {
            this->send_status(
                this->take_cmd(this->start_cmd),
                synnax::status::VARIANT_ERROR,
                "Failed to start scan task",
                err.data()
            );
            return;
        }

        {
            // A scan can throw, and a signal thread left running ends the Driver on the
            // next start or on destruction.
            x::defer::defer stop_signals([this] { this->stop_signal_monitoring(); });
            if (const auto err = this->start_signal_monitoring())
                LOG(WARNING) << this->log_prefix
                             << "failed to start signal monitoring: " << err;

            this->set_running(true);
            this->send_status(
                this->take_cmd(this->start_cmd),
                synnax::status::VARIANT_SUCCESS,
                "Started scan task"
            );
            while (this->breaker.running()) {
                const bool replaced = this->status_replaced.exchange(false);
                this->report_scan(this->scan(), replaced);
                this->timer.wait(this->breaker);
            }
        }
        this->set_running(false);
        if (const auto err = this->scanner->stop())
            this->send_status(
                this->take_cmd(this->stop_cmd),
                synnax::status::VARIANT_ERROR,
                "Failed to stop scan task",
                err.data()
            );
        else
            this->send_status(
                this->take_cmd(this->stop_cmd),
                synnax::status::VARIANT_SUCCESS,
                "Stopped scan task"
            );
    }

    void stopped_with_err(const x::errors::Error &err) override {
        this->set_running(false);
        this->send_status(
            this->take_cmd(this->start_cmd),
            synnax::status::VARIANT_ERROR,
            "Failed to scan for devices",
            err.data()
        );
    }

    void exec(synnax::task::Command &cmd, x::breaker::Breaker &) override {
        // run() writes the status that answers a start or a stop. A command that
        // changes nothing never reaches it, so exec answers it here.
        if (cmd.type == synnax::task::STOP_CMD_TYPE) {
            this->set_cmd(this->stop_cmd, cmd.key);
            if (!this->stop()) this->send_unchanged(this->take_cmd(this->stop_cmd));
            return;
        }
        if (cmd.type == synnax::task::START_CMD_TYPE) {
            this->set_cmd(this->start_cmd, cmd.key);
            if (!this->start()) this->send_unchanged(this->take_cmd(this->start_cmd));
            return;
        }
        if (cmd.type == common::SCAN_CMD_TYPE) {
            if (const auto [err, data] = this->scan(); err)
                this->send_status(
                    cmd.key,
                    err.matches(PARTIAL_SCAN_ERROR) ? synnax::status::VARIANT_WARNING
                                                    : synnax::status::VARIANT_ERROR,
                    "Failed to scan for devices",
                    err.data(),
                    data
                );
            else
                this->send_status(
                    cmd.key,
                    synnax::status::VARIANT_SUCCESS,
                    "Scan complete"
                );
            return;
        }
        // The scanner answers the commands it handles with its own status.
        if (this->scanner->exec(cmd, this->task, this->ctx)) {
            this->status_replaced = true;
            return;
        }
        LOG(ERROR) << this->log_prefix << "unknown command type: " << cmd.type;
        this->send_status(
            cmd.key,
            synnax::status::VARIANT_ERROR,
            "Failed to execute command",
            "Unknown command type '" + cmd.type + "'."
        );
    }

    ScanResult scan() {
        std::lock_guard lock(this->mu);
        const auto err = this->scanner->scan(this->scanner_ctx);
        auto data = this->scanner->status_data();
        if (err && !err.matches(PARTIAL_SCAN_ERROR)) return {err, data};
        this->scanner_ctx.count++;
        return {err, data};
    }

    std::string name() const override { return this->task.name; }

    [[nodiscard]] bool disabled() const override { return this->is_disabled; }

    /// @brief starts the scan loop. A disabled scan task never starts.
    /// @returns false if the scan task is disabled or already running.
    bool start() override { return !this->is_disabled && Base::start(); }

    using driver::pipeline::Base::stop;

    void stop(const bool will_reconfigure) override {
        if (will_reconfigure) {
            std::lock_guard lock(this->status_mu);
            this->closed = true;
        }
        driver::pipeline::Base::stop();
    }
};

/// @brief NO_RACK is returned when a scan task has no rack to scan for.
inline const x::errors::Error NO_RACK = x::errors::Error(
    x::errors::VALIDATION,
    "a scan task must be on a rack"
);

/// @brief parses a scan task config of type Config from task, and returns a scan task
/// that runs the scanner that create_scanner builds from the config. The task starts as
/// soon as it is configured. Returns NO_RACK when task has no rack.
/// @param create_scanner takes the parsed config and returns a
/// std::unique_ptr<Scanner>.
template<typename Config, typename CreateScanner>
std::pair<ConfigureResult, x::errors::Error> configure_scan(
    const std::shared_ptr<task::Context> &ctx,
    const synnax::task::Task &task,
    const CreateScanner &create_scanner
) {
    ConfigureResult result;
    if (!task.rack.has_value()) return {std::move(result), NO_RACK};
    x::json::Parser parser(task.config);
    Config cfg(parser);
    if (parser.error()) return {std::move(result), parser.error()};
    result.task = std::make_unique<ScanTask>(
        create_scanner(cfg),
        ctx,
        task,
        x::breaker::default_config(task.name),
        cfg
    );
    result.auto_start = true;
    return {std::move(result), x::errors::NIL};
}
}
