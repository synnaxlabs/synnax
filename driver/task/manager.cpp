// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <exception>
#include <memory>
#include <ranges>
#include <thread>
#include <tuple>
#include <utility>

#include "absl/log/log.h"

#include "client/cpp/errors/errors.h"
#include "client/cpp/synnax.h"
#include "x/cpp/json/json.h"
#include "x/cpp/log/log.h"

#include "driver/task/task.h"

namespace driver::task {
namespace {
/// @brief the most times that one deploy configures a task whose config hash moves.
constexpr int MAX_CONFIGURES = 3;

/// @returns true when err is the end of a Core call that the stop of the Driver cut.
/// The operation then answers that the Driver stopped.
bool cut_by_stop(const x::errors::Error &err, Operation &operation) {
    return err.matches(x::errors::CANCELLED) && !operation.token().running();
}

/// @returns the status that tells a command that a stop cancelled the start of task.
synnax::task::Status cancelled_start_status(
    const synnax::task::Key &task,
    const std::string &name,
    const std::string &config_hash
) {
    synnax::task::Status status;
    status.owner = synnax::task::resource_id(task);
    status.name = name;
    status.variant = synnax::status::VARIANT_SUCCESS;
    status.message = "Stopped task";
    status.description = "The stop cancelled the start.";
    status.details.running = false;
    status.details.config_hash = config_hash;
    return status;
}
}

Manager::Manager(
    synnax::rack::Rack rack,
    const std::shared_ptr<synnax::Synnax> &client,
    std::unique_ptr<Factory> factory,
    std::pair<std::shared_ptr<::driver::outbox::Outbox>, x::errors::Error> outbox,
    const ManagerConfig &cfg,
    const bypass::OutageConfig &outage,
    std::shared_ptr<spool::Spool> spool,
    spool::Header segment_header
):
    rack(std::move(rack)),
    control_states(std::make_shared<control::States>()),
    statuses(std::make_shared<StatusCache>(client->statuses)),
    device_statuses(std::make_shared<DeviceStatusCache>(client, this->rack.key)),
    ctx(std::make_shared<SynnaxContext>(
        client,
        this->statuses,
        this->device_statuses,
        std::move(outbox),
        std::make_shared<bypass::Bus>(),
        this->control_states,
        this->rack.key,
        outage,
        cfg.core_warning_delay,
        std::move(spool),
        std::move(segment_header)
    )),
    factory(std::move(factory)),
    op_timeout(cfg.op_timeout),
    poll_interval(cfg.poll_interval),
    shutdown_timeout(cfg.shutdown_timeout),
    worker_count(cfg.worker_count) {
    // The bus forwards nothing until the first read of the control state. The
    // mirror then stays in force through outages and runs.
    this->control_states->close();
    this->ctx->set_rack_name(this->rack.name);
}

x::errors::Error Manager::open_streamer() {
    VLOG(1) << "opening streamer";

    std::vector chan_names{
        synnax::task::SET_CHANNEL,
        synnax::task::DELETE_CHANNEL,
        synnax::task::CMD_CHANNEL,
        synnax::control::CHANNEL_NAME,
        synnax::rack::SET_CHANNEL,
    };

    auto [channels, retrieve_err] = this->ctx->client->channels.retrieve(chan_names);
    if (retrieve_err) return retrieve_err;
    if (channels.size() != chan_names.size())
        return x::errors::Error(
            "expected " + std::to_string(chan_names.size()) + " channels, got " +
            std::to_string(channels.size())
        );
    for (const auto &channel: channels)
        if (channel.name == synnax::task::SET_CHANNEL)
            this->channels.task_set = channel;
        else if (channel.name == synnax::task::DELETE_CHANNEL)
            this->channels.task_delete = channel;
        else if (channel.name == synnax::task::CMD_CHANNEL)
            this->channels.task_cmd = channel;
        else if (channel.name == synnax::control::CHANNEL_NAME)
            this->channels.control_state = channel;
        else if (channel.name == synnax::rack::SET_CHANNEL)
            this->channels.rack_set = channel;

    if (this->exit_early) return x::errors::NIL;
    // The open runs unlocked: it blocks on the network, and the workers, the
    // monitor, and stop() all contend on mu.
    auto [s, open_err] = this->ctx->client->telem.open_streamer(
        synnax::framer::StreamerConfig{
            .channels =
                {
                    this->channels.task_set.key,
                    this->channels.task_delete.key,
                    this->channels.task_cmd.key,
                    this->channels.control_state.key,
                    this->channels.rack_set.key,
                },
            .on_missed = [this] { this->missed = true; },
        }
    );
    if (open_err) return open_err;
    std::lock_guard<std::mutex> lock{this->mu};
    if (this->exit_early) {
        // stop() ran mid-open and had no streamer to signal: close this one
        // instead of storing one nobody will ever signal.
        s.close_send();
        return s.close();
    }
    this->streamer = std::make_unique<synnax::framer::Streamer>(std::move(s));
    return x::errors::NIL;
}

std::shared_ptr<Manager::Entry> Manager::entry_for(const synnax::task::Key &key) {
    auto &entry = this->entries[key];
    if (!entry) entry = std::make_shared<Entry>();
    return entry;
}

bool Manager::remove(const synnax::task::Key &key, const bool even_if_processing) {
    const auto it = this->entries.find(key);
    if (it == this->entries.end()) return false;
    // A claimed entry stays: its worker may act on a stale fetch and install a
    // running instance, which the not-ours start path releases later. This also
    // keeps relevant()'s instance read claim-free.
    if (!even_if_processing && it->second->processing) return false;
    if (it->second->relevant(this->rack.key)) return false;
    this->entries.erase(it);
    return true;
}

void Manager::discard(
    const synnax::task::Key &key,
    const Departure why,
    const bool even_if_processing
) {
    bool removed = false;
    {
        std::lock_guard lock{this->mu};
        removed = this->remove(key, even_if_processing);
    }
    if (removed) this->statuses->drop(key, why);
}

x::errors::Error Manager::sync_tasks(const bool known_kept) {
    auto [tasks, tasks_err] = this->rack.tasks.retrieve(
        synnax::task::Where{},
        synnax::task::RetrieveOptions{.include_status = true}
    );
    if (tasks_err) return tasks_err;
    VLOG(1) << "retrieved " << tasks.size() << " tasks from cluster";
    size_t queued = 0;
    std::vector<synnax::task::Key> gone;
    {
        std::lock_guard<std::mutex> lock(this->mu);
        // A task deleted or moved during a Core outage sent no event here. Its remove
        // waits for a worker still on it, and the statuses of that worker drop now.
        // Its ops that an earlier run queued, such as a deploy, must never run.
        for (const auto &[key, _]: this->entries) {
            if (std::ranges::any_of(tasks, [&](const auto &t) { return t.key == key; }))
                continue;
            gone.push_back(key);
            std::erase_if(this->op_queue, [&](const Op &op) {
                return op.task_key == key;
            });
            this->op_queue.push_back(Op{Op::Type::REMOVE, key, {}, {}});
        }
        for (const auto &task: tasks) {
            const bool known = this->entries.contains(task.key);
            const auto entry = this->entry_for(task.key);
            if (known && known_kept) {
                std::lock_guard entry_lock{entry->mu};
                entry->row = task;
                continue;
            }
            VLOG(1) << "queuing configure for task " << task;
            {
                std::lock_guard entry_lock{entry->mu};
                entry->row = task;
            }
            this->op_queue.push_back(Op{Op::Type::DEPLOY, task.key, task, {}});
            queued++;
        }
    }
    this->cv.notify_all();
    // The read leaves out deleted tasks and moved ones alike.
    for (const auto &key: gone)
        this->statuses->drop(key, Departure::DELETED);
    VLOG(1) << "queued " << queued << " tasks";
    return x::errors::NIL;
}

x::errors::Error Manager::configure_initial_tasks() {
    VLOG(1) << "configuring initial tasks";
    if (const auto err = this->sync_tasks(false)) return err;
    VLOG(1) << "configuring initial tasks from factories";
    auto initial_tasks = this->factory->configure_initial_tasks(
        this->ctx,
        this->rack,
        this->breaker
    );
    {
        std::lock_guard<std::mutex> lock(this->mu);
        // The read loop applies the set event of a task created here only later, so the
        // task needs its entry now, even with no instance.
        for (auto &[sy_task, driver_task]: initial_tasks) {
            const auto entry = this->entry_for(sy_task.key);
            std::lock_guard entry_lock{entry->mu};
            entry->row = sy_task;
            if (driver_task == nullptr) continue;
            entry->instance = std::move(driver_task);
            entry->deployed_hash = sy_task.config_hash;
        }
    }
    return x::errors::NIL;
}

void Manager::stop(const std::shared_ptr<freighter::Canceler> &calls) {
    this->exit_early = true;
    std::lock_guard<std::mutex> lock{this->mu};
    // Cancelled before their calls, so a start that loses its call reports the stop
    // and not the error of the call.
    this->cancel_starts();
    // Cancelled before the close_send, which waits for the Core to take data.
    if (calls != nullptr) calls->cancel();
    // Very important that we do NOT set the streamer to a nullptr here, as the run()
    // method still needs access before shutting down.
    if (this->streamer != nullptr) this->streamer->close_send();
    this->stopped.notify_all();
}

std::vector<std::pair<synnax::task::Key, std::string>> Manager::running_tasks() {
    const auto starts = [](const synnax::task::Command &cmd) {
        return cmd.type == synnax::task::START_CMD_TYPE;
    };
    std::vector<std::pair<synnax::task::Key, std::string>> out;
    const std::lock_guard lock{this->mu};
    for (const auto &[key, entry]: this->entries) {
        const auto latest = this->statuses->latest(key);
        const bool running = latest.has_value() && latest->details.running;
        const bool starting = (entry->op != nullptr && starts(entry->op->cmd)) ||
                              std::ranges::any_of(this->op_queue, [&](const Op &op) {
                                  return op.task_key == key && starts(op.cmd);
                              });
        const std::lock_guard entry_lock{entry->mu};
        const auto &row = entry->row;
        // Every Driver queues a fetch for a start of a task it does not know.
        const bool ours = row.rack == this->rack.key;
        if (!row.internal && (running || (starting && ours)))
            out.emplace_back(key, row.name);
    }
    return out;
}

x::errors::Error Manager::run(const std::function<void()> &on_started) {
    x::errors::Error err = x::errors::NIL;
    if (!this->exit_early) {
        ++this->runs;
        if (!this->breaker.running()) this->start_workers();
        err = this->serve(on_started);
        if (synnax::errors::classify(err) == synnax::errors::Kind::TRANSIENT)
            this->control_states->disconnect();
    }
    // Only stop ends the Driver. Any other end of serve is a lost Core connection, and
    // the tasks run on until the next run reconciles them.
    if (this->exit_early) this->close();
    return err;
}

void Manager::close() {
    if (!this->breaker.running()) return;
    // Workers run the shutdown of each task, so they stop last.
    this->stop_all_tasks();
    this->stop_workers();
}

x::errors::Error Manager::close_streamer() {
    std::unique_ptr<synnax::framer::Streamer> s;
    {
        std::lock_guard<std::mutex> lock{this->mu};
        s = std::move(this->streamer);
    }
    // The close waits for the Core to end the stream, so it runs unlocked.
    return s->close();
}

x::errors::Error Manager::serve(const std::function<void()> &on_started) {
    // The streamer opens before the task read, so the stream holds a task change or a
    // command sent during the read or the boot of the factories instead of losing it.
    if (const auto err = this->open_streamer()) return err;
    // A nil error with no streamer means stop() won a race with the open.
    if (this->streamer == nullptr) return x::errors::NIL;
    if (const auto err = this->configure_initial_tasks()) {
        if (const auto close_err = this->close_streamer())
            LOG(WARNING) << "failed to close the task streamer: " << close_err;
        return err;
    }
    if (this->exit_early) {
        VLOG(1) << "exiting early";
        return this->close_streamer();
    }
    if (this->boot_run == 0) this->boot_run = this->runs.load();
    // An earlier run may have failed to write statuses, and the Core marks the tasks
    // of a silent rack as stopped, which is false for the tasks that ran on.
    if (this->runs > 1)
        if (const auto err = this->statuses->resend())
            LOG(WARNING) << "failed to send task statuses again: " << err;
    // Read after the streamer opens so a transfer arriving during the read is held by
    // the stream instead of lost; the read loop then applies it on top.
    // A read from an earlier run can miss the transfers made while no stream ran.
    this->control_states->outdate_reads();
    this->read_control_states_or_retry();
    this->retrieve_rack_name();
    LOG(INFO) << x::log::GREEN() << "started successfully" << x::log::RESET();
    if (on_started) on_started();
    bool sync_failed = false;
    do {
        auto [frame, read_err] = this->streamer->read();
        if (read_err) break;
        for (size_t i = 0; i < frame.size(); i++)
            this->process_series(frame.channels->at(i), frame.series->at(i));
        // The stream stays open, so the frames after the drop still apply.
        if (this->missed) {
            this->missed = false;
            LOG(WARNING) << "the Driver missed task changes because it fell behind "
                            "or because its access changed. Reading the tasks, "
                            "control state, and rack name again.";
            // The bus filters local writes with the control mirror, so it holds them
            // while the mirror is read first. A failed read keeps the last mirror
            // and leaves the read to the monitor loop. A failed sync ends the run with
            // no error, so the rack starts the next run and never stops the Driver.
            // Transfers that the stream delivers after a read apply on top.
            this->control_states->hold();
            this->read_control_states_or_retry();
            this->retrieve_rack_name();
            if (const auto err = this->sync_tasks(true)) {
                LOG(WARNING) << "failed to sync tasks after a miss: " << err;
                sync_failed = true;
                break;
            }
        }
    } while (true);
    const auto c_err = this->close_streamer();
    // The rack starts the next run at once, so a sync that keeps failing would spin.
    if (sync_failed) {
        std::unique_lock lock{this->mu};
        this->stopped.wait_for(lock, this->poll_interval.chrono(), [this] {
            return this->exit_early.load();
        });
    }
    return c_err;
}

namespace {
/// @brief reads the cluster's control state into states.
/// @returns whether the read replaced the mirror, which it does not when a hold, a
/// stream restart, or a full log outdated it, and the error of a failed read.
std::pair<bool, x::errors::Error>
read_control(const synnax::Synnax &client, control::States &states) {
    const auto read = states.begin_read();
    auto [next, err] = client.control.retrieve();
    if (err) {
        states.abandon(read);
        return {false, err};
    }
    return {states.set(next, read), x::errors::NIL};
}
}

void Manager::read_control_states_or_retry() {
    // Only this thread outdates reads, so a read here fails or applies.
    const auto err = read_control(*this->ctx->client, *this->control_states).second;
    if (!err) return;
    this->control_states->release();
    LOG(WARNING) << "failed to read control state, so the local bus uses the last "
                    "one read until a read succeeds: "
                 << err;
}

void Manager::retrieve_rack_name() {
    auto [rack, err] = this->ctx->client->racks.retrieve(this->rack.key);
    if (err) {
        LOG(WARNING) << "failed to retrieve rack name: " << err;
        return;
    }
    this->ctx->set_rack_name(rack.name);
}

bool holds_type_of(const synnax::channel::Channel &ch, const x::telem::Series &series) {
    if (series.data_type() == ch.data_type) return true;
    LOG(WARNING) << "skipped a " << series.data_type() << " series of " << ch.name
                 << ", which holds " << ch.data_type;
    return false;
}

void Manager::process_series(
    const synnax::channel::Key key,
    const x::telem::Series &series
) {
    const auto carries = [&](const synnax::channel::Channel &ch) {
        return key == ch.key && holds_type_of(ch, series);
    };
    if (carries(this->channels.task_set))
        this->process_task_set(series);
    else if (carries(this->channels.task_delete))
        this->process_task_delete(series);
    else if (carries(this->channels.task_cmd))
        this->process_task_cmd(series);
    else if (carries(this->channels.control_state))
        this->control_states->apply(series);
    else if (carries(this->channels.rack_set))
        this->process_rack_set(series);
}

void Manager::process_rack_set(const x::telem::Series &series) {
    for (const auto &rack_str: series.strings()) {
        auto parser = x::json::Parser(rack_str);
        const auto key = parser.field<synnax::rack::Key>("key");
        const auto name = parser.field<std::string>("name");
        if (!parser.ok()) {
            LOG(WARNING) << "failed to parse rack: " << parser.error_json().dump();
            continue;
        }
        if (key == this->rack.key) this->ctx->set_rack_name(name);
    }
}

void Manager::process_task_set(const x::telem::Series &series) {
    for (const auto &meta_str: series.strings()) {
        auto parser = x::json::Parser(meta_str);
        const auto task_key = parser.field<synnax::task::Key>("key");
        const auto rack_key = parser.field<synnax::rack::Key>("rack", 0);
        const auto name = parser.field<std::string>("name", "");
        const auto type = parser.field<std::string>("type", "");
        const auto config_hash = parser.field<std::string>("config_hash", "");
        if (!parser.ok()) {
            LOG(WARNING) << "failed to parse task metadata: "
                         << parser.error_json().dump();
            continue;
        }
        {
            std::lock_guard<std::mutex> lock(this->mu);
            // An untracked task becomes ours only when its row lands on this rack.
            if (!this->entries.contains(task_key) && rack_key != this->rack.key)
                continue;
            const auto entry = this->entry_for(task_key);
            std::lock_guard entry_lock{entry->mu};
            entry->row.key = task_key;
            entry->row.rack = rack_key;
            entry->row.name = name;
            entry->row.type = type;
            entry->row.config_hash = config_hash;
        }
        this->discard(task_key, Departure::MOVED);
    }
}

void Manager::process_task_cmd(const x::telem::Series &series) {
    const auto commands = series.strings();
    for (const auto &cmd_str: commands) {
        auto parser = x::json::Parser(cmd_str);
        auto cmd = synnax::task::Command::parse(parser);
        if (!parser.ok()) {
            LOG(WARNING) << "failed to parse command: " << parser.error_json().dump();
            continue;
        }
        if (cmd.type == synnax::task::START_CMD_TYPE) {
            this->process_start(cmd);
            continue;
        }
        if (cmd.type == synnax::task::STOP_CMD_TYPE) {
            this->process_stop(cmd);
            continue;
        }
        // Non-start commands go to whichever driver holds the live instance, even
        // when the stored row has moved to another rack.
        std::lock_guard<std::mutex> lock(this->mu);
        if (!this->entries.contains(cmd.task)) continue;
        VLOG(1) << "queuing " << cmd.type << " command for task " << cmd.task;
        this->op_queue.push_back(Op{Op::Type::COMMAND, cmd.task, {}, cmd});
        this->cv.notify_one();
    }
}

void Manager::process_stop(const synnax::task::Command &cmd) {
    std::vector<synnax::task::Status> answers;
    std::shared_ptr<Operation> cancelled;
    bool answered = false;
    {
        std::lock_guard<std::mutex> lock(this->mu);
        const auto it = this->entries.find(cmd.task);
        if (it == this->entries.end()) return;
        const auto &entry = it->second;
        const auto &running = entry->op;
        if (running != nullptr &&
            (running->cmd.type == synnax::task::START_CMD_TYPE || entry->booting) &&
            running->cancel(cmd))
            cancelled = running;
        bool ours = false;
        std::string name, hash;
        {
            std::lock_guard entry_lock{entry->mu};
            ours = entry->row.rack == this->rack.key;
            name = entry->row.name;
            hash = entry->deployed_hash;
        }
        // Every Driver queues a fetch for a start of a task it does not know.
        if (ours)
            std::erase_if(this->op_queue, [&](const Op &op) {
                if (op.task_key != cmd.task ||
                    op.cmd.type != synnax::task::START_CMD_TYPE)
                    return false;
                auto status = cancelled_start_status(cmd.task, name, hash);
                status.details.cmd = op.cmd.key;
                answers.push_back(std::move(status));
                return true;
            });
        // A queued deploy with no command, such as the boot deploy, can still start the
        // task, so the stop runs after it.
        const bool queued = std::ranges::any_of(this->op_queue, [&](const Op &op) {
            return op.task_key == cmd.task;
        });
        // No worker holds the entry, so its instance is safe to read.
        if (!answers.empty() && !queued && running == nullptr &&
            entry->instance == nullptr) {
            auto status = cancelled_start_status(cmd.task, name, hash);
            status.details.cmd = cmd.key;
            answers.push_back(std::move(status));
            answered = true;
        }
    }
    // Written here and not by a worker, because every worker may be busy. The stop
    // queues after these writes, so it never answers before the starts that it removed.
    for (auto &status: answers)
        this->ctx->set_status(status);
    if (answered) return;
    VLOG(1) << "queuing stop command for task " << cmd.task;
    std::lock_guard<std::mutex> lock(this->mu);
    this->op_queue.push_back(Op{Op::Type::COMMAND, cmd.task, {}, cmd, cancelled});
    this->cv.notify_one();
}

void Manager::process_start(const synnax::task::Command &cmd) {
    std::lock_guard<std::mutex> lock(this->mu);
    if (const auto it = this->entries.find(cmd.task); it != this->entries.end()) {
        const auto entry = it->second;
        bool ours = false;
        std::string deployed, wanted;
        {
            std::lock_guard entry_lock{entry->mu};
            ours = entry->row.rack == this->rack.key;
            deployed = entry->deployed_hash;
            // The sender's hash can force a deploy but never confirm a match: a sender
            // that disagrees with our copy may have seen a revision whose set event has
            // not landed here yet. A pinned start fetches, because only the fetch can
            // refuse it.
            wanted = entry->row.config_hash;
            if (cmd.pinned || (!cmd.config_hash.empty() && cmd.config_hash != wanted))
                wanted.clear();
        }
        // A pinned start joins a running start only of the config its sender saw.
        const auto &join_hash = cmd.pinned ? cmd.config_hash : wanted;
        if (ours && entry->op != nullptr && !join_hash.empty() &&
            entry->op->join(cmd, join_hash)) {
            VLOG(1) << "joined start " << cmd.key << " to the running start of task "
                    << cmd.task;
            return;
        }
        if (!ours) {
            // The start deploys the task on its new rack and doubles as the
            // teardown signal for the instance held here.
            VLOG(1) << "releasing task moved to another rack " << cmd.task;
            this->op_queue.push_back(Op{Op::Type::RELEASE, cmd.task, {}, {}});
            this->cv.notify_one();
            return;
        }
        if (!deployed.empty() && deployed == wanted) {
            VLOG(1) << "queuing start for live task " << cmd.task;
            this->op_queue.push_back(Op{Op::Type::COMMAND, cmd.task, {}, cmd});
            this->cv.notify_one();
            return;
        }
    }
    // The deploy needs the config, which set events omit. The worker fetches it
    // so the streamer loop never blocks on the network. The entry must exist
    // before the op lands: workers drop ops whose entry is gone.
    this->entry_for(cmd.task);
    VLOG(1) << "queuing deploy and start for task " << cmd.task;
    this->op_queue.push_back(Op{Op::Type::DEPLOY, cmd.task, {}, cmd});
    this->cv.notify_one();
}

void Manager::cancel_starts() {
    for (const auto &[_, entry]: this->entries)
        if (entry->op != nullptr) entry->op->cancel("The Driver stopped");
}

void Manager::stop_all_tasks() {
    {
        std::lock_guard<std::mutex> lock(this->mu);
        this->op_queue.clear();
        this->cancel_starts();
        for (const auto &[key, _]: this->entries)
            this->op_queue.push_back(Op{Op::Type::SHUTDOWN, key, {}, {}});
        while (this->workers.size() < this->entries.size())
            this->add_worker();
    }
    this->cv.notify_all();
    const auto deadline = x::telem::Timestamp::now() + this->shutdown_timeout;
    while (x::telem::Timestamp::now() < deadline) {
        {
            std::lock_guard<std::mutex> lock(this->mu);
            if (this->op_queue.empty() &&
                std::ranges::none_of(this->entries, [](const auto &e) {
                    return e.second && e.second->processing;
                }))
                break;
        }
        std::this_thread::sleep_for((50 * x::telem::MILLISECOND).chrono());
    }
    std::lock_guard<std::mutex> lock(this->mu);
    std::erase_if(this->entries, [](const auto &e) { return !e.second->processing; });
}

void Manager::process_task_delete(const x::telem::Series &series) {
    for (const auto &task_key: series.uuids()) {
        std::lock_guard<std::mutex> lock(this->mu);
        if (!this->entries.contains(task_key)) continue;
        this->op_queue.push_back(Op{Op::Type::REMOVE, task_key, {}, {}});
        this->cv.notify_one();
    }
}

void Manager::start_workers() {
    this->breaker.start();
    for (size_t i = 0; i < this->worker_count; i++)
        this->add_worker();
    this->monitor_thread = std::thread([this] { this->monitor_loop(); });
}

void Manager::add_worker() {
    auto done = std::make_shared<std::atomic<bool>>(false);
    this->workers.push_back(
        {std::thread([this, done] {
             this->worker_loop();
             *done = true;
         }),
         done}
    );
}

void Manager::stop_workers() {
    this->breaker.stop();
    this->cv.notify_all();
    const auto deadline = x::telem::Timestamp::now() + this->shutdown_timeout;
    for (auto &w: this->workers) {
        if (!w.thread.joinable()) continue;
        while (!w.done->load() && x::telem::Timestamp::now() < deadline)
            std::this_thread::sleep_for((50 * x::telem::MILLISECOND).chrono());
        if (w.done->load())
            w.thread.join();
        else {
            // C++ cannot kill a thread, and waiting forever would hang shutdown. The
            // worker keeps using this Manager, which must outlive it.
            LOG(WARNING) << "worker thread did not finish in time, detaching";
            w.thread.detach();
            std::lock_guard lock(this->detached_mu);
            this->detached.push_back(w.done);
        }
    }
    this->workers.clear();
    if (this->monitor_thread.joinable()) this->monitor_thread.join();
}

bool Manager::detached_worker_running() const {
    std::lock_guard lock(this->detached_mu);
    return std::ranges::any_of(this->detached, [](const auto &done) {
        return !done->load();
    });
}

void Manager::worker_loop() {
    const auto serving = [this] { return this->breaker.running(); };
    while (serving()) {
        std::unique_lock<std::mutex> lock(this->mu);
        // Wait until an op can be claimed, or dropped because its entry is gone. A
        // dropped op must not wait, since stop_all_tasks waits for an empty queue.
        this->cv.wait(lock, [this, &serving] {
            if (!serving()) return true;
            for (const auto &op: this->op_queue) {
                const auto it = this->entries.find(op.task_key);
                if (it == this->entries.end() || !it->second->processing.load())
                    return true;
            }
            return false;
        });
        if (!serving()) break;

        // Find and claim the first available op. An op whose entry is gone was
        // queued before the task was deleted or released.
        std::shared_ptr<Entry> entry;
        Op op;
        for (auto it = this->op_queue.begin(); it != this->op_queue.end();) {
            const auto e = this->entries.find(it->task_key);
            if (e == this->entries.end()) {
                it = this->op_queue.erase(it);
                continue;
            }
            if (e->second->processing.exchange(true)) {
                ++it;
                continue;
            }
            entry = e->second;
            op = std::move(*it);
            this->op_queue.erase(it);
            break;
        }
        if (!entry) continue;

        {
            std::lock_guard entry_lock{entry->mu};
            entry->op = this->ctx->begin(
                op.task_key,
                entry->row.name,
                op.cmd,
                op.task.config_hash.empty() ? entry->deployed_hash
                                            : op.task.config_hash,
                this->op_timeout
            );
        }
        // An op that stop did not see in progress loses its Core calls too.
        if (this->exit_early && op.type != Op::Type::SHUTDOWN)
            entry->op->cancel("The Driver stopped");
        entry->booting = op.type == Op::Type::DEPLOY && !op.task.key.is_nil();
        const auto operation = entry->op;
        lock.unlock();
        this->execute_op(op, entry, *operation);
        std::string deployed;
        {
            std::lock_guard entry_lock{entry->mu};
            deployed = entry->deployed_hash;
        }
        const auto unanswered = this->ctx->end(operation, deployed);
        // The flag flips under mu so a waiter mid-predicate cannot miss the
        // notify and sleep past a claimable op.
        lock.lock();
        // A start that answers after exec returns leaves its joined starts with no
        // answer. They run next, before the commands that came after them.
        for (const auto &start: std::views::reverse(unanswered))
            this->op_queue.push_front(Op{Op::Type::COMMAND, op.task_key, {}, start});
        entry->op = nullptr;
        entry->booting = false;
        entry->processing = false;
        // A move or delete handled while the worker held the entry kept it.
        const bool queued = std::ranges::any_of(this->op_queue, [&](const Op &o) {
            return o.task_key == op.task_key;
        });
        const bool removed = !queued && this->remove(op.task_key);
        lock.unlock();
        this->cv.notify_all();
        // A delete queues a REMOVE, so a move is what removed the entry here.
        if (removed) this->statuses->drop(op.task_key, Departure::MOVED);
    }
}

void Manager::monitor_loop() {
    while (this->breaker.running()) {
        this->breaker.wait_for(this->poll_interval);
        if (!this->breaker.running()) break;
        // The read runs on its own thread, so a hung Core never delays the checks
        // below or a close. It holds what it uses, so it can outlive the manager.
        if (this->control_states->stale() && !this->control_reading->exchange(true))
            std::thread([client = this->ctx->client,
                         states = this->control_states,
                         reading = this->control_reading] {
                if (read_control(*client, *states).first)
                    LOG(INFO) << "read control state again for the local bus";
                reading->store(false);
            }).detach();
        // Checked after the lock is released, so the checks hold up no command.
        std::vector<std::shared_ptr<Operation>> running;
        {
            std::lock_guard<std::mutex> lock(this->mu);
            for (const auto &[_, entry]: this->entries) {
                if (entry->op == nullptr) continue;
                std::lock_guard entry_lock{entry->mu};
                // The status of a task on another rack belongs to the Driver of that
                // rack, which may be running it.
                if (entry->row.rack == this->rack.key) running.push_back(entry->op);
            }
        }
        const auto now = x::telem::Timestamp::now();
        for (const auto &operation: running)
            operation->check(now);
    }
}

void Manager::execute_op(
    const Op &op,
    const std::shared_ptr<Entry> &entry,
    Operation &operation
) {
    switch (op.type) {
        case Op::Type::DEPLOY: {
            this->statuses->claim(op.task_key);
            auto tsk = op.task;
            auto cmd_key = op.cmd.key;
            // A start follows a deploy for a command, so the instance it replaces stops
            // silently.
            bool silent = true;
            // An op without the task body needs the fetch, done here to keep
            // the streamer loop off the network.
            if (tsk.key.is_nil()) {
                auto [fetched, err] = this->rack.tasks.retrieve(op.task_key);
                if (err) {
                    LOG(WARNING) << "failed to retrieve task for start: " << err;
                    // A not-found task was deleted: a status written now would recreate
                    // the one the delete removed. Other errors answer the start so the
                    // sender does not wait forever, but only on the rack of the task:
                    // every Driver fetches a task it does not know.
                    bool ours = false;
                    {
                        std::lock_guard entry_lock{entry->mu};
                        ours = entry->row.rack == this->rack.key;
                    }
                    if (ours && !err.matches(x::errors::NOT_FOUND) &&
                        !cut_by_stop(err, operation)) {
                        synnax::task::Status status;
                        status.owner = synnax::task::resource_id(op.task_key);
                        status.name = operation.task_info().first;
                        status.variant = synnax::status::VARIANT_ERROR;
                        status.message = "Failed to start task";
                        status.description = err.data();
                        operation.answer(status);
                    }
                    // The rack finds neither a deleted task nor a moved one.
                    this->discard(op.task_key, Departure::DELETED, true);
                    break;
                }
                tsk = std::move(fetched);
                if (tsk.rack != this->rack.key) {
                    // The start deploys the task on its new rack and doubles as
                    // the teardown signal for the instance held here.
                    if (entry->instance != nullptr) {
                        LOG(INFO) << "releasing task moved to another rack: "
                                  << entry->instance->name();
                        entry->instance->stop(true);
                        entry->instance = nullptr;
                    }
                    this->clear_deploy(entry);
                    this->statuses->drop(op.task_key, Departure::MOVED);
                    this->discard(op.task_key, Departure::MOVED, true);
                    break;
                }
                operation.set_task(tsk.name, tsk.config_hash);
                if (op.cmd.pinned && op.cmd.config_hash != tsk.config_hash) {
                    this->refuse_pinned_start(tsk, operation);
                    break;
                }
                this->announce_start(tsk.key, operation);
                std::string deployed;
                {
                    std::lock_guard entry_lock{entry->mu};
                    // Set events own the entry's copy: a fetch that raced a
                    // save must not regress it. The fetch fills it only for a
                    // placeholder created for an unknown task.
                    if (entry->row.config_hash.empty()) entry->row = tsk;
                    deployed = entry->deployed_hash;
                }
                // The fetch is authoritative: a live instance already built
                // from this revision only needs the command executed, not a
                // rebuild.
                if (!deployed.empty() && deployed == tsk.config_hash &&
                    entry->instance != nullptr) {
                    auto cmd = op.cmd;
                    LOG(INFO) << "executing command " << cmd << " on task "
                              << entry->instance->name();
                    entry->instance->exec(cmd, operation.token());
                    break;
                }
            } else {
                std::string deployed;
                {
                    std::lock_guard entry_lock{entry->mu};
                    deployed = entry->deployed_hash;
                }
                // An instance that lived through a lost Core connection keeps its
                // status too. While it runs, it keeps its deployed config, and only a
                // start takes a saved edit. One whose task failed on its own, such as a
                // pipeline that gave up, deploys again. A failed command, such as a
                // manual scan, leaves its task running.
                const auto latest = this->statuses->latest(tsk.key);
                const bool running = latest.has_value() && latest->details.running;
                const bool failed = !running && latest.has_value() &&
                                    latest->variant == synnax::status::VARIANT_ERROR;
                if (entry->instance != nullptr && !failed &&
                    (running || deployed == tsk.config_hash))
                    return;
                operation.set_task(tsk.name, tsk.config_hash);
                this->announce_start(tsk.key, operation);
                if (entry->instance != nullptr && failed) {
                    // A failed instance runs nothing, and keeps the error that says
                    // why.
                    entry->instance->stop(true);
                    entry->instance = nullptr;
                } else if (entry->instance != nullptr) {
                    // The config of a stopped task changed. Its replacement stays
                    // stopped.
                    cmd_key = REDEPLOY;
                    silent = false;
                }
            }
            // A live instance runs until its replacement builds, and runs on if the
            // build fails.
            auto [driver_task, handled] = this->configure(
                tsk,
                op,
                cmd_key,
                entry,
                operation
            );
            if (driver_task != nullptr) {
                const bool replaced = entry->instance != nullptr;
                if (replaced) entry->instance->stop(silent);
                entry->instance = std::move(driver_task);
                {
                    std::lock_guard entry_lock{entry->mu};
                    entry->deployed_hash = tsk.config_hash;
                }
                entry->instance->installed(replaced);
                if (!op.cmd.type.empty()) {
                    auto cmd = op.cmd;
                    LOG(INFO) << "executing command " << cmd << " on task "
                              << entry->instance->name();
                    entry->instance->exec(cmd, operation.token());
                }
                break;
            }
            if (entry->instance == nullptr) {
                std::lock_guard entry_lock{entry->mu};
                entry->deployed_hash.clear();
            }
            if (!handled) {
                LOG(WARNING) << "failed to find integration to handle task" << tsk;
                if (!op.cmd.key.empty()) {
                    synnax::task::Status status;
                    status.owner = synnax::task::resource_id(tsk.key);
                    status.name = tsk.name;
                    status.variant = synnax::status::VARIANT_ERROR;
                    status.message = "Failed to configure task";
                    status.description = "No integration on this Driver runs '" +
                                         tsk.type +
                                         "' tasks. Check that the Driver and the "
                                         "Core run the same version.";
                    status.details.running = false;
                    operation.answer(status);
                }
            }
            VLOG(1) << "failed to configure task: " << tsk;
            break;
        }
        case Op::Type::COMMAND: {
            if (entry->instance == nullptr) {
                LOG(WARNING) << "no task for command " << op.task_key;
                // A start that failed on its own keeps its error, which says what to
                // fix. A boot deploy is the first op of its task in a run, and a
                // cancelled one gets no cleanup, so an error status now is its own.
                const auto latest = this->statuses->latest(op.task_key);
                const bool failed = latest.has_value() &&
                                    latest->variant == synnax::status::VARIANT_ERROR;
                if (op.cancelled != nullptr && op.cancelled->ended_by_stop() && !failed)
                    this->answer_cancelled_start(op.task_key, operation);
                else if (!op.cmd.key.empty())
                    this->refuse_command(op.task_key, operation);
                return;
            }
            this->announce_start(op.task_key, operation);
            auto cmd = op.cmd;
            LOG(INFO) << "executing command " << cmd << " on task "
                      << entry->instance->name();
            entry->instance->exec(cmd, operation.token());
            break;
        }
        case Op::Type::SHUTDOWN: {
            if (entry->instance == nullptr) return;
            LOG(INFO) << "shutting down task " << entry->instance->name();
            entry->instance->stop(false);
            break;
        }
        case Op::Type::REMOVE: {
            if (entry->instance != nullptr) {
                LOG(INFO) << "deleting task " << entry->instance->name();
                // The teardown is silent: deleting a task deletes its status,
                // and a terminal status written afterwards would resurrect it.
                entry->instance->stop(true);
                entry->instance = nullptr;
            }
            this->clear_deploy(entry);
            this->statuses->drop(op.task_key, Departure::DELETED);
            this->ctx->forget(op.task_key);
            // The row is gone from the cluster, so the entry goes unconditionally.
            std::lock_guard lock{this->mu};
            this->entries.erase(op.task_key);
            break;
        }
        case Op::Type::RELEASE: {
            if (entry->instance != nullptr) {
                LOG(INFO) << "releasing task moved to another rack: "
                          << entry->instance->name();
                entry->instance->stop(true);
                entry->instance = nullptr;
            }
            // The row may have moved back to this rack while the release was queued,
            // so the entry can survive and must not keep a stale hash.
            this->clear_deploy(entry);
            this->statuses->drop(op.task_key, Departure::MOVED);
            std::lock_guard lock{this->mu};
            this->remove(op.task_key, true);
            break;
        }
    }
    // Only a boot deploy carries the stored task, and with it the stored status. A
    // cancelled one is answered by the stop that cancelled it, or by the next run.
    if (op.type == Op::Type::DEPLOY && !op.task.key.is_nil() &&
        operation.token().running()) {
        std::string deployed;
        {
            std::lock_guard entry_lock{entry->mu};
            deployed = entry->deployed_hash;
        }
        this->replace_interrupted_status(op.task, deployed);
    }
}

void Manager::announce_start(const synnax::task::Key &key, Operation &operation) {
    if (operation.cmd.type != synnax::task::START_CMD_TYPE || operation.cmd.key.empty())
        return;
    const auto [name, hash] = operation.task_info();
    synnax::task::Status status;
    status.owner = synnax::task::resource_id(key);
    status.name = name;
    status.variant = synnax::status::VARIANT_LOADING;
    status.message = "Starting task";
    status.details.running = false;
    status.details.config_hash = hash;
    // A running task runs on until the start replaces it.
    if (const auto latest = this->statuses->latest(key);
        latest.has_value() && latest->details.running) {
        status.details.running = true;
        status.details.config_hash = latest->details.config_hash;
    }
    operation.step(status, this->op_timeout);
}

void Manager::replace_interrupted_status(
    const synnax::task::Task &tsk,
    const std::string &deployed_hash
) {
    // A task that answered its own deploy, such as with an auto-start, owns its status.
    if (!tsk.status.has_value() || this->statuses->latest(tsk.key).has_value()) return;
    // A task moved here runs on its old Driver until a start arrives.
    if (tsk.status->details.rack != this->rack.key) return;
    // A Driver that stops mid-start leaves "Starting task" stored, and the Console
    // disables Start and Stop while a start is loading. One that stops a running task
    // leaves it shown as running, with no data.
    const bool loading = tsk.status->variant == synnax::status::VARIANT_LOADING;
    // The Core marks a running task as stopped responding while its Driver is down.
    const bool running = tsk.status->details.running ||
                         tsk.status->message == STOPPED_RESPONDING_MESSAGE;
    if (!loading && !running) return;
    auto status = *tsk.status;
    status.time = x::telem::Timestamp::now();
    status.details.running = false;
    status.details.config_hash = deployed_hash;
    const std::string cause = this->boot_run == 0 || this->runs == this->boot_run
                                ? "The Driver restarted"
                                : "The Driver lost its connection to the Core";
    if (loading && status.message == STOPPING_MESSAGE) {
        status.variant = synnax::status::VARIANT_SUCCESS;
        status.message = "Stopped task";
        status.description = cause + " while the task was stopping.";
    } else if (loading) {
        status.variant = synnax::status::VARIANT_ERROR;
        status.message = "Failed to start task";
        status.description = cause +
                             " while the task was starting. Start the task again.";
    } else {
        status.variant = synnax::status::VARIANT_WARNING;
        status.message = "Task stopped";
        status.description = cause +
                             " while the task was running. Start the task again.";
    }
    this->ctx->set_status(status);
}

std::pair<std::unique_ptr<Task>, bool> Manager::configure(
    synnax::task::Task &tsk,
    const Op &op,
    const std::string &cmd_key,
    const std::shared_ptr<Entry> &entry,
    Operation &operation
) {
    const auto fail = [&](const std::string &variant,
                          const std::string &message,
                          const std::string &description) {
        // A boot deploy has no command to answer. After a failed read, the next run
        // deploys the task again.
        if (op.cmd.key.empty()) return;
        synnax::task::Status status;
        status.owner = synnax::task::resource_id(tsk.key);
        status.name = tsk.name;
        status.variant = variant;
        status.message = message;
        status.description = description;
        status.details.running = false;
        // A live instance runs on with its last deployed config.
        const auto latest = this->statuses->latest(tsk.key);
        if (entry->instance != nullptr && latest.has_value() &&
            latest->details.running) {
            status.details.running = true;
            status.details.config_hash = latest->details.config_hash;
        }
        operation.answer(status);
    };
    for (int attempt = 1;; attempt++) {
        LOG(INFO) << "configuring task " << tsk;
        std::unique_ptr<Task> built;
        bool handled = false;
        try {
            std::tie(built, handled) = this->factory->configure_task(
                this->ctx,
                tsk,
                cmd_key,
                operation.token()
            );
        } catch (const std::exception &e) {
            LOG(ERROR) << "failed to configure task " << tsk << ": " << e.what();
            const std::string
                description = "The Driver could not configure the task: " +
                              std::string(e.what()) + ". Check the task configuration.";
            // A throw recurs on each boot deploy, so it needs a status even with no
            // command to answer.
            if (op.cmd.key.empty()) {
                synnax::task::Status status;
                status.owner = synnax::task::resource_id(tsk.key);
                status.name = tsk.name;
                status.variant = synnax::status::VARIANT_ERROR;
                status.message = "Failed to configure task";
                status.description = description;
                status.details.running = false;
                this->ctx->set_status(status);
            } else
                fail(
                    synnax::status::VARIANT_ERROR,
                    "Failed to configure task",
                    description
                );
            return {nullptr, true};
        }
        if (built == nullptr) return {nullptr, handled};
        // Read on every rack, since the rack client finds no task moved off its rack.
        auto [stored, err] = this->ctx->client->tasks.retrieve(tsk.key);
        if (!err && stored.config_hash == tsk.config_hash)
            return {std::move(built), true};
        built->stop(true);
        // A REMOVE op follows the delete of the task.
        if (err.matches(x::errors::NOT_FOUND) || cut_by_stop(err, operation))
            return {nullptr, true};
        if (err) {
            LOG(WARNING) << "failed to check the config hash of task " << tsk << ": "
                         << err;
            fail(synnax::status::VARIANT_ERROR, "Failed to configure task", err.data());
            return {nullptr, true};
        }
        if (stored.rack != this->rack.key) {
            // The Driver of the new rack dropped the start, since it read the task
            // before the move.
            LOG(INFO) << "releasing task moved to another rack: " << tsk;
            if (entry->instance != nullptr) {
                entry->instance->stop(true);
                entry->instance = nullptr;
            }
            fail(
                synnax::status::VARIANT_WARNING,
                "Task moved to another rack",
                "A save moved the task to another rack while the Driver configured it. "
                "Start the task again."
            );
            this->clear_deploy(entry);
            this->statuses->drop(tsk.key, Departure::MOVED);
            this->discard(tsk.key, Departure::MOVED, true);
            return {nullptr, true};
        }
        LOG(INFO) << "config of task " << tsk << " changed while it was configured";
        tsk = std::move(stored);
        const auto released = operation.change_config(tsk.name, tsk.config_hash);
        if (!released.empty()) {
            // Each start fetches the task again, which refuses a start pinned to the
            // older config.
            std::lock_guard lock{this->mu};
            for (const auto &start: std::views::reverse(released))
                this->op_queue.push_front(Op{Op::Type::DEPLOY, tsk.key, {}, start});
        }
        if (!op.cmd.pinned && attempt < MAX_CONFIGURES) continue;
        if (op.cmd.pinned)
            fail(
                synnax::status::VARIANT_WARNING,
                "Config changed",
                "The task config changed while the Driver configured it. Review the "
                "task, then start it again."
            );
        else
            fail(
                synnax::status::VARIANT_ERROR,
                "Failed to configure task",
                "The task config kept changing while the Driver configured it. Start "
                "the task again."
            );
        return {nullptr, true};
    }
}

void Manager::refuse_pinned_start(const synnax::task::Task &tsk, Operation &operation) {
    LOG(INFO) << "refusing start pinned to a stale config for task " << tsk;
    synnax::task::Status status;
    status.owner = synnax::task::resource_id(tsk.key);
    status.name = tsk.name;
    status.variant = synnax::status::VARIANT_WARNING;
    status.message = "Config changed";
    status.description = "The task config changed after you saw it. Review the task, "
                         "then start it again.";
    // The live instance runs on as it was, so the status keeps the running state and
    // config hash of the last one. The stored status can be older, since writes run in
    // the background.
    if (const auto latest = this->statuses->latest(tsk.key); latest.has_value()) {
        status.details.running = latest->details.running;
        status.details.config_hash = latest->details.config_hash;
        operation.answer(status);
        return;
    }
    auto [stored, err] = this->ctx->client->statuses
                             .retrieve_by_owner<synnax::task::StatusDetails>(
                                 *status.owner
                             );
    // A failed read claims neither, as a task with no stored status does.
    if (err && !err.matches(x::errors::NOT_FOUND))
        LOG(ERROR) << "failed to retrieve status of task " << tsk << ": " << err;
    else if (!err) {
        status.details.running = stored.details.running;
        status.details.config_hash = stored.details.config_hash;
    }
    operation.answer(status);
}

void Manager::refuse_command(const synnax::task::Key &key, Operation &operation) {
    // Only a Driver that tried to deploy the task holds a status for it. After a rack
    // move, another Driver may still run the task and answer.
    auto latest = this->statuses->latest(key);
    if (!latest.has_value()) return;
    auto status = std::move(*latest);
    // A latest error, such as a failed configure, says why the task is not running.
    if (status.variant != synnax::status::VARIANT_ERROR) {
        status.variant = synnax::status::VARIANT_ERROR;
        status.message = "Task is not running";
        status.description = "The task did not start on this Driver. Deploy the task "
                             "again, then retry.";
    }
    status.time = x::telem::Timestamp::now();
    status.details.running = false;
    operation.answer(status);
}

void Manager::answer_cancelled_start(
    const synnax::task::Key &key,
    Operation &operation
) {
    const auto [name, hash] = operation.task_info();
    operation.answer(cancelled_start_status(key, name, hash));
}

void Manager::clear_deploy(const std::shared_ptr<Entry> &entry) {
    std::lock_guard lock{entry->mu};
    entry->deployed_hash.clear();
}
}
