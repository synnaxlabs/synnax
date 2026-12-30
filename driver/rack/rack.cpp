// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <chrono>

#include "absl/log/log.h"

#include "client/cpp/connection/checker.h"
#include "client/cpp/errors/errors.h"
#include "client/cpp/synnax.h"
#include "freighter/cpp/freighter.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/thread/rt/rt.h"
#include "x/cpp/thread/thread.h"

#include "driver/common/common.h"
#include "driver/daemon/daemon.h"
#include "driver/journal/journal.h"
#include "driver/outbox/outbox.h"
#include "driver/rack/state.h"
#include "driver/version/version.h"
#include "rack.h"

namespace driver::rack {
namespace {
/// @returns the text of err as a sentence. Some error texts end in a full stop.
std::string sentence(const x::errors::Error &err) {
    return err.data().ends_with('.') ? err.data() : err.data() + ".";
}
}

x::errors::Error
outbox_failure(const std::filesystem::path &dir, const x::errors::Error &err) {
    const auto path = dir.string();
    std::string fix;
    if (err.matches(outbox::UNKNOWN_VERSION) || err.matches(journal::UNKNOWN_VERSION) ||
        err.matches(journal::UNKNOWN_TYPE) || err.matches(journal::UNKNOWN_FLAG))
        fix = "A newer Driver wrote it. Update the Driver, or move " + path +
              " aside to discard the changes it holds for the Core.";
    else if (
        err.matches(outbox::CORRUPT) || err.matches(journal::CORRUPT) ||
        err.matches(journal::UNKNOWN_MAGIC)
    )
        fix = "Its files are damaged. Move " + path +
              " aside to discard the changes it holds for the Core.";
    else if (err.matches(x::fs::LOCKED))
        fix = "Another Driver uses it. Stop the other Driver, or give each Driver its "
              "own state directory.";
    else
        fix = "Make sure that the Driver can write to " + path +
              " and that the disk has free space. On Linux, run 'sudo synnax-driver "
              "install' to update the service.";
    return {
        err,
        "The Driver cannot open its outbox in " + path + ": " + sentence(err) + " " +
            fix + " Then restart the Driver."
    };
}

status::Health
keys_warning(const std::filesystem::path &path, const x::errors::Error &err) {
    return {
        .variant = synnax::status::VARIANT_WARNING,
        .message = KEYS_WARNING_MSG,
        .description = "The Driver cannot use the status keys file " + path.string() +
                       ": " + sentence(err) +
                       " Arc tasks still start. A status.set node can output no key "
                       "until the Core takes its set. The next save replaces the "
                       "file, and moves a damaged file to " +
                       arc::status::damaged_path(path).string() + ".",
    };
}

namespace {
void raise_keys_warning(
    const Config &cfg,
    const std::filesystem::path &path,
    const x::errors::Error &err
) {
    auto health = keys_warning(path, err);
    LOG(WARNING) << health.message << ". " << health.description;
    cfg.keys_alert->raise(std::move(health));
}
}

status::Health outbox_stuck(
    const std::filesystem::path &dir,
    const x::telem::TimeSpan &stuck_after,
    const x::errors::Error &err
) {
    return {
        .variant = synnax::status::VARIANT_WARNING,
        .message = OUTBOX_STUCK_MSG,
        .description =
            "The Core has not taken the first Arc status set or range change for " +
            stuck_after.to_string() + ": " + sentence(err) +
            " Check that the Driver can reach the Core and that the Core "
            "is running. The Driver keeps them in " +
            dir.string() + " and sends them once the Core takes them.",
    };
}

status::Health
spool_failure(const std::filesystem::path &dir, const x::errors::Error &err) {
    const auto path = dir.string();
    std::string fix;
    if (err.matches(x::fs::LOCKED))
        fix = "Another Driver uses it. Stop the other Driver, or give each Driver its "
              "own state directory.";
    else if (err.matches(spool::INVALID_CONFIG))
        fix = "Fix the spool settings of the Driver.";
    else
        fix = "Make sure that the Driver can write to " + path +
              " and that the disk has free space. On Linux, run 'sudo synnax-driver "
              "install' to update the service.";
    return {
        .variant = synnax::status::VARIANT_WARNING,
        .message = SPOOL_FAILURE_MSG,
        .description = "The Driver cannot open its spool in " + path + ": " +
                       sentence(err) +
                       " Until it opens, tasks drop the frames that the Core cannot "
                       "take during an outage. " +
                       fix + " Then restart the Driver.",
    };
}

status::Health spool_lost(
    const std::filesystem::path &dir,
    const spool::Losses &lost,
    const std::vector<spool::BadSegment> &bad,
    const std::uint64_t cut
) {
    std::string description;
    const auto add = [&description](const std::string &part) {
        if (!description.empty()) description += ' ';
        description += part;
    };
    if (lost.frames > 0)
        add("The Core refused " + std::to_string(lost.frames) +
            " spooled frames, most often because it had stored data at their times.");
    if (lost.segments > 0)
        add("The Driver deleted " + std::to_string(lost.segments) +
            " spool segments of another cluster.");
    if (lost.deleted_samples > 0)
        add("The Driver dropped " + std::to_string(lost.deleted_samples) +
            " spooled samples of channels that were deleted from the Core.");
    if (!bad.empty()) {
        add("The Driver kept the segments that failed their checks in " + dir.string() +
            ":");
        for (const auto &segment: bad)
            description += " " + segment.path.filename().string() + ": " +
                           sentence(segment.cause);
    }
    if (cut > 0) add(spool_cut(dir, cut).description);
    return {
        .variant = synnax::status::VARIANT_WARNING,
        .message = bad.empty()
                     ? "Dropped spooled frames"
                     : "Set aside " + std::to_string(bad.size()) + " spool segments",
        .description = description,
    };
}

status::Health spool_cut(const std::filesystem::path &dir, const std::uint64_t bytes) {
    return {
        .variant = synnax::status::VARIANT_WARNING,
        .message = "Lost damaged spool data",
        .description = "A crash or a power loss damaged " + std::to_string(bytes) +
                       " bytes at the end of spool segments in " + dir.string() +
                       ". The Driver cut them, so the frames in them do not reach the "
                       "Core.",
    };
}

namespace {
/// @returns the error of a failed create of dir.
x::errors::Error
create_failed(const std::filesystem::path &dir, const std::error_code &ec) {
    return x::errors::Error(
        STATE_ERROR,
        "failed to create " + dir.string() + ": " + ec.message()
    );
}

/// @brief creates the data directory data.
/// @returns the hook that gives each file created under data the owner of data.
std::pair<x::fs::OnCreate, x::errors::Error>
create_data_dir(const std::filesystem::path &data) {
    std::error_code ec;
    std::filesystem::create_directories(data, ec);
    if (ec) return {nullptr, create_failed(data, ec)};
    return state::owner_hook(data);
}
}

std::shared_ptr<spool::Spool> open_spool(const Config &cfg) {
    const auto data = cfg.state_dir / DATA_DIR;
    auto spool_cfg = cfg.spool;
    spool_cfg.dir = data / SPOOL_DIR;
    auto [spool, err] =
        [&]() -> std::pair<std::unique_ptr<spool::Spool>, x::errors::Error> {
        auto [hook, hook_err] = create_data_dir(data);
        if (hook_err) return {nullptr, hook_err};
        // The spool runs the hook only on its files, so the directory gets it here.
        std::error_code ec;
        const bool created = std::filesystem::create_directory(spool_cfg.dir, ec);
        if (ec) return {nullptr, create_failed(spool_cfg.dir, ec)};
        if (created)
            if (auto c_err = hook(spool_cfg.dir)) return {nullptr, c_err};
        spool_cfg.on_create = std::move(hook);
        return spool::Spool::open(spool_cfg);
    }();
    if (!err) {
        if (const auto bytes = spool->cut(); bytes > 0) {
            auto health = spool_cut(spool_cfg.dir, bytes);
            LOG(WARNING) << health.message << ". " << health.description;
            cfg.spool_alert->raise(std::move(health));
        }
        return std::move(spool);
    }
    auto health = spool_failure(spool_cfg.dir, err);
    LOG(ERROR) << health.message << ". " << health.description;
    cfg.spool_alert->raise(std::move(health));
    return nullptr;
}

status::Health
outbox_write_failed(const std::filesystem::path &dir, const x::errors::Error &err) {
    return {
        .variant = synnax::status::VARIANT_WARNING,
        .message = OUTBOX_WRITE_MSG,
        .description =
            "The Driver cannot write Arc status sets or range changes to its outbox "
            "in " +
            dir.string() + ": " + sentence(err) +
            " It keeps them in memory and sends them once the Core takes them, but "
            "loses them if the Driver stops first. Check that the disk has free space "
            "and has no faults.",
    };
}

status::Health outbox_lost(const std::uint64_t calls) {
    return {
        .variant = synnax::status::VARIANT_WARNING,
        .message = OUTBOX_LOST_MSG,
        .description = "The Driver deleted " + std::to_string(calls) +
                       " Arc status sets and range changes of another cluster.",
    };
}

std::unique_ptr<outbox::Outbox>
open_outbox(Config &cfg, const std::shared_ptr<synnax::Synnax> &client) {
    const auto data = cfg.state_dir / DATA_DIR;
    const auto keys_path = data / arc::status::KEYS_FILE;
    auto outbox_cfg = cfg.outbox;
    outbox_cfg.dir = data / OUTBOX_DIR;
    outbox_cfg.cluster = cfg.remote_info.cluster_key;
    // Each send checks, because the client connects to a new Core on its own.
    outbox_cfg.check_cluster = [client, cluster = outbox_cfg.cluster] {
        return check_cluster(*client, cluster);
    };
    outbox_cfg.statuses = client->statuses;
    outbox_cfg.ranges = client->ranges;
    outbox_cfg.on_stuck =
        [alert = cfg.outbox_alert,
         dir = outbox_cfg.dir,
         after = outbox_cfg.stuck_after](const x::errors::Error &err) {
            if (!err) {
                alert->clear();
                return;
            }
            auto health = outbox_stuck(dir, after, err);
            LOG(WARNING) << health.message << ". " << health.description;
            alert->raise(std::move(health));
        };
    outbox_cfg.on_write_fault = [alert = cfg.outbox_write_alert,
                                 dir = outbox_cfg.dir](const x::errors::Error &err) {
        if (!err) {
            alert->clear();
            return;
        }
        alert->raise(outbox_write_failed(dir, err));
    };
    // The outbox serves only Arc status sets and range calls, so the rack runs
    // without it.
    auto [outbox, outbox_err] =
        [&]() -> std::pair<std::unique_ptr<outbox::Outbox>, x::errors::Error> {
        auto [hook, hook_err] = create_data_dir(data);
        if (hook_err) return {nullptr, hook_err};
        outbox_cfg.on_create = std::move(hook);
        // The keys load before the outbox opens, so a set that the outbox sends again
        // after a restart records its key.
        auto [keys, keys_err] = arc::status::Keys::open(
            keys_path,
            cfg.remote_info.cluster_key.to_string(),
            cfg.status_keys,
            outbox_cfg.on_create
        );
        cfg.status_keys_store = {keys, keys_err};
        if (keys == nullptr) return outbox::Outbox::open(outbox_cfg);
        // Raised before the outbox opens, so the first saved key clears it.
        if (keys_err) raise_keys_warning(cfg, keys_path, keys_err);
        cfg.status_keys_store.second = x::errors::NIL;
        outbox_cfg.on_resolved = [keys, alert = cfg.keys_alert](
                                     const std::string &key_or_name,
                                     const std::string &key
                                 ) {
            const auto err = keys->set(key_or_name, key);
            if (!err) {
                alert->clear();
                return x::errors::NIL;
            }
            return x::errors::Error(
                err,
                "The Core took the set, but the Driver cannot save the key of \"" +
                    key_or_name + "\": " + err.data()
            );
        };
        return outbox::Outbox::open(outbox_cfg);
    }();
    if (outbox_err) {
        cfg.outbox_err = outbox_failure(outbox_cfg.dir, outbox_err);
        LOG(ERROR) << OUTBOX_FAILURE_MSG << ". " << cfg.outbox_err.data();
        // Another Driver can hold the outbox, so the keys file next to it stays as it
        // is.
        cfg.status_keys_store = {nullptr, cfg.outbox_err};
    } else if (auto &[keys, keys_err] = cfg.status_keys_store; keys == nullptr) {
        keys_err = arc::status::keys_failure(keys_path, keys_err);
        LOG(ERROR) << "[rack] " << keys_err.data();
    } else if (const auto err = keys->remove_temps()) {
        raise_keys_warning(cfg, keys_path, err);
    }
    if (outbox != nullptr && outbox->deleted() > 0) {
        auto health = outbox_lost(outbox->deleted());
        LOG(WARNING) << health.message << ". " << health.description;
        cfg.outbox_lost_alert->raise(std::move(health));
    }
    return std::move(outbox);
}

bool Rack::should_exit(
    const x::errors::Error &err,
    const std::function<void()> &on_shutdown,
    const bool reconnecting,
    const bool expired
) {
    if (!err) return false;
    if (!expired && waits_out(err, reconnecting)) {
        if (reconnecting) this->warn_while_waiting(err);
        if (reconnecting ? this->breaker.wait_unlimited(err) : this->breaker.wait(err))
            return false;
    }
    this->end_run(err, on_shutdown);
    return true;
}

void Rack::end_run(
    const x::errors::Error &err,
    const std::function<void()> &on_shutdown
) {
    {
        const std::lock_guard lock{this->mu};
        // A stop came first, so the error did not stop the rack.
        if (!this->breaker.running()) return;
        this->run_err = err;
    }
    if (on_shutdown) on_shutdown();
}

std::unique_ptr<update::Updater> Rack::new_updater(
    const Config &cfg,
    const std::shared_ptr<synnax::Synnax> &client,
    const std::function<void()> &on_shutdown
) {
    const auto update_err = daemon::can_update();
    if (update_err)
        LOG(INFO) << "[update] off: " << update_err.data();
    else if (const auto err = daemon::clear_update())
        LOG(WARNING) << "[update] " << err.data();
    return std::make_unique<update::Updater>(update::Config{
        .self =
            {
                .version = driver::version::get(),
                .platform = daemon::platform(),
                .instance = x::uuid::create(),
                .updatable = !update_err,
            },
        .check =
            [client](const update::Check &check, const x::telem::TimeSpan timeout) {
                return client->racks.check_update(
                    check,
                    std::chrono::system_clock::now() +
                        std::chrono::duration_cast<std::chrono::system_clock::duration>(
                            timeout.chrono()
                        )
                );
            },
        .prepare = [&cfg](const std::string &version, x::breaker::Breaker &breaker)
            -> std::pair<std::filesystem::path, x::errors::Error> {
            const auto [source, err] = cfg.update_source();
            if (err) return {{}, err};
            return update::prepare(
                source,
                {.version = version, .platform = daemon::platform()},
                daemon::update_dir(),
                breaker
            );
        },
        .running_tasks =
            [this] {
                std::vector<update::RunningTask> out;
                const std::lock_guard lock{this->mu};
                if (this->task_manager == nullptr) return out;
                for (auto &[key, name]: this->task_manager->running_tasks())
                    out.push_back({.key = key, .name = std::move(name)});
                return out;
            },
        .install = daemon::install_update,
        .restart = [this, on_shutdown] { this->end_run(RESTARTING, on_shutdown); },
    });
}

void Rack::warn_while_waiting(const x::errors::Error &err) {
    this->task_manager->set_rack_warning(
        this->wait_warning.failed(err, x::telem::Timestamp::now())
    );
}

void Rack::report_stopped(
    const synnax::status::Client &client,
    const synnax::rack::Key key
) const {
    synnax::rack::Status stopped{
        .name = this->task_manager->rack_name(),
        .variant = synnax::status::VARIANT_INFO,
        .message = "Driver stopped",
        .description = "The Driver takes no commands until it starts again.",
        .time = x::telem::Timestamp::now(),
        .details = synnax::rack::StatusDetails{.running = false},
        .owner = synnax::rack::resource_id(key),
    };
    if (const auto err = client.set(stopped))
        LOG(WARNING) << "failed to report that the Driver stopped: " << err;
}

void Rack::reached_core() {
    this->breaker.reset();
    this->task_manager->set_rack_warning(
        this->wait_warning.reached(x::telem::Timestamp::now())
    );
}

namespace {
/// @returns the rack status while the Core runs another minor, which err describes.
/// advice is what a person does about it, from update_advice.
status::Health needs_update(const x::errors::Error &err, const std::string &advice) {
    return {
        .variant = synnax::status::VARIANT_ERROR,
        .message = NEEDS_UPDATE_MSG,
        .description =
            sentence(err) +
            " The Driver keeps its running tasks and starts no new ones. The "
            "Console cannot stop the tasks until the Driver restarts. " +
            advice,
    };
}
}

Rack::Rack(const x::breaker::Config &breaker_config):
    Rack(breaker_config, [](const std::string &core_version) {
        return synnax::connection::versions_compatible(
            driver::version::get(),
            core_version
        );
    }) {}

Rack::~Rack() {
    this->stop();
    // A detached worker still uses the task manager, so it lives until the process
    // exits.
    if (this->task_manager != nullptr &&
        this->task_manager->detached_worker_running()) {
        [[maybe_unused]] const auto *const leaked = this->task_manager.release();
    }
}

void Rack::run(x::args::Parser &args, const std::function<void()> &on_shutdown) {
    x::thread::set_name("rack");
    LOG(INFO) << x::thread::rt::capabilities();
    Config cfg;
    const auto started = std::chrono::steady_clock::now();
    while (true) {
        auto [loaded, err] = Config::load(args, this->breaker, this->cancelers);
        if (!err) {
            cfg = std::move(loaded);
            break;
        }
        // A failed load returns the settings it read before it failed, so the timeout
        // comes from them, or is the default.
        const auto timeout = loaded.retry.startup_timeout;
        const bool expired = timeout != x::telem::TimeSpan::ZERO() &&
                             std::chrono::steady_clock::now() - started >=
                                 timeout.chrono();
        if (this->should_exit(err, on_shutdown, false, expired)) return;
    }
    VLOG(1) << "loaded config. starting task manager";
    const auto rt_manager = std::make_shared<x::thread::rt::Manager>();
    const auto gate = cfg.hold.gate;
    // The calls that a stop gives time to finish. It owns the login, so a renewed API
    // key reaches every client and the logout gets that time too.
    auto closing_cfg = cfg.connection;
    closing_cfg.canceler = cfg.cancelers.closing;
    const auto closing = std::make_shared<synnax::Synnax>(
        closing_cfg,
        std::vector<std::shared_ptr<freighter::Middleware>>{gate}
    );
    cfg.hold.client = cfg.new_client({}, closing->auth);
    // They have no gate, so they reach a Core that this Driver cannot work with too.
    std::unique_ptr<log::Sender> log_sender;
    std::unique_ptr<update::Updater> updater;
    if (!cfg.logs_in_as_rack())
        this->log.reset();
    else {
        const auto ungated = std::make_shared<synnax::Synnax>(
            closing_cfg,
            std::vector<std::shared_ptr<freighter::Middleware>>{},
            closing->auth
        );
        log_sender = std::make_unique<log::Sender>(
            *this->log,
            [ungated](const log::Entries &entries) {
                return ungated->racks.write_log(entries);
            }
        );
        updater = this->new_updater(cfg, ungated, on_shutdown);
    }
    // Updates the Driver if it can, and returns what a person does if it did not.
    const auto update = [&] {
        if (updater == nullptr) return update_advice(false);
        const auto failure = updater->connect(this->breaker);
        return update_advice(updater->updatable(), failure);
    };
    cfg.update_advice = update();
    if (!this->breaker.running()) return;
    const auto client = cfg.new_client({gate}, closing->auth);
    auto outbox = open_outbox(cfg, closing);
    // A Driver that logs in with a password has no key to renew.
    std::shared_ptr<key::Renewer> renewer;
    if (!cfg.connection.api_key.empty()) {
        key::Save save;
        if (cfg.api_key_persisted)
            save = [&args, conn = cfg.connection](const std::string &token) mutable {
                conn.api_key = token;
                return Config::save_api_key(args, conn);
            };
        // The gate can hold calls for days, so the renewer uses the client without it.
        renewer = std::make_shared<key::Renewer>(
            cfg.key_renewal,
            cfg.hold.client,
            std::move(save),
            cfg.api_key_alert
        );
    }
    x::defer::defer stop_renewer([renewer] {
        if (renewer != nullptr) renewer->stop();
    });
    const auto spool = open_spool(cfg);
    // Destroyed after the task manager closes, which stops the forwarders that spool.
    std::unique_ptr<spool::Drainer> drainer;
    // A Core that this Driver cannot work with could refuse frames that the matching
    // Driver would deliver, so the spool waits for that Driver.
    if (spool != nullptr && !cfg.incompatible_core_version)
        drainer = std::make_unique<spool::Drainer>(spool::DrainerConfig{
            .spool = spool,
            .client = client,
            .cluster = cfg.remote_info.cluster_key,
            .commit_bytes = cfg.spool_commit_size,
            .on_loss = [alert = cfg.spool_alert,
                        spool,
                        dir = cfg.state_dir / DATA_DIR / SPOOL_DIR](
                           const spool::Losses &lost,
                           const std::vector<spool::BadSegment> &bad
                       ) {
                auto health = spool_lost(dir, lost, bad, spool->cut());
                LOG(WARNING) << health.message << ". " << health.description;
                alert->raise(std::move(health));
            },
        });
    {
        std::lock_guard lock{this->mu};
        // A stop that came first sees no task manager, so none starts.
        if (!this->breaker.running()) return;
        // One task manager serves every run, so a worker that it detached never
        // outlives it. A Core outage only reopens its streamer.
        this->task_manager = std::make_unique<task::Manager>(
            cfg.rack,
            client,
            cfg.new_factory(client, rt_manager),
            std::pair<std::shared_ptr<outbox::Outbox>, x::errors::Error>{
                std::move(outbox),
                cfg.outbox_err
            },
            cfg.manager,
            cfg.outage,
            spool,
            spool::Header{
                .cluster = cfg.remote_info.cluster_key,
                .rack = cfg.rack.key,
                .version = driver::version::get(),
            }
        );
    }
    this->wait_warning = WaitWarning(cfg.manager.core_warning_delay);
    // A run that lost the Core leaves its tasks running for the next run.
    x::defer::defer close([this, &closing, &cfg] {
        this->task_manager->close();
        {
            std::lock_guard lock{this->mu};
            this->tasks_stopped = std::chrono::steady_clock::now();
        }
        this->cv.notify_all();
        this->task_manager->finish_statuses(closing->statuses);
        this->report_stopped(closing->statuses, cfg.rack.key);
        // A detached worker still uses the task manager.
        if (this->task_manager->detached_worker_running()) return;
        std::unique_ptr<task::Manager> manager;
        {
            std::lock_guard lock{this->mu};
            manager = std::move(this->task_manager);
        }
        // The outbox goes with the manager, and waits for its send in progress.
        manager.reset();
    });
    while (true) {
        const auto err = this->task_manager->run([this]() { this->reached_core(); });
        // Tasks reach the Core again only after a check passes, so none writes to a
        // Core on another minor. A stop leaves the gate open for the last statuses.
        if (this->breaker.running()) gate->close();
        if (this->should_exit(err, on_shutdown, true) || !this->breaker.running())
            return;
        // One try for each connect, because a failure can last for days.
        std::optional<std::string> advice;
        // The factories hold the Core version and cluster from startup, so a new
        // cluster, or a Core that became compatible, needs a new Driver process.
        while (
            const auto check_err = cfg.check_core(*cfg.hold.client, this->compatible)) {
            if (check_err.matches(NEEDS_UPDATE)) {
                if (!advice.has_value()) advice = update();
                if (!this->breaker.running()) return;
                if (cfg.hold.update->get() == std::nullopt)
                    LOG(ERROR) << NEEDS_UPDATE_MSG << ". " << check_err.data();
                cfg.hold.update->raise(needs_update(check_err, *advice));
                // The state can last for days, so the wait logs nothing.
                this->breaker.wait_for(this->update_check_interval);
                if (!this->breaker.running()) return;
                continue;
            }
            if (check_err.matches(CORE_CHANGED))
                LOG(ERROR) << "Core changed cluster or version, restarting: "
                           << check_err.data();
            if (this->should_exit(check_err, on_shutdown, true)) return;
        }
        if (!advice.has_value()) advice = update();
        if (!this->breaker.running()) return;
        cfg.hold.update->clear();
        gate->open();
    }
}

void Rack::start(x::args::Parser &args, std::function<void()> on_shutdown) {
    this->cancelers = {
        .calls = std::make_shared<freighter::Canceler>(),
        .closing = std::make_shared<freighter::Canceler>(),
    };
    this->tasks_stopped.reset();
    this->ended = false;
    this->breaker.start();
    this->run_thread = std::thread(
        [this, args, callback = std::move(on_shutdown)]() mutable {
            this->run(args, callback);
            {
                std::lock_guard lock{this->mu};
                this->ended = true;
            }
            this->cv.notify_all();
        }
    );
}

std::chrono::steady_clock::time_point closing_deadline(
    const std::chrono::steady_clock::time_point stop,
    const std::chrono::steady_clock::time_point tasks_stopped
) {
    return std::max(
        stop + CLOSING_TIME.chrono(),
        tasks_stopped + MIN_CLOSING_TIME.chrono()
    );
}

void Rack::end_closing() {
    const auto stop = std::chrono::steady_clock::now();
    std::unique_lock lock{this->mu};
    const auto has_ended = [this] { return this->ended; };
    if (this->cv.wait_until(lock, stop + CLOSING_TIME.chrono(), has_ended)) return;
    // A load has no tasks to wait for.
    if (this->task_manager != nullptr)
        this->cv.wait(lock, [this] {
            return this->ended || this->tasks_stopped.has_value();
        });
    if (this->tasks_stopped.has_value() &&
        this->cv
            .wait_until(lock, closing_deadline(stop, *this->tasks_stopped), has_ended))
        return;
    lock.unlock();
    this->cancelers.closing->cancel();
}

x::errors::Error Rack::stop() {
    if (!this->breaker.stop()) return x::errors::NIL;
    {
        std::lock_guard lock{this->mu};
        if (this->task_manager != nullptr)
            this->task_manager->stop(this->cancelers.calls);
        else
            this->cancelers.calls->cancel();
    }
    this->end_closing();
    this->run_thread.join();
    return this->run_err;
}
}
