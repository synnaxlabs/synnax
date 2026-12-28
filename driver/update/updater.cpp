// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <atomic>
#include <limits>
#include <memory>
#include <sstream>
#include <tuple>

#include "absl/log/log.h"

#include "x/cpp/thread/thread.h"

#include "driver/update/updater.h"

namespace driver::update {
namespace {
using Prepared = std::pair<std::filesystem::path, x::errors::Error>;

/// @brief gets a release ready while the checks go on, so the Core knows that the
/// Driver is still there.
class Preparation {
    x::breaker::Breaker breaker{x::breaker::Config{.name = "update.prepare"}};
    std::atomic<bool> finished = false;
    Prepared result;
    std::thread thread;

public:
    Preparation(const Config &cfg, const std::string &version) {
        this->breaker.start();
        this->thread = std::thread([this, &cfg, version] {
            x::thread::set_name("update.prepare");
            this->result = cfg.prepare(version, this->breaker);
            this->finished = true;
        });
    }

    ~Preparation() {
        this->breaker.stop();
        this->thread.join();
    }

    Preparation(const Preparation &) = delete;
    Preparation &operator=(const Preparation &) = delete;

    /// @returns the result, or nullptr while the preparation goes on.
    [[nodiscard]] const Prepared *get() const {
        return this->finished ? &this->result : nullptr;
    }
};

/// @brief the numbers of a version. A final release comes after its candidates.
struct Version {
    int major = 0, minor = 0, patch = 0;
    int candidate = std::numeric_limits<int>::max();
};

bool same_minor(const Version &a, const Version &b) {
    return std::tie(a.major, a.minor) == std::tie(b.major, b.minor);
}

/// @brief parses a version such as 0.63.1 or 0.64.0-rc.2, or returns nullopt when it is
/// malformed.
std::optional<Version> parse_version(const std::string &text) {
    std::istringstream stream(text);
    Version v;
    char dot1 = 0, dot2 = 0;
    if (!(stream >> v.major >> dot1 >> v.minor >> dot2 >> v.patch) || dot1 != '.' ||
        dot2 != '.')
        return std::nullopt;
    std::string suffix;
    if (!std::getline(stream, suffix, '.')) return v;
    if (suffix != "-rc" || !(stream >> v.candidate)) return std::nullopt;
    return v;
}

Failure create_failure(
    const std::string &message,
    const x::errors::Error &err,
    const std::string &next
) {
    const auto &cause = err.data();
    return {
        .message = message,
        .description = cause + (cause.ends_with('.') ? " " : ". ") + next,
    };
}
}

bool outdated(const std::string &mine, const std::string &core) {
    const auto a = parse_version(mine), b = parse_version(core);
    if (!a || !b) return false;
    const auto is_dev = [](const Version &v) { return v.major == 0 && v.minor == 0; };
    if (is_dev(*a) || is_dev(*b)) return false;
    if (!same_minor(*a, *b)) return true;
    return std::tie(a->patch, a->candidate) < std::tie(b->patch, b->candidate);
}

Updater::Updater(Config cfg):
    cfg(std::move(cfg)), breaker(x::breaker::Config{.name = "update"}) {
    this->breaker.start();
    this->thread = std::thread([this] { this->run(); });
}

Updater::~Updater() {
    this->stop();
}

void Updater::stop() {
    {
        const std::lock_guard lock{this->mu};
        this->breaker.stop();
    }
    this->cv.notify_all();
    if (this->thread.joinable()) this->thread.join();
}

std::optional<Failure> Updater::connect(x::breaker::Breaker &breaker) {
    {
        const std::lock_guard lock{this->mu};
        this->wake = this->connecting = true;
        this->connected_at = std::chrono::steady_clock::now();
        this->failure.reset();
    }
    this->cv.notify_all();
    while (this->is_connecting() && breaker.running())
        breaker.wait_for(10 * x::telem::MILLISECOND);
    const std::lock_guard lock{this->mu};
    return this->failure;
}

void Updater::wait(const std::optional<TimePoint> &limit) {
    std::unique_lock lock{this->mu};
    const TimePoint next = std::chrono::steady_clock::now() +
                           this->cfg.interval.chrono();
    this->cv.wait_until(lock, std::min(next, limit.value_or(next)), [this] {
        return this->wake || !this->breaker.running();
    });
    this->wake = false;
}

std::optional<Updater::TimePoint> Updater::own_limit(const std::string &version) {
    const auto mine = parse_version(this->cfg.self.version);
    const auto theirs = parse_version(version);
    // No task can start against another minor, so the wait costs nothing.
    if (!mine || !theirs || !same_minor(*mine, *theirs)) return std::nullopt;
    const std::lock_guard lock{this->mu};
    return this->connected_at + this->cfg.patience.chrono();
}

bool Updater::is_connecting() {
    const std::lock_guard lock{this->mu};
    return this->connecting;
}

bool Updater::settled() const {
    return std::chrono::steady_clock::now() - this->started >=
           this->cfg.min_uptime.chrono();
}

void Updater::end_connect(std::optional<Failure> failure) {
    const std::lock_guard lock{this->mu};
    if (!this->connecting) return;
    this->connecting = false;
    this->failure = std::move(failure);
}

void Updater::run() {
    x::thread::set_name("update");
    /// @brief the update in progress.
    struct Job {
        /// @brief the request of a person, or nullopt for an update at a connect.
        std::optional<Request> request;
        std::string version;
        /// @brief null for a restart.
        std::unique_ptr<Preparation> preparation;
        /// @brief when an update at a connect must end, or nullopt for never.
        std::optional<TimePoint> limit;

        /// @returns the time until limit, or max when it is less.
        [[nodiscard]] x::telem::TimeSpan remaining(const x::telem::TimeSpan max) const {
            if (!this->limit.has_value()) return max;
            return std::min(
                max,
                x::telem::TimeSpan(*this->limit - std::chrono::steady_clock::now())
            );
        }

        [[nodiscard]] bool late() const {
            return this->remaining(x::telem::SECOND) <= x::telem::TimeSpan::ZERO();
        }
    };
    std::optional<Job> job;
    Check check = this->cfg.self;
    const auto limit = [&job] {
        return job.and_then([](const Job &j) { return j.limit; });
    };
    for (; this->breaker.running(); this->wait(limit())) {
        if (job.has_value() && job->late()) {
            Failure failure{
                .message = "Version " + job->version + " was not ready in time",
                .description = "The Driver goes on with its version. It tries again at "
                               "its next connect.",
            };
            LOG(WARNING) << "[update] " << failure.message << ". "
                         << failure.description;
            // The tasks start after this, so nothing of the job can stay.
            job.reset();
            this->end_connect(std::move(failure));
        }
        // Read before the check, so an answer from before the connect does not end it.
        const bool connecting = this->is_connecting();
        const auto [answer, err] = this->cfg.check(
            check,
            job ? job->remaining(this->cfg.timeout) : this->cfg.timeout
        );
        if (err) {
            // The Core ends a request when the checks stay away, so none is dropped
            // here.
            if (connecting && !job.has_value()) this->end_connect({});
            continue;
        }
        // The Core has the failure now, and ends the request.
        const bool failed = check.failure.has_value();
        const auto &request = answer.request;
        const auto has_ended = [&] {
            return failed || !request.has_value() || request->key != job->request->key;
        };
        if (job.has_value() && job->request.has_value() && has_ended()) {
            job.reset();
            check = this->cfg.self;
        }
        if (!job.has_value() && request.has_value() && !failed) {
            const bool restarts = request->version == this->cfg.self.version;
            LOG(INFO) << "[update] a person asked for "
                      << (restarts ? "a restart" : "version " + request->version);
            job = Job{.request = request, .version = request->version};
            check.request = request->key;
            if (!restarts)
                job->preparation = std::make_unique<Preparation>(
                    this->cfg,
                    job->version
                );
        } else if (
            !job.has_value() && connecting && this->cfg.self.updatable &&
            answer.version.has_value() &&
            outdated(this->cfg.self.version, *answer.version) &&
            this->cfg.running_tasks().empty()
        ) {
            LOG(INFO) << "[update] the Core has version " << *answer.version;
            job = Job{
                .version = *answer.version,
                .preparation = std::make_unique<Preparation>(
                    this->cfg,
                    *answer.version
                ),
                .limit = this->own_limit(*answer.version),
            };
        }
        // The tasks do not wait for the request of a person.
        if (connecting && (!job.has_value() || job->request.has_value()))
            this->end_connect({});
        if (!job.has_value()) continue;
        std::optional<std::filesystem::path> binary;
        std::optional<Failure> failure;
        if (job->preparation != nullptr) {
            const auto *const prepared = job->preparation->get();
            if (prepared == nullptr || job->late()) continue;
            if (prepared->second)
                failure = create_failure(
                    "Could not get version " + job->version + " ready",
                    prepared->second,
                    "No task was stopped."
                );
            binary = prepared->first;
        }
        // An update at a connect does not repeat, so it needs no wait.
        if (!failure.has_value() && job->request.has_value() && !this->settled())
            continue;
        if (!failure.has_value())
            failure = this->finish(job->request, job->version, binary);
        if (failure.has_value())
            LOG(ERROR) << "[update] " << failure->message << ". "
                       << failure->description;
        if (job->request.has_value()) {
            check.failure = std::move(failure);
        } else if (this->breaker.running()) {
            job.reset();
            this->end_connect(std::move(failure));
        }
    }
}

std::optional<Failure>
Updater::check_tasks(const std::vector<x::uuid::UUID> &agreed) const {
    std::string unknown;
    for (const auto &task: this->cfg.running_tasks())
        if (std::ranges::find(agreed, task.key) == agreed.end())
            unknown += (unknown.empty() ? "" : ", ") + task.name;
    if (unknown.empty()) return std::nullopt;
    return Failure{
        .message = "A task started before the update",
        .description = "The update would stop tasks that nobody agreed to stop: " +
                       unknown + ". No task was stopped. Update again.",
    };
}

std::optional<Failure> Updater::finish(
    const std::optional<Request> &request,
    const std::string &version,
    const std::optional<std::filesystem::path> &binary
) {
    const auto agreed = request.has_value() ? request->tasks
                                            : std::vector<x::uuid::UUID>{};
    if (auto unknown = this->check_tasks(agreed)) return unknown;
    if (request.has_value()) {
        auto last = this->cfg.self;
        last.request = request->key;
        last.stopping = true;
        const auto [answer, err] = this->cfg.check(last, this->cfg.timeout);
        // The Core can have the check without this Driver having the answer. Then the
        // request would stand until this Driver reaches the Core again, however late.
        if (err)
            return create_failure(
                "Lost the Core before the update",
                err,
                "No task was stopped. Update again."
            );
        if (!answer.request.has_value() || answer.request->key != request->key)
            return std::nullopt;
        if (auto unknown = this->check_tasks(agreed)) return unknown;
    }
    if (binary.has_value()) {
        const auto err = this->cfg.install(*binary, this->breaker);
        if (err.matches(UNKNOWN_OUTCOME))
            return create_failure(
                "No answer whether version " + version + " is installed",
                err,
                "No task was stopped. If the new version is in place, the Driver uses it "
                "from its next start. Update again to be sure."
            );
        if (err)
            return create_failure(
                "Could not install version " + version,
                err,
                "No task was stopped."
            );
        // The install can take seconds, in which a task can start.
        if (auto unknown = this->check_tasks(agreed)) {
            unknown->description += " Version " + version +
                                    " is in place for the next start of the Driver.";
            return unknown;
        }
    }
    LOG(INFO) << "[update] restarting the Driver";
    this->cfg.restart();
    // The process ends now, so the update is not done a second time.
    this->breaker.stop();
    return std::nullopt;
}
}
