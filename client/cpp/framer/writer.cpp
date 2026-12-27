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
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <memory>
#include <mutex>
#include <optional>
#include <string>
#include <tuple>
#include <utility>

#include "client/cpp/framer/framer.h"
#include "x/cpp/defer/defer.h"
#include "x/cpp/telem/uptime.h"

#include "core/pkg/transport/grpc/framer/framer.pb.h"

namespace synnax::framer {
namespace {
std::int32_t command(const WriterCommand cmd) {
    return static_cast<std::int32_t>(cmd);
}

/// @brief the age that a write must reach before the request names it.
constexpr auto MIN_AGE = 100 * x::telem::MILLISECOND;

/// @brief the age on the wire of a series whose event time is unknown.
constexpr std::int64_t UNKNOWN_AGE = -1;

/// @brief sets the send time of req, unless no series of fr has an event time. Sets the
/// ages when one of them reaches MIN_AGE or is unknown. A channel with more than one
/// series takes the age of the newest event, or an unknown age when one of them is.
void set_ages(const x::telem::Frame &fr, grpc::framer::WriterRequest &req) {
    req.clear_sent();
    req.clear_ages();
    const auto unknown = [](const x::telem::Series &s) {
        return s.event_time.nanoseconds() == 0;
    };
    if (fr.series == nullptr || std::ranges::all_of(*fr.series, unknown)) return;
    const auto now = x::telem::uptime();
    req.set_sent(now.nanoseconds());
    if (std::ranges::none_of(*fr.series, [&](const auto &s) {
            return unknown(s) || now - s.event_time >= MIN_AGE;
        }))
        return;
    auto &ages = *req.mutable_ages();
    for (const auto &[key, s]: fr) {
        const auto age = unknown(s) ? UNKNOWN_AGE
                                    : std::max<std::int64_t>(
                                          (now - s.event_time).nanoseconds(),
                                          0
                                      );
        const auto [it, added] = ages.try_emplace(key, age);
        if (!added) it->second = std::min(it->second, age);
    }
}
}

std::pair<Writer, x::errors::Error> Client::open_writer(
    const WriterConfig &cfg,
    const std::shared_ptr<freighter::Canceler> &canceler
) const {
    Codec codec(this->channel_client);
    if (const auto codec_err = codec.update(cfg.channels, canceler, cfg.data_types))
        return {Writer(), codec_err};
    auto [net_writer, err] = this->writer_client->stream_cancellable(
        "/frame/write",
        canceler
    );
    if (err) return {Writer(), err};
    grpc::framer::WriterRequest req;
    req.set_command(command(WriterCommand::Open));
    if (const auto cfg_err = cfg.to_proto(req.mutable_config()))
        return {Writer(), cfg_err};
    req.mutable_config()->set_answers_echoes(true);
    if (!net_writer->send(req).ok()) net_writer->close_send();
    auto [res, res_exc] = net_writer->receive();
    auto writer = Writer(std::move(net_writer), cfg, std::move(codec));
    writer.opened_subject_key = res.subject_key();
    const bool sourced = cfg.time_of != 0;
    if (res_exc || (cfg.time_groups.empty() && !sourced))
        return {std::move(writer), res_exc};
    const auto groups = sourced ? 1 : cfg.time_groups.size();
    const auto clocks = static_cast<std::size_t>(res.clocks_size());
    if (clocks != groups) {
        auto err = writer.close(
            x::errors::Error(
                x::errors::VALIDATION,
                "the writer declares " +
                    (sourced ? "time_of" : std::to_string(groups) + " time groups") +
                    ", but the Core sent " + std::to_string(clocks) +
                    " clocks. A Core older than this client cannot take " +
                    (sourced ? "time_of" : "time groups")
            )
        );
        return {std::move(writer), err};
    }
    writer.group_clocks.assign(res.clocks().begin(), res.clocks().end());
    return {std::move(writer), x::errors::NIL};
}

struct Writer::Ack {
    std::mutex mu;
    std::condition_variable cv;
    /// @brief the command whose response exec waits for.
    std::optional<std::int32_t> command;
    std::optional<grpc::framer::WriterResponse> res;
    /// @brief true once wait() stops reading.
    bool done = false;
    /// @brief the responses that the Core still owes to a set_authority sent
    /// without ack. The Core answers every set_authority, so exec and wait() skip
    /// them.
    std::size_t unacked = 0;

    /// @brief reports whether res answers a set_authority sent without ack, and
    /// counts it read. Requires mu.
    bool skip(const grpc::framer::WriterResponse &res) {
        if (this->unacked == 0 ||
            res.command() != static_cast<std::int32_t>(WriterCommand::SetAuthority))
            return false;
        this->unacked--;
        return true;
    }
    /// @brief true once wait() reads an error response. The Core then refuses
    /// every later write without a response, so write returns the error.
    std::atomic<bool> failed = false;
};

Writer::Writer(): pending(std::make_unique<Ack>()) {}

Writer::~Writer() = default;

Writer::Writer(Writer &&) noexcept = default;

Writer &Writer::operator=(Writer &&) noexcept = default;

Writer::Writer(std::unique_ptr<WriterStream> s, WriterConfig cfg, Codec codec):
    pending(std::make_unique<Ack>()),
    cfg(std::move(cfg)),
    codec(std::move(codec)),
    stream(std::move(s)) {}

x::errors::Error WriterConfig::to_proto(grpc::framer::WriterConfig *f) const {
    auto [pb, pb_err] = this->subject.to_proto();
    if (pb_err) return pb_err;
    *f->mutable_control_subject() = pb;
    f->set_start(this->start.nanoseconds());
    f->mutable_authorities()->Add(this->authorities.begin(), this->authorities.end());
    f->mutable_keys()->Add(this->channels.begin(), this->channels.end());
    f->set_mode(this->mode);
    f->set_enable_auto_commit(this->enable_auto_commit);
    f->set_auto_index_persist_interval(this->auto_index_persist_interval.nanoseconds());
    f->set_err_on_unauthorized(this->err_on_unauthorized);
    f->set_arrival_timed(this->arrival_timed);
    f->set_time_of(this->time_of);
    for (const auto &group: this->time_groups)
        f->add_time_groups()->mutable_keys()->Add(group.begin(), group.end());
    auto &types = *f->mutable_data_types();
    for (const auto &[key, dt]: this->data_types)
        types[key] = dt.name();
    f->set_skips_late(static_cast<bool>(this->on_late));
    return x::errors::NIL;
}

x::errors::Error Writer::write(const x::telem::Frame &fr) {
    if (this->close_err) return this->close_err;
    if (this->pending->failed.load(std::memory_order_acquire))
        return this->close(x::errors::NIL);
    if (const auto err = this->init_request(fr)) return this->close(err);
    return this->exec(*this->cached_write_req, false).second;
}

std::pair<x::telem::Timestamp, x::errors::Error> Writer::commit() {
    const auto [res, err] = this->commit_result();
    return {res.end, err};
}

std::pair<CommitResult, x::errors::Error> Writer::commit_result() {
    if (this->close_err) return {CommitResult{}, this->close_err};
    grpc::framer::WriterRequest req;
    req.set_command(command(WriterCommand::Commit));
    const auto [res, err] = this->exec(req, true);
    if (err) return {CommitResult{}, err};
    return {CommitResult::from_proto(res), x::errors::NIL};
}

LateSamples LateSamples::from_proto(const grpc::framer::LateSamples &pb) {
    return LateSamples{
        .clock = pb.clock(),
        .keys = {pb.keys().begin(), pb.keys().end()},
        .samples = pb.samples(),
        .stamp = x::telem::Timestamp(pb.stamp()),
        .last = x::telem::Timestamp(pb.last()),
        .outcome = static_cast<LateOutcome>(pb.outcome()),
    };
}

void Writer::report_late(const grpc::framer::WriterResponse &res) const {
    if (!this->cfg.on_late) return;
    for (const auto &late: res.late())
        this->cfg.on_late(LateSamples::from_proto(late));
}

CommitResult CommitResult::from_proto(const grpc::framer::WriterResponse &res) {
    return CommitResult{
        .end = x::telem::Timestamp(res.end()),
        .authorized = !res.unauthorized(),
        .unsaved = res.unsaved(),
    };
}

x::errors::Error Writer::set_authority(const x::control::Authority &auth) {
    return this->set_authority({}, std::vector{auth});
}

x::errors::Error
Writer::set_authority(const channel::Key &key, const x::control::Authority &authority) {
    return this->set_authority(std::vector{key}, std::vector{authority});
}

x::errors::Error Writer::set_authority(
    const std::vector<channel::Key> &keys,
    const std::vector<x::control::Authority> &authorities,
    const bool ack
) {
    if (this->close_err) return this->close_err;
    if (auto err = validate_authorities(keys, authorities)) return err;
    const WriterConfig config{.channels = keys, .authorities = authorities};
    grpc::framer::WriterRequest req;
    req.set_command(command(WriterCommand::SetAuthority));
    if (const auto cfg_err = config.to_proto(req.mutable_config())) return cfg_err;
    return this->exec(req, ack).second;
}

x::errors::Error Writer::close() {
    return this->close(x::errors::NIL);
}

void Writer::cancel() const {
    this->stream->cancel();
}

x::errors::Error Writer::init_request(const x::telem::Frame &fr) {
    if (this->cached_write_req == nullptr)
        this->cached_write_req = std::make_unique<grpc::framer::WriterRequest>();
    this->cached_write_req->set_command(command(WriterCommand::Write));
    if (const auto err = this->codec.encode(fr, this->codec_data, this->group_clocks))
        return err;
    this->cached_write_req->set_buffer(
        this->codec_data.data(),
        this->codec_data.size()
    );
    set_ages(fr, *this->cached_write_req);
    return x::errors::NIL;
}

x::errors::Error Writer::close(const x::errors::Error &err) {
    if (this->close_err) return this->close_err.skip(WRITER_CLOSED);
    this->close_err = err;
    {
        std::lock_guard lock(*this->send_mu);
        this->send_closed = true;
        stream->close_send();
    }
    if (this->close_err) return this->close_err.skip(WRITER_CLOSED);
    std::lock_guard lock(*this->recv_mu);
    while (!this->end_err) {
        auto [res, recv_err] = stream->receive();
        // The send side is closed, so an echo cannot go out.
        if (!recv_err && res.echo_requested()) continue;
        if (recv_err)
            this->end_err = recv_err.matches(freighter::ERR_EOF) ? WRITER_CLOSED
                                                                 : recv_err;
        else
            this->end_err = x::errors::Error(res.error());
        this->report_late(res);
    }
    this->close_err = this->end_err;
    return this->close_err.skip(WRITER_CLOSED);
}

bool Writer::echo(const grpc::framer::WriterResponse &res) const {
    if (!res.echo_requested()) return false;
    grpc::framer::WriterRequest req;
    req.set_echo(true);
    std::lock_guard lock(*this->send_mu);
    if (this->send_closed) return true;
    req.set_sent(x::telem::uptime().nanoseconds());
    // A send fails only once the stream has ended, and the next read gives the cause.
    std::ignore = this->stream->send(req);
    return true;
}

void Writer::wait() {
    std::lock_guard lock(*this->recv_mu);
    grpc::framer::WriterResponse res;
    while (!this->end_err && this->stream->read(res)) {
        if (this->echo(res)) continue;
        this->report_late(res);
        this->end_err = x::errors::Error(res.error());
        if (this->end_err) {
            this->pending->failed.store(true, std::memory_order_release);
            break;
        }
        std::lock_guard ack_lock(this->pending->mu);
        if (this->pending->skip(res)) continue;
        if (this->pending->command == res.command()) {
            this->pending->res = res;
            this->pending->cv.notify_all();
        }
    }
    std::lock_guard ack_lock(this->pending->mu);
    this->pending->done = true;
    this->pending->cv.notify_all();
}

std::pair<grpc::framer::WriterResponse, x::errors::Error>
Writer::exec(grpc::framer::WriterRequest &req, const bool ack) {
    if (ack) {
        std::lock_guard ack_lock(this->pending->mu);
        this->pending->command = req.command();
        this->pending->res.reset();
    } else if (req.command() == command(WriterCommand::SetAuthority)) {
        std::lock_guard ack_lock(this->pending->mu);
        this->pending->unacked++;
    }
    x::defer::defer clear([this, ack] {
        if (!ack) return;
        std::lock_guard ack_lock(this->pending->mu);
        this->pending->command.reset();
    });
    const auto send_err = [this, &req] {
        std::lock_guard lock(*this->send_mu);
        return this->stream->send(req);
    }();
    if (send_err) {
        // A send fails once the stream has ended. The stream status holds the cause,
        // such as an unreachable Core. A stream that ended with no error keeps the
        // send error, so the caller still sees the write fail.
        if (const auto close_err = this->close(x::errors::NIL))
            return {grpc::framer::WriterResponse(), close_err};
        this->close_err = send_err;
        return {grpc::framer::WriterResponse(), send_err};
    }
    if (!ack) return {grpc::framer::WriterResponse(), x::errors::NIL};
    std::unique_lock read_lock(*this->recv_mu, std::try_to_lock);
    if (read_lock.owns_lock()) {
        // wait() can read the response and stop before this call takes the lock.
        std::lock_guard ack_lock(this->pending->mu);
        if (this->pending->done) read_lock.unlock();
    }
    if (!read_lock.owns_lock()) {
        // wait() reads the stream, so it hands over the response.
        std::unique_lock ack_lock(this->pending->mu);
        this->pending->cv.wait(ack_lock, [this] {
            return this->pending->res.has_value() || this->pending->done;
        });
        if (auto res = std::exchange(this->pending->res, std::nullopt))
            return {std::move(*res), x::errors::NIL};
        ack_lock.unlock();
        if (const auto err = this->close(x::errors::NIL)) return {{}, err};
        return {{}, WRITER_CLOSED};
    }
    while (true) {
        auto [res, res_err] = stream->receive();
        if (res_err) {
            read_lock.unlock();
            return {res, this->close(res_err)};
        }
        if (this->echo(res)) continue;
        this->report_late(res);
        if (auto err = x::errors::Error(res.error())) {
            read_lock.unlock();
            return {res, this->close(err)};
        }
        {
            std::lock_guard ack_lock(this->pending->mu);
            if (this->pending->skip(res)) continue;
        }
        if (res.command() == req.command()) return {res, x::errors::NIL};
    }
}
}
