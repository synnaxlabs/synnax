// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <utility>

#include "driver/ni/hardware/hardware.h"

namespace driver::ni::hardware::mock {

Base::Base(
    const std::vector<x::errors::Error> &start_errors,
    const std::vector<x::errors::Error> &stop_errors
):
    start_errors(start_errors),
    stop_errors(stop_errors),
    start_call_count(0),
    stop_call_count(0) {}

x::errors::Error Base::start() {
    auto err = start_errors[std::min(start_call_count, start_errors.size() - 1)];
    start_call_count++;
    return err;
}

x::errors::Error Base::stop() {
    auto err = stop_errors[std::min(stop_call_count, stop_errors.size() - 1)];
    stop_call_count++;
    return err;
}

x::errors::Error Base::abort() {
    {
        std::lock_guard lock(this->mu);
        this->abort_call_count++;
    }
    this->cv.notify_all();
    return x::errors::NIL;
}

void Base::wait_for_abort(const std::chrono::nanoseconds timeout) {
    std::unique_lock lock(this->mu);
    this->blocked = true;
    this->cv.notify_all();
    this->cv.wait_for(lock, timeout, [this] { return this->abort_call_count > 0; });
}

bool Base::wait_until_blocked(const std::chrono::nanoseconds timeout) {
    std::unique_lock lock(this->mu);
    return this->cv.wait_for(lock, timeout, [this] { return this->blocked; });
}

template<typename T>
Reader<T>::Reader(
    const std::vector<x::errors::Error> &start_errors,
    const std::vector<x::errors::Error> &stop_errors,
    std::vector<ReadResponse> read_responses
):
    Base(start_errors, stop_errors),
    read_responses(std::move(read_responses)),
    read_call_count(0) {}

template<typename T>
ReadResult Reader<T>::read(size_t samples_per_channel, std::vector<T> &data) {
    const auto
        &resp = read_responses[std::min(read_call_count, read_responses.size() - 1)];
    read_call_count++;
    if (resp.waits_for_abort) this->wait_for_abort(std::chrono::seconds(5));
    if (!resp.data.empty()) std::copy(resp.data.begin(), resp.data.end(), data.begin());
    ReadResult res;
    res.error = resp.error;
    res.skew = resp.skew;
    return res;
}

template<typename T>
Writer<T>::Writer(
    std::shared_ptr<std::vector<std::vector<T>>> written_data,
    const std::vector<x::errors::Error> &start_errors,
    const std::vector<x::errors::Error> &stop_errors,
    std::vector<x::errors::Error> write_responses
):
    Base(start_errors, stop_errors),
    write_responses(std::move(write_responses)),
    write_call_count(0),
    written_data(std::move(std::move(written_data))) {}

template<typename T>
x::errors::Error Writer<T>::write(const std::vector<T> &data) {
    written_data->push_back(data);
    const auto n = this->write_call_count++;
    return write_responses[std::min(n, write_responses.size() - 1)];
}

template<typename T>
std::pair<bool, x::errors::Error> Writer<T>::wait(x::telem::TimeSpan) {
    const auto &resp = this->wait_responses[std::min(
        this->wait_call_count.load(),
        this->wait_responses.size() - 1
    )];
    if (resp.blocks) {
        std::unique_lock lock(this->tick_mu);
        this->waiting = true;
        this->tick_cv.notify_all();
        this->tick_cv.wait_for(lock, std::chrono::seconds(5), [this] {
            return this->ticks > 0;
        });
        if (this->ticks > 0) this->ticks--;
        this->waiting = false;
    }
    this->wait_call_count++;
    return {resp.late, resp.error};
}

template<typename T>
void Writer<T>::tick() {
    {
        std::lock_guard lock(this->tick_mu);
        this->ticks++;
    }
    this->tick_cv.notify_all();
}

template<typename T>
bool Writer<T>::wait_until_waiting(const std::chrono::nanoseconds timeout) {
    std::unique_lock lock(this->tick_mu);
    return this->tick_cv.wait_for(lock, timeout, [this] { return this->waiting; });
}

template class Reader<uint8_t>;
template class Reader<double>;
template class Writer<uint8_t>;
template class Writer<double>;

}
