// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <deque>
#include <chrono>
#include <sstream>
#include <string>
#include <vector>

#include "absl/log/log.h"

#include "driver/ni/hardware/hardware.h"


namespace {
// Debug probe: records every write and wait of a clocked task, and logs the 8 calls
// before and after each late or failed call in one line, after the window closes.
using probe_clock = std::chrono::steady_clock;
struct ProbeEntry {
    const char *kind;
    int late;
    std::string code;
    long long since_us;
    long long dur_us;
};
probe_clock::time_point probe_last_return = probe_clock::now();
std::vector<ProbeEntry> probe_ring(16);
std::size_t probe_ring_pos = 0;
std::vector<ProbeEntry> probe_collected;
int probe_remaining = 0;
long long probe_events = 0;

long long probe_us(probe_clock::time_point a, probe_clock::time_point b) {
    return std::chrono::duration_cast<std::chrono::microseconds>(b - a).count();
}

void probe_record(
    const char *kind,
    int late,
    const x::errors::Error &err,
    probe_clock::time_point t0,
    probe_clock::time_point t1
) {
    ProbeEntry e{
        kind,
        late,
        err ? err.type() : std::string("nil"),
        probe_us(probe_last_return, t0),
        probe_us(t0, t1)
    };
    const bool odd = late != 0 || err;
    if (odd) {
        probe_events++;
        if (probe_remaining == 0) {
            probe_collected.clear();
            for (std::size_t i = 0; i < probe_ring.size(); i++) {
                const auto &r = probe_ring[(probe_ring_pos + i) % probe_ring.size()];
                if (r.kind != nullptr) probe_collected.push_back(r);
            }
        }
        probe_remaining = std::max(probe_remaining, 8);
    }
    if (probe_remaining > 0) {
        probe_collected.push_back(e);
        if (!odd && --probe_remaining == 0) {
            std::ostringstream os;
            os << "[probe] event " << probe_events << ":";
            for (const auto &c: probe_collected)
                os << " | " << c.kind << " late=" << c.late << " code=" << c.code
                   << " since=" << c.since_us << "us dur=" << c.dur_us << "us";
            LOG(INFO) << os.str();
        }
    }
    probe_ring[probe_ring_pos] = std::move(e);
    probe_ring_pos = (probe_ring_pos + 1) % probe_ring.size();
}
}

namespace driver::ni::hardware::daqmx {
void probe_mark(const std::string &label) {
    static std::deque<std::string> labels;
    labels.push_back(label);
    const auto now = probe_clock::now();
    probe_record(labels.back().c_str(), 1, x::errors::NIL, now, now);
}

void probe_flush(const std::string &why) {
    std::ostringstream os;
    os << "[probe] flush " << why << ":";
    for (std::size_t i = 0; i < probe_ring.size(); i++) {
        const auto &c = probe_ring[(probe_ring_pos + i) % probe_ring.size()];
        if (c.kind == nullptr) continue;
        os << " | " << c.kind << " late=" << c.late << " code=" << c.code
           << " since=" << c.since_us << "us dur=" << c.dur_us << "us";
    }
    LOG(INFO) << os.str();
}

long long probe_since_wait_us() {
    return probe_us(probe_last_return, probe_clock::now());
}

Base::Base(TaskHandle task_handle, std::shared_ptr<ni::daqmx::SugaredAPI> dmx):
    task_handle(task_handle), dmx(std::move(dmx)) {}

Base::~Base() {
    if (const auto err = this->dmx->ClearTask(this->task_handle))
        LOG(ERROR) << "[ni] unexpected failure to clear NI-DAQmx task: " << err;
}

x::errors::Error Base::start() {
    if (this->running.exchange(true)) return x::errors::NIL;
    probe_collected.clear();
    probe_remaining = 24;
    probe_last_return = probe_clock::now();
    return this->dmx->StartTask(this->task_handle);
}

x::errors::Error Base::stop() {
    if (!this->running.exchange(false)) return x::errors::NIL;
    return this->dmx->StopTask(this->task_handle);
}

x::errors::Error Base::abort() {
    return this->dmx->TaskControl(this->task_handle, DAQmx_Val_Task_Abort);
}

std::pair<bool, x::errors::Error>
Base::wait_for_clock(const x::telem::TimeSpan timeout) {
    bool32 late = 0;
    const auto t0 = probe_clock::now();
    const auto err = this->dmx->WaitForNextSampleClock(
        this->task_handle,
        timeout.seconds(),
        &late
    );
    auto t1 = probe_clock::now();
    probe_record("wait", late, err, t0, t1);
    probe_last_return = t1;
    static const bool probe_wait_again = std::getenv("SY_PROBE_WAIT_AGAIN") != nullptr;
    auto again_err = err;
    for (int i = 0; probe_wait_again && i < 3 &&
                    again_err.matches(ni::daqmx::MULTIPLE_WRITES_PER_CLOCK);
         i++) {
        bool32 again_late = 0;
        const auto a0 = probe_clock::now();
        again_err = this->dmx->WaitForNextSampleClock(
            this->task_handle,
            timeout.seconds(),
            &again_late
        );
        t1 = probe_clock::now();
        probe_record("wait_again", again_late, again_err, a0, t1);
        probe_last_return = t1;
    }
    if (probe_wait_again && err.matches(ni::daqmx::MULTIPLE_WRITES_PER_CLOCK) &&
        again_err && !again_err.matches(ni::daqmx::MULTIPLE_WRITES_PER_CLOCK) &&
        !again_err.matches(ni::daqmx::MISSED_SAMPLE_CLOCK) &&
        !again_err.matches(ni::daqmx::MISSED_SAMPLE_CLOCKS) &&
        !again_err.matches(ni::daqmx::WRITE_LATE))
        return {true, again_err};
    // A write that came after its tick also fails the wait that follows it. After a
    // chain of late writes, DAQmx can count two writes in one tick: the task keeps
    // running and applies the newest value.
    if (err.matches(ni::daqmx::MISSED_SAMPLE_CLOCK) ||
        err.matches(ni::daqmx::MISSED_SAMPLE_CLOCKS) ||
        err.matches(ni::daqmx::WRITE_LATE) ||
        err.matches(ni::daqmx::MULTIPLE_WRITES_PER_CLOCK))
        return {true, x::errors::NIL};
    return {late != 0, err};
}

DigitalWriter::DigitalWriter(
    const std::shared_ptr<ni::daqmx::SugaredAPI> &dmx,
    TaskHandle task_handle
):
    Base(task_handle, dmx) {}

x::errors::Error DigitalWriter::write(const std::vector<uint8_t> &data) {
    return this->dmx->WriteDigitalLines(
        this->task_handle,
        1,
        1,
        10.0,
        DAQmx_Val_GroupByChannel,
        data.data(),
        nullptr,
        nullptr
    );
}

AnalogWriter::AnalogWriter(
    const std::shared_ptr<ni::daqmx::SugaredAPI> &dmx,
    TaskHandle task_handle
):
    Base(task_handle, dmx) {}

x::errors::Error AnalogWriter::write(const std::vector<double> &data) {
    const auto t0 = probe_clock::now();
    auto err = this->dmx->WriteAnalogF64(
        this->task_handle,
        1,
        1,
        10.0,
        DAQmx_Val_GroupByChannel,
        data.data(),
        nullptr,
        nullptr
    );
    probe_record("write", 0, err, t0, probe_clock::now());
    return err;
}

DigitalReader::DigitalReader(
    const std::shared_ptr<ni::daqmx::SugaredAPI> &dmx,
    TaskHandle task_handle
):
    Base(task_handle, dmx) {}

ReadResult DigitalReader::read(
    const size_t samples_per_channel,
    std::vector<unsigned char> &data
) {
    ReadResult res;
    int32 samples_read = 0;
    res.error = this->dmx->ReadDigitalLines(
        this->task_handle,
        static_cast<int32>(samples_per_channel),
        DAQmx_Val_WaitInfinitely,
        DAQmx_Val_GroupByChannel,
        data.data(),
        data.size(),
        &samples_read,
        nullptr,
        nullptr
    );
    return res;
}

AnalogReader::AnalogReader(
    const std::shared_ptr<ni::daqmx::SugaredAPI> &dmx,
    TaskHandle task_handle
):
    SkewTrackingReader<double>(dmx, task_handle) {}

ReadResult
AnalogReader::read(const size_t samples_per_channel, std::vector<double> &data) {
    ReadResult res;
    int32 samples_read = 0;
    if (res.error = this->dmx->ReadAnalogF64(
            this->task_handle,
            static_cast<int32>(samples_per_channel),
            DAQmx_Val_WaitInfinitely,
            DAQmx_Val_GroupByChannel,
            data.data(),
            data.size(),
            &samples_read,
            nullptr
        );
        res.error)
        return res;
    res.skew = this->update_skew(samples_read);
    return res;
}

template<typename T>
x::errors::Error SkewTrackingReader<T>::start() {
    this->total_samples_acquired = 0;
    this->total_samples_requested = 0;
    if (const auto err = this->dmx->SetReadOverWrite(
            this->task_handle,
            DAQmx_Val_OverwriteUnreadSamps
        ))
        return err;
    return Base::start();
}

template<typename T>
int64 SkewTrackingReader<T>::update_skew(const size_t &n_requested) {
    uInt64 next_total_samples_acquired = 0;
    if (const auto err = this->dmx->GetReadTotalSampPerChanAcquired(
            this->task_handle,
            &next_total_samples_acquired
        )) {
        LOG(WARNING) << "[ni] failed to get total samples acquired: " << err;
        this->total_samples_requested += n_requested;
        return 0;
    }
    if (next_total_samples_acquired < this->total_samples_acquired) {
        LOG(WARNING) << "[ni] hardware reader detected recovery from failure.";
        this->total_samples_requested = 0;
    }
    this->total_samples_acquired = next_total_samples_acquired;
    this->total_samples_requested += n_requested;
    return static_cast<int64>(this->total_samples_acquired) -
           static_cast<int64>(this->total_samples_requested);
}

// Explicit template instantiation
template struct SkewTrackingReader<double>;

CounterReader::CounterReader(
    const std::shared_ptr<ni::daqmx::SugaredAPI> &dmx,
    TaskHandle task_handle
):
    SkewTrackingReader<double>(dmx, task_handle) {}

ReadResult
CounterReader::read(const size_t samples_per_channel, std::vector<double> &data) {
    ReadResult res;
    int32 samples_read = 0;
    if (res.error = this->dmx->ReadCounterF64(
            this->task_handle,
            static_cast<int32>(samples_per_channel),
            DAQmx_Val_WaitInfinitely,
            data.data(),
            data.size(),
            &samples_read,
            nullptr
        );
        res.error)
        return res;
    res.skew = this->update_skew(samples_read);
    return res;
}

}
