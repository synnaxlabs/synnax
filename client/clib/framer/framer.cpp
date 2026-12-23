// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <exception>
#include <string>
#include <utility>
#include <vector>

#include "client/clib/framer/framer.h"
#include "client/clib/internal.h"
#include "x/cpp/uuid/uuid.h"

using namespace synnax::clib;

namespace {
synnax::framer::WriterMode mode_from_int(const int32_t m) {
    switch (m) {
        case SYNNAX_WRITER_MODE_PERSIST:
            return synnax::framer::PersistOnly;
        case SYNNAX_WRITER_MODE_STREAM:
            return synnax::framer::StreamOnly;
        default:
            return synnax::framer::PersistStream;
    }
}
}

struct SynnaxWriterOptions {
    synnax::framer::WriterConfig config;
};

struct SynnaxWriter {
    synnax::framer::Writer writer;

    explicit SynnaxWriter(synnax::framer::Writer &&w): writer(std::move(w)) {}
};

SynnaxWriterOptions *synnax_writer_options_new(void) {
    try {
        return new SynnaxWriterOptions();
    } catch (...) { return nullptr; }
}

void synnax_writer_options_free(SynnaxWriterOptions *options) {
    delete options;
}

int32_t synnax_writer_options_set_channels(
    SynnaxWriterOptions *options,
    const uint32_t *channels,
    const size_t channel_count,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxWriterOptions &o) {
        if (channels == nullptr && channel_count > 0)
            return validation_err(err, "null channels with a nonzero channel_count");
        if (channels == nullptr)
            o.config.channels.clear();
        else
            o.config.channels.assign(channels, channels + channel_count);
        return CODE_OK;
    });
}

int32_t synnax_writer_options_set_start(
    SynnaxWriterOptions *options,
    const int64_t start,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxWriterOptions &o) {
        o.config.start = x::telem::Timestamp(start);
        return CODE_OK;
    });
}

int32_t synnax_writer_options_set_authorities(
    SynnaxWriterOptions *options,
    const uint8_t *authorities,
    const size_t authority_count,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxWriterOptions &o) {
        if (authorities == nullptr && authority_count > 0)
            return validation_err(
                err,
                "null authorities with a nonzero authority_count"
            );
        if (authorities == nullptr)
            o.config.authorities.clear();
        else
            o.config.authorities.assign(authorities, authorities + authority_count);
        return CODE_OK;
    });
}

int32_t synnax_writer_options_set_subject_name(
    SynnaxWriterOptions *options,
    const char *subject_name,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxWriterOptions &o) {
        o.config.subject.name = str_or(subject_name, "");
        return CODE_OK;
    });
}

int32_t synnax_writer_options_set_subject_group(
    SynnaxWriterOptions *options,
    const uint32_t subject_group,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxWriterOptions &o) {
        o.config.subject.group = subject_group;
        return CODE_OK;
    });
}

int32_t synnax_writer_options_set_mode(
    SynnaxWriterOptions *options,
    const int32_t mode,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxWriterOptions &o) {
        if (mode < SYNNAX_WRITER_MODE_DEFAULT || mode > SYNNAX_WRITER_MODE_STREAM)
            return validation_err(err, "unknown writer mode " + std::to_string(mode));
        o.config.mode = mode_from_int(mode);
        return CODE_OK;
    });
}

int32_t synnax_writer_options_set_err_on_unauthorized(
    SynnaxWriterOptions *options,
    const int32_t err_on_unauthorized,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxWriterOptions &o) {
        o.config.err_on_unauthorized = err_on_unauthorized != 0;
        return CODE_OK;
    });
}

int32_t synnax_writer_options_set_auto_commit(
    SynnaxWriterOptions *options,
    const int32_t auto_commit,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxWriterOptions &o) {
        o.config.enable_auto_commit = auto_commit != 0;
        return CODE_OK;
    });
}

int32_t synnax_writer_options_set_auto_index_persist_interval(
    SynnaxWriterOptions *options,
    const int64_t auto_index_persist_interval,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxWriterOptions &o) {
        o.config.auto_index_persist_interval = x::telem::TimeSpan(
            auto_index_persist_interval
        );
        return CODE_OK;
    });
}

int32_t synnax_writer_options_set_time_groups(
    SynnaxWriterOptions *options,
    const uint32_t *channels,
    const uint32_t *group_sizes,
    const size_t group_count,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxWriterOptions &o) {
        if (group_sizes == nullptr && group_count > 0)
            return validation_err(err, "null group_sizes with a nonzero group_count");
        size_t total = 0;
        for (size_t i = 0; i < group_count; i++)
            total += group_sizes[i];
        if (channels == nullptr && total > 0)
            return validation_err(err, "null channels with groups that hold channels");
        std::vector<std::vector<synnax::channel::Key>> groups;
        groups.reserve(group_count);
        const auto *next = channels;
        for (size_t i = 0; i < group_count; i++) {
            groups.emplace_back(next, next + group_sizes[i]);
            next += group_sizes[i];
        }
        o.config.time_groups = std::move(groups);
        return CODE_OK;
    });
}

int32_t synnax_writer_options_set_time_of(
    SynnaxWriterOptions *options,
    const uint32_t time_of,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxWriterOptions &o) {
        o.config.time_of = time_of;
        return CODE_OK;
    });
}

int32_t synnax_writer_options_set_arrival_timed(
    SynnaxWriterOptions *options,
    const int32_t arrival_timed,
    SynnaxError *err
) {
    return set_option(options, err, [&](SynnaxWriterOptions &o) {
        o.config.arrival_timed = arrival_timed != 0;
        return CODE_OK;
    });
}

int32_t synnax_writer_open(
    const SynnaxClient *client,
    const SynnaxWriterOptions *options,
    SynnaxWriter **out_writer,
    SynnaxError *err
) {
    clear_err(err);
    if (client == nullptr || options == nullptr || out_writer == nullptr)
        return validation_err(err, "null client, options, or out_writer");
    try {
        synnax::framer::WriterConfig wc = options->config;
        wc.subject.key = x::uuid::create().to_string();
        auto [writer, w_err] = client->client.telem.open_writer(wc);
        if (!w_err.ok()) {
            set_err(err, CODE_ERROR, w_err.type(), w_err.data());
            return CODE_ERROR;
        }
        *out_writer = new SynnaxWriter(std::move(writer));
        return CODE_OK;
    } catch (const std::exception &e) {
        set_err(err, CODE_INTERNAL, "sy.internal", e.what());
        return CODE_INTERNAL;
    } catch (...) {
        set_err(err, CODE_INTERNAL, "sy.internal", "unknown exception");
        return CODE_INTERNAL;
    }
}

int32_t synnax_writer_write(
    SynnaxWriter *writer,
    const uint32_t group,
    const int64_t *timestamps,
    const uint32_t *channels,
    const size_t channel_count,
    const void *data,
    const size_t data_size,
    const size_t sample_count,
    const char *data_type,
    SynnaxError *err
) {
    clear_err(err);
    if (writer == nullptr || channels == nullptr || data == nullptr)
        return validation_err(err, "null writer, channels, or data");
    try {
        const std::string dt_name = str_or(data_type, "");
        const x::telem::DataType dt{dt_name};
        if (dt.density() == 0)
            return validation_err(err, "unknown data type \"" + dt_name + "\"");
        if (data_size != channel_count * sample_count * dt.density())
            return validation_err(
                err,
                "data buffer size " + std::to_string(data_size) +
                    " does not match expected " +
                    std::to_string(channel_count * sample_count * dt.density()) +
                    " (channel_count * sample_count * density)"
            );
        x::telem::Frame frame(channel_count);
        if (timestamps != nullptr)
            frame.emplace_time(
                group,
                x::telem::Series(timestamps, sample_count, x::telem::TIMESTAMP_T)
            );
        const auto *bytes = static_cast<const uint8_t *>(data);
        for (size_t i = 0; i < channel_count; i++)
            frame.emplace(
                channels[i],
                x::telem::Series(
                    bytes + i * sample_count * dt.density(),
                    sample_count,
                    dt
                )
            );
        const auto w_err = writer->writer.write(frame);
        if (!w_err.ok()) {
            set_err(err, CODE_ERROR, w_err.type(), w_err.data());
            return CODE_ERROR;
        }
        return CODE_OK;
    } catch (const std::exception &e) {
        set_err(err, CODE_INTERNAL, "sy.internal", e.what());
        return CODE_INTERNAL;
    } catch (...) {
        set_err(err, CODE_INTERNAL, "sy.internal", "unknown exception");
        return CODE_INTERNAL;
    }
}

int32_t synnax_writer_write_strings(
    SynnaxWriter *writer,
    const uint32_t group,
    const int64_t *timestamps,
    const uint32_t *channels,
    const size_t channel_count,
    const void *data,
    const size_t data_size,
    const size_t sample_count,
    SynnaxError *err
) {
    clear_err(err);
    if (writer == nullptr || channels == nullptr || data == nullptr)
        return validation_err(err, "null writer, channels, or data");
    try {
        x::telem::Frame frame(channel_count);
        if (timestamps != nullptr)
            frame.emplace_time(
                group,
                x::telem::Series(timestamps, sample_count, x::telem::TIMESTAMP_T)
            );
        // data is channel_count*sample_count records, channel-major (channel 0's
        // samples, then channel 1's). Each record is a uint32-LE byte length then that
        // many raw bytes; every read is bounds-checked against data_size to prevent
        // over-reads.
        const auto *bytes = static_cast<const uint8_t *>(data);
        size_t offset = 0;
        std::vector<std::string> all;
        all.reserve(channel_count * sample_count);
        for (size_t i = 0; i < channel_count * sample_count; i++) {
            if (offset + 4 > data_size)
                return validation_err(err, "string buffer too small for length prefix");
            const uint32_t len = static_cast<uint32_t>(bytes[offset]) |
                                 static_cast<uint32_t>(bytes[offset + 1]) << 8 |
                                 static_cast<uint32_t>(bytes[offset + 2]) << 16 |
                                 static_cast<uint32_t>(bytes[offset + 3]) << 24;
            offset += 4;
            if (offset + len > data_size)
                return validation_err(err, "string buffer too small for payload");
            all.emplace_back(reinterpret_cast<const char *>(bytes + offset), len);
            offset += len;
        }
        if (offset != data_size)
            return validation_err(
                err,
                "string buffer has trailing bytes after the declared samples"
            );
        for (size_t i = 0; i < channel_count; i++)
            frame.emplace(
                channels[i],
                x::telem::Series(
                    std::vector<std::string>(
                        all.begin() + i * sample_count,
                        all.begin() + (i + 1) * sample_count
                    ),
                    x::telem::STRING_T
                )
            );
        const auto w_err = writer->writer.write(frame);
        if (!w_err.ok()) {
            set_err(err, CODE_ERROR, w_err.type(), w_err.data());
            return CODE_ERROR;
        }
        return CODE_OK;
    } catch (const std::exception &e) {
        set_err(err, CODE_INTERNAL, "sy.internal", e.what());
        return CODE_INTERNAL;
    } catch (...) {
        set_err(err, CODE_INTERNAL, "sy.internal", "unknown exception");
        return CODE_INTERNAL;
    }
}

int32_t
synnax_writer_commit(SynnaxWriter *writer, int64_t *out_end_ts, SynnaxError *err) {
    clear_err(err);
    if (writer == nullptr) return validation_err(err, "null writer");
    try {
        auto [ts, c_err] = writer->writer.commit();
        if (!c_err.ok()) {
            set_err(err, CODE_ERROR, c_err.type(), c_err.data());
            return CODE_ERROR;
        }
        if (out_end_ts != nullptr) *out_end_ts = ts.nanoseconds();
        return CODE_OK;
    } catch (const std::exception &e) {
        set_err(err, CODE_INTERNAL, "sy.internal", e.what());
        return CODE_INTERNAL;
    } catch (...) {
        set_err(err, CODE_INTERNAL, "sy.internal", "unknown exception");
        return CODE_INTERNAL;
    }
}

int32_t synnax_writer_close(SynnaxWriter *writer, SynnaxError *err) {
    clear_err(err);
    if (writer == nullptr) return CODE_OK;
    try {
        const auto c_err = writer->writer.close();
        delete writer;
        if (!c_err.ok()) {
            set_err(err, CODE_ERROR, c_err.type(), c_err.data());
            return CODE_ERROR;
        }
        return CODE_OK;
    } catch (const std::exception &e) {
        delete writer;
        set_err(err, CODE_INTERNAL, "sy.internal", e.what());
        return CODE_INTERNAL;
    } catch (...) {
        delete writer;
        set_err(err, CODE_INTERNAL, "sy.internal", "unknown exception");
        return CODE_INTERNAL;
    }
}
