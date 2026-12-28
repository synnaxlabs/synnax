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
#include <memory>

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

Failure failure(
    const std::string &message,
    const x::errors::Error &err,
    const std::string &next
) {
    return {.message = message, .description = err.data() + ". " + next};
}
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
    this->breaker.stop();
    if (this->thread.joinable()) this->thread.join();
}

void Updater::run() {
    x::thread::set_name("update");
    Progress progress;
    std::unique_ptr<Preparation> preparation;
    for (; this->breaker.running(); this->breaker.wait_for(this->cfg.interval)) {
        const auto [request, err] = this->cfg.check(progress);
        // The Core ends a request when the checks stay away, so none is dropped here.
        if (err) continue;
        if (!request.has_value() || progress.failure.has_value()) {
            preparation.reset();
            progress = {};
            continue;
        }
        const bool restarts = request->version == this->cfg.version;
        if (request->key != progress.request) {
            LOG(INFO) << "[update] a person asked for "
                      << (restarts ? "a restart" : "version " + request->version);
            preparation.reset();
            progress = {.request = request->key};
            if (!restarts) {
                progress.stage = STAGE_DOWNLOADING;
                preparation = std::make_unique<Preparation>(
                    this->cfg,
                    request->version
                );
            }
        }
        std::optional<std::filesystem::path> binary;
        if (preparation != nullptr) {
            const auto *const prepared = preparation->get();
            if (prepared == nullptr) continue;
            if (prepared->second)
                progress.failure = failure(
                    "Could not get version " + request->version + " ready",
                    prepared->second,
                    "No task was stopped."
                );
            binary = prepared->first;
        }
        if (!progress.failure.has_value())
            progress.failure = this->finish(*request, binary);
        if (progress.failure.has_value())
            LOG(ERROR) << "[update] " << progress.failure->message << ". "
                       << progress.failure->description;
    }
}

std::optional<Failure> Updater::check_tasks(const Request &request) const {
    std::string unknown;
    for (const auto &task: this->cfg.running_tasks())
        if (std::ranges::find(request.tasks, task.key) == request.tasks.end())
            unknown += (unknown.empty() ? "" : ", ") + task.name;
    if (unknown.empty()) return std::nullopt;
    return Failure{
        .message = "A task started after the update was confirmed",
        .description = "The update would stop tasks that nobody agreed to stop: " +
                       unknown + ". No task was stopped. Confirm the update again.",
    };
}

std::optional<Failure> Updater::finish(
    const Request &request,
    const std::optional<std::filesystem::path> &binary
) {
    if (auto unknown = this->check_tasks(request)) return unknown;
    const auto [confirmed, err] = this->cfg.check(
        {.request = request.key, .stage = STAGE_STOPPING}
    );
    // The Core can have the check without this Driver having the answer. Then the
    // request would stand until this Driver reaches the Core again, however late.
    if (err)
        return failure(
            "Lost the Core before the update",
            err,
            "No task was stopped. Update again."
        );
    if (!confirmed.has_value() || confirmed->key != request.key) return std::nullopt;
    if (auto unknown = this->check_tasks(request)) return unknown;
    if (binary.has_value()) {
        const auto install_err = this->cfg.install(*binary, this->breaker);
        if (install_err.matches(UNKNOWN_OUTCOME))
            return failure(
                "No answer whether version " + request.version + " is installed",
                install_err,
                "No task was stopped. If the new version is in place, the Driver uses it "
                "from its next start. Update again to be sure."
            );
        if (install_err)
            return failure(
                "Could not install version " + request.version,
                install_err,
                "No task was stopped."
            );
    }
    LOG(INFO) << "[update] restarting the Driver";
    this->cfg.restart();
    // The process ends now, so the request is not done a second time.
    this->breaker.stop();
    return std::nullopt;
}
}
