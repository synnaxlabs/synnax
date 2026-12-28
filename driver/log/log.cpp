// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <iterator>
#include <string>
#include <string_view>
#include <utility>

#include "absl/base/log_severity.h"
#include "absl/log/log_sink_registry.h"
#include "absl/time/time.h"

#include "x/cpp/strings/strings.h"
#include "x/cpp/thread/thread.h"

#include "driver/log/log.h"

namespace driver::log {
namespace {
/// @brief what an entry counts for beside its text.
constexpr std::size_t ENTRY_OVERHEAD = 64;

/// @brief the longest wait between two sends that fail.
const x::telem::TimeSpan MAX_RETRY_INTERVAL = 10 * x::telem::SECOND;

std::size_t size_of(const synnax::installation::LogEntry &entry) {
    return ENTRY_OVERHEAD + entry.logger.size() + entry.message.size();
}

std::string level_of(const absl::LogEntry &entry) {
    switch (entry.log_severity()) {
        case absl::LogSeverity::kInfo:
            return entry.verbosity() > 0 ? synnax::installation::LOG_LEVEL_DEBUG
                                         : synnax::installation::LOG_LEVEL_INFO;
        case absl::LogSeverity::kWarning:
            return synnax::installation::LOG_LEVEL_WARN;
        case absl::LogSeverity::kError:
            return synnax::installation::LOG_LEVEL_ERROR;
        case absl::LogSeverity::kFatal:
            break;
    }
    return synnax::installation::LOG_LEVEL_FATAL;
}

/// @brief removes the name in brackets that starts most lines of the Driver, such as
/// "[ethercat] ", from message and returns it. Returns an empty name when there is
/// none.
std::string cut_logger(std::string_view &message) {
    if (!message.starts_with('[')) return "";
    const auto end = message.find("] ");
    if (end == std::string_view::npos) return "";
    const auto name = message.substr(1, end - 1);
    if (name.empty() || name.find_first_of(" []") != std::string_view::npos) return "";
    message.remove_prefix(end + 2);
    return std::string(name);
}

/// @brief returns text as valid UTF-8, which the Core needs. A device or the system can
/// put other bytes in an error.
std::string to_utf8(const std::string_view text) {
    std::string out(text);
    if (!x::strings::valid_utf8(out))
        std::ranges::replace_if(
            out,
            [](const char c) { return static_cast<unsigned char>(c) >= 0x80; },
            '?'
        );
    return out;
}
}

Buffer::Buffer(const std::size_t max_size): max_size(max_size) {
    absl::AddLogSink(this);
}

Buffer::~Buffer() {
    absl::RemoveLogSink(this);
}

void Buffer::Send(const absl::LogEntry &entry) {
    std::string_view message = entry.text_message();
    synnax::installation::LogEntry line{
        .time = x::telem::Timestamp(absl::ToUnixNanos(entry.timestamp())),
        .level = level_of(entry),
        .logger = to_utf8(cut_logger(message)),
        .message = to_utf8(message),
    };
    std::lock_guard lock{this->mu};
    this->size += size_of(line);
    this->entries.push_back(std::move(line));
    while (this->size > this->max_size) {
        this->size -= size_of(this->entries.front());
        this->entries.pop_front();
        this->dropped++;
    }
}

Entries Buffer::take() {
    std::deque<synnax::installation::LogEntry> taken;
    std::uint64_t lost = 0;
    {
        std::lock_guard lock{this->mu};
        std::swap(taken, this->entries);
        std::swap(lost, this->dropped);
        this->size = 0;
    }
    Entries out;
    out.reserve(taken.size() + 1);
    if (lost > 0)
        out.push_back({
            .time = taken.empty() ? x::telem::Timestamp::now() : taken.front().time,
            .level = synnax::installation::LOG_LEVEL_WARN,
            .logger = "log",
            .message = "dropped " + std::to_string(lost) +
                       (lost == 1 ? " older line" : " older lines") +
                       " that did not reach the Core in time",
        });
    std::ranges::move(taken, std::back_inserter(out));
    return out;
}

Sender::Sender(Buffer &buffer, Write write, const x::telem::TimeSpan interval):
    buffer(buffer),
    write(std::move(write)),
    interval(interval),
    breaker(x::breaker::Config{.name = "log"}) {
    this->breaker.start();
    this->thread = std::thread([this] { this->run(); });
}

Sender::~Sender() {
    this->stop();
}

void Sender::stop() {
    this->breaker.stop();
    if (this->thread.joinable()) this->thread.join();
}

// Nothing here logs: a line about a send would need a send of its own.
void Sender::run() {
    x::thread::set_name("log");
    const x::breaker::Config retry{
        .base_interval = this->interval,
        .scale = 2,
        .max_interval = std::max(this->interval, MAX_RETRY_INTERVAL),
    };
    Entries pending;
    std::size_t failures = 0;
    while (true) {
        // A stop during the wait still sends the last lines, but not to a Core that did
        // not take the ones before them.
        const bool running = this->breaker.running();
        if (!running && failures > 0) return;
        if (pending.empty()) pending = this->buffer.take();
        if (!pending.empty()) {
            if (this->write(pending))
                failures++;
            else {
                failures = 0;
                pending.clear();
            }
        }
        if (!running) return;
        this->breaker.wait_for(
            failures == 0 ? this->interval : retry.interval(failures)
        );
    }
}
}
