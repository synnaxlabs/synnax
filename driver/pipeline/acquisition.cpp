// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <utility>

#include "absl/log/log.h"

#include "client/cpp/synnax.h"
#include "x/cpp/defer/defer.h"

#include "driver/errors/errors.h"
#include "driver/pipeline/acquisition.h"

namespace driver::pipeline {
SynnaxWriter::SynnaxWriter(
    synnax::framer::Writer internal,
    synnax::control::Client control
):
    internal(std::move(internal)), control(std::move(control)) {}

x::errors::Error SynnaxWriter::write(const x::telem::Frame &fr) {
    return this->internal.write(fr);
}

x::errors::Error SynnaxWriter::set_authority(const Authorities &authorities) {
    return this->internal
        .set_authority(authorities.keys, authorities.authorities, false);
}

std::pair<std::vector<x::control::State<synnax::channel::Key>>, x::errors::Error>
SynnaxWriter::confirm_authority(const Authorities &authorities) {
    if (auto err = this->internal
                       .set_authority(authorities.keys, authorities.authorities, true))
        return {{}, err};
    auto [holders, err] = this->control.retrieve(authorities.keys, this->canceler);
    // The stream still works, so the writer goes on, and the holders stay unknown.
    if (err) LOG(WARNING) << "failed to read who holds control: " << err;
    return {std::move(holders), x::errors::NIL};
}

x::errors::Error SynnaxWriter::commit() {
    const auto [res, err] = this->internal.commit_result();
    this->last_unsaved = !err && res.unsaved;
    if (err) return err;
    if (!res.authorized)
        return x::errors::Error(
            x::errors::UNAUTHORIZED,
            "the writer lacked control of a channel at the commit"
        );
    return x::errors::NIL;
}

x::errors::Error SynnaxWriter::start_commit(std::function<void()> on_commit) {
    return this->internal.start_commit([on_commit = std::move(on_commit)](
                                           const synnax::framer::CommitResult &
                                       ) { on_commit(); });
}

x::errors::Error SynnaxWriter::close() {
    return this->internal.close();
}

void SynnaxWriter::cancel() {
    this->canceler->cancel();
    this->internal.cancel();
}

bool SynnaxWriter::wait() {
    this->internal.wait();
    return true;
}

SynnaxWriterFactory::SynnaxWriterFactory(std::shared_ptr<synnax::Synnax> client):
    client(std::move(client)) {}

std::pair<std::unique_ptr<pipeline::Writer>, x::errors::Error>
SynnaxWriterFactory::open_writer(
    const synnax::framer::WriterConfig &config,
    const std::shared_ptr<freighter::Canceler> &canceler
) {
    auto [sw, err] = client->telem.open_writer(config, canceler);
    if (err) return {nullptr, err};
    return {
        std::make_unique<SynnaxWriter>(std::move(sw), this->client->control),
        x::errors::NIL
    };
}

Acquisition::Acquisition(
    std::shared_ptr<synnax::Synnax> client,
    synnax::framer::WriterConfig writer_config,
    std::shared_ptr<Source> source,
    const x::breaker::Config &breaker_config,
    std::string thread_name,
    bool err_on_unauthorized,
    x::telem::TimeSpan subject_wait
):
    Acquisition(
        std::make_shared<SynnaxWriterFactory>(std::move(client)),
        std::move(writer_config),
        std::move(source),
        breaker_config,
        std::move(thread_name),
        err_on_unauthorized,
        subject_wait
    ) {}

Acquisition::Acquisition(
    std::shared_ptr<WriterFactory> factory,
    synnax::framer::WriterConfig writer_config,
    std::shared_ptr<Source> source,
    const x::breaker::Config &breaker_config,
    std::string thread_name,
    bool err_on_unauthorized,
    x::telem::TimeSpan subject_wait
):
    Base(breaker_config, std::move(thread_name)),
    factory(std::move(factory)),
    source(std::move(source)),
    writer_config(std::move(writer_config)),
    err_on_unauthorized(err_on_unauthorized),
    subject_wait(subject_wait) {}

void Authorities::apply(synnax::framer::WriterConfig &config) const {
    if (this->keys.empty()) {
        config.authorities = this->authorities;
        return;
    }
    if (config.authorities.size() != config.channels.size()) {
        const auto all = config.authorities.empty() ? x::control::AUTHORITY_ABSOLUTE
                                                    : config.authorities[0];
        config.authorities.assign(config.channels.size(), all);
    }
    for (size_t i = 0; i < this->keys.size(); i++) {
        const auto it = std::ranges::find(config.channels, this->keys[i]);
        if (it == config.channels.end()) continue;
        const auto at = it - config.channels.begin();
        const auto j = this->authorities.size() == 1 ? 0 : i;
        config.authorities[at] = this->authorities[j];
    }
}

void Acquisition::run() {
    Run run{.config = this->writer_config};
    run.config.err_on_unauthorized = this->err_on_unauthorized;
    while (this->run_once(run)) {}
}

void Acquisition::stopped_with_err(const x::errors::Error &err) {
    this->source->stopped_with_err(err);
}

bool Acquisition::wait_to_reopen(Run &run, const x::errors::Error &err) {
    if (run.refusals.record(err)) this->breaker.reset_unlimited();
    if (!err.matches(x::errors::SUBJECT_TAKEN)) return this->wait_for_core(err);
    return run.refusals.within(this->subject_wait) && this->breaker.wait_unlimited(err);
}

void Acquisition::waiting(const x::errors::Error &err) {
    this->source->waiting_for_core(err);
}

bool Acquisition::run_once(Run &run) {
    auto &fr = run.fr;
    auto &authorities = run.authorities;
    auto [writer, writer_err] = this->factory->open_writer(
        run.config,
        this->start_open()
    );
    const bool cancelled = this->end_open();
    if (cancelled && writer_err.matches(x::errors::CANCELLED)) return false;
    if (writer_err) {
        if (this->wait_to_reopen(run, writer_err)) return true;
        LOG(ERROR) << "[acquisition] failed to open writer: " << writer_err.message();
        this->source->stopped_with_err(writer_err);
        this->breaker.stop();
        return false;
    }
    run.refusals.record(x::errors::NIL);
    this->breaker.reset_unlimited();
    this->source->writer_opened();
    this->set_writer(writer.get());
    // An exception frees the writer, so interrupt must not reach it after that. A
    // normal end clears it earlier, before the close.
    x::defer::defer forget([this] { this->set_writer(nullptr); });
    x::errors::Error source_err;
    // A running breaker means the pipeline user has not called stop.
    while (this->breaker.running()) {
        if (fr.empty() && authorities.empty()) {
            if (auto err = this->source->read(this->breaker, fr, authorities)) {
                if (!err.matches(errors::NOMINAL_SHUTDOWN_ERROR))
                    LOG(ERROR)
                        << "[acquisition] failed to read source: " << err.message();
                const bool temporary = err.matches(errors::TEMPORARY_HARDWARE_ERROR);
                if (!temporary || (fr.empty() && authorities.empty())) {
                    fr.clear();
                    authorities = Authorities{};
                    if (temporary && this->breaker.wait(err.message())) continue;
                    source_err = err;
                    break;
                }
                run.read_err = err;
            } else if (fr.empty() && authorities.empty()) {
                this->breaker.reset();
                continue;
            }
            if (auto err = authorities.validate()) {
                LOG(ERROR) << "[acquisition] invalid authorities: " << err.message();
                authorities = Authorities{};
                source_err = err;
                break;
            }
        }
        // Apply authority changes before writing the frame so the frame
        // is sent at the correct authority level.
        if (!authorities.empty()) {
            if (auto err = writer->set_authority(authorities)) {
                LOG(ERROR) << "[acquisition] failed to set authority: "
                           << err.message();
                break;
            }
            authorities.apply(run.config);
            authorities = Authorities{};
        }
        if (!fr.empty()) {
            if (auto err = run.rewrite ? writer->rewrite(fr)
                                       : writer->write_and_swap(fr)) {
                LOG(ERROR) << "[acquisition] failed to write frame" << err;
                run.rewrite = true;
                break;
            }
            fr = this->source->reuse(std::move(fr));
            run.rewrite = false;
        }
        if (run.read_err) {
            const auto err = std::exchange(run.read_err, x::errors::NIL);
            if (this->breaker.wait(err.message())) continue;
            source_err = err;
            break;
        }
        this->breaker.reset();
    }
    this->set_writer(nullptr);
    writer_err = writer->close();
    // A stop that came as the writer opened cancels the writer as well.
    if (cancelled && writer_err.matches(x::errors::CANCELLED))
        writer_err = x::errors::NIL;
    const bool source_failed = source_err &&
                               !source_err.matches(errors::NOMINAL_SHUTDOWN_ERROR);
    if (!source_failed && this->wait_for_core(writer_err)) return true;
    if (source_failed)
        this->source->stopped_with_err(source_err);
    else if (writer_err)
        this->source->stopped_with_err(writer_err);
    this->breaker.stop();
    VLOG(1) << "[acquisition] acquisition thread stopped";
    return false;
}
}
