// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#include <algorithm>
#include <random>
#include <span>
#include <string_view>
#include <system_error>
#include <tuple>
#include <utility>

#include "absl/crc/crc32c.h"

#include "x/cpp/binary/binary.h"
#include "x/cpp/fs/file.h"

#include "driver/journal/journal.h"

namespace driver::journal {
namespace {
constexpr std::uint8_t OFFSET_TYPE = 1;
/// @brief the byte size of the sequence number, segment, and position of a slot.
constexpr std::uint32_t OFFSET_SIZE = 24;

template<std::integral T>
void put(std::string &buf, const T value) {
    const auto bytes = x::binary::to_little_endian(value);
    buf.append(reinterpret_cast<const char *>(bytes.data()), bytes.size());
}

template<std::integral T>
T get(const char *data) {
    return x::binary::from_little_endian<T>(std::span<const std::uint8_t, sizeof(T)>(
        reinterpret_cast<const std::uint8_t *>(data),
        sizeof(T)
    ));
}

/// @brief the byte position of the flags in the header.
constexpr std::size_t FLAGS_OFFSET = 10;
/// @brief the byte position of the salt in the header.
constexpr std::size_t SALT_OFFSET = 12;
/// @brief the byte position of the sync_bytes in the header.
constexpr std::size_t SYNC_BYTES_OFFSET = 16;
/// @brief the byte position of the max_payload in the header.
constexpr std::size_t MAX_PAYLOAD_OFFSET = 24;
/// @brief the byte size of the header before its checksum.
constexpr std::size_t HEADER_SUM_OFFSET = HEADER_SIZE - sizeof(std::uint32_t);

std::uint32_t checksum(
    const std::uint32_t salt,
    const char *len,
    const std::uint8_t type,
    const std::string_view payload
) {
    auto crc = absl::ExtendCrc32c(absl::crc32c_t{salt}, {len, sizeof(std::uint32_t)});
    crc = absl::ExtendCrc32c(crc, {reinterpret_cast<const char *>(&type), 1});
    return static_cast<std::uint32_t>(absl::ExtendCrc32c(crc, payload));
}

std::string encode_header(const Magic &magic, const Header &header) {
    std::string buf(magic.data(), magic.size());
    put(buf, header.version);
    put(buf, header.flags);
    put(buf, header.salt);
    put(buf, header.sync_bytes);
    put(buf, header.max_payload);
    put(buf, static_cast<std::uint32_t>(absl::ComputeCrc32c(buf)));
    return buf;
}

void encode_record(std::string &buf, const std::uint32_t salt, const Record &record) {
    const auto start = buf.size();
    put(buf, static_cast<std::uint32_t>(record.payload.size()));
    put(buf, checksum(salt, buf.data() + start, record.type, record.payload));
    buf.push_back(static_cast<char>(record.type));
    buf.append(record.payload);
}

/// @brief the byte size of the buffer a reader reads small records through.
constexpr std::size_t READ_BUFFER_SIZE = std::size_t{64} * 1024;

constexpr auto FILE_MODE = std::filesystem::perms::owner_read |
                           std::filesystem::perms::owner_write |
                           std::filesystem::perms::group_read |
                           std::filesystem::perms::others_read;

bool zeros(const std::span<const char> data) {
    return std::ranges::all_of(data, [](const char c) { return c == 0; });
}

x::errors::Error fs_error(const std::string &msg, const std::error_code &ec) {
    return x::errors::Error(BASE_ERROR, msg + ": " + ec.message());
}

x::errors::Error validate(const Magic &magic) {
    if (zeros(magic)) return x::errors::Error(BASE_ERROR, "magic is all zeros");
    return x::errors::NIL;
}

std::pair<Header, x::errors::Error> decode_header(
    const std::array<char, HEADER_SIZE> &buf,
    const Magic &magic,
    const std::uint16_t flags,
    const std::string &path
) {
    if (!std::equal(magic.begin(), magic.end(), buf.begin()))
        return {{}, x::errors::Error(UNKNOWN_MAGIC, path)};
    Header header;
    // A newer version can lay out the rest of the start in another way.
    header.version = get<std::uint16_t>(buf.data() + magic.size());
    if (header.version > VERSION)
        return {
            {},
            x::errors::Error(
                UNKNOWN_VERSION,
                "the file " + path + " has version " + std::to_string(header.version)
            )
        };
    if (static_cast<std::uint32_t>(
            absl::ComputeCrc32c({buf.data(), HEADER_SUM_OFFSET})
        ) != get<std::uint32_t>(buf.data() + HEADER_SUM_OFFSET))
        return {
            {},
            x::errors::Error(CORRUPT, "the file " + path + " has a damaged start")
        };
    header.flags = get<std::uint16_t>(buf.data() + FLAGS_OFFSET);
    header.salt = get<std::uint32_t>(buf.data() + SALT_OFFSET);
    header.sync_bytes = get<std::uint64_t>(buf.data() + SYNC_BYTES_OFFSET);
    header.max_payload = get<std::uint32_t>(buf.data() + MAX_PAYLOAD_OFFSET);
    if (header.version == 0)
        return {{}, x::errors::Error(CORRUPT, "the file " + path + " has version 0")};
    if (const auto unknown = header.flags & REQUIRED_FLAGS & ~flags; unknown != 0)
        return {
            {},
            x::errors::Error(
                UNKNOWN_FLAG,
                "the file " + path + " has flags " + std::to_string(unknown) +
                    " that a newer Driver writes. Update the Driver to read it."
            )
        };
    return {header, x::errors::NIL};
}
}

Writer::Writer(
    WriterConfig cfg,
    std::unique_ptr<x::fs::File> file,
    const std::uint64_t size,
    const std::uint32_t salt
):
    cfg(std::move(cfg)),
    file(std::move(file)),
    size(size),
    synced(size),
    salt(salt),
    last_sync(this->cfg.now()) {}

Writer::~Writer() {
    this->close();
}

std::pair<std::unique_ptr<Writer>, x::errors::Error> Writer::open(WriterConfig cfg) {
    if (auto err = validate(cfg.magic)) return {nullptr, err};
    if (cfg.max_payload > MAX_PAYLOAD)
        return {
            nullptr,
            x::errors::Error(
                BASE_ERROR,
                "max_payload is more than " + std::to_string(MAX_PAYLOAD)
            )
        };
    Header header{
        .flags = cfg.flags,
        .salt = static_cast<std::uint32_t>(std::random_device()()),
        .sync_bytes = cfg.sync_bytes,
        .max_payload = cfg.max_payload,
    };
    bool created = false;
    std::error_code ec;
    if (!std::filesystem::exists(cfg.path, ec)) {
        if (ec)
            return {
                nullptr,
                x::errors::Error(
                    BASE_ERROR,
                    "failed to stat " + cfg.path.string() + ": " + ec.message()
                )
            };
        const auto err = x::fs::create_new(
            cfg.path,
            encode_header(cfg.magic, header),
            FILE_MODE,
            cfg.on_create
        );
        if (err && !err.matches(x::fs::EXISTS)) return {nullptr, err};
        created = !err;
    }
    std::unique_ptr<x::fs::File> file;
    while (file == nullptr) {
        auto [f, err] = x::fs::File::open(cfg.path);
        if (err) return {nullptr, err};
        if (err = f->lock(); err) return {nullptr, err};
        auto [removed, removed_err] = f->removed();
        if (removed_err) return {nullptr, removed_err};
        // A create on a volume with no exclusive rename replaced the locked file.
        if (!removed) file = std::move(f);
    }
    auto err = x::errors::NIL;
    // A crash during a create can leave its temp file.
    if (err = x::fs::remove_temps(cfg.path); err) return {nullptr, err};
    auto [reader, r_err] = Reader::open(
        {.path = cfg.path, .magic = cfg.magic, .flags = cfg.flags}
    );
    if (r_err) return {nullptr, r_err};
    std::uint64_t size = HEADER_SIZE;
    std::uint64_t cut = 0;
    // A crash during create_new on a volume with no exclusive rename, or during the
    // write below, leaves a file with no start.
    if (reader->pos() == 0) {
        cut = reader->cut();
        reader.reset();
        if (err = file->truncate(0); err) return {nullptr, err};
        if (err = file->write(encode_header(cfg.magic, header)); err)
            return {nullptr, err};
        if (err = cfg.on_sync(cfg.disk.sync(*file)); err) return {nullptr, err};
        const auto dir = cfg.path.parent_path();
        if (err = cfg.disk.sync_dir(dir.empty() ? "." : dir); err)
            return {nullptr, err};
    } else {
        header = reader->header;
        if (header.version < VERSION)
            return {
                nullptr,
                x::errors::Error(OLD_VERSION, "cannot append to " + cfg.path.string())
            };
        while (true) {
            auto [record, n_err] = reader->next_record();
            if (n_err) return {nullptr, n_err};
            if (!record) break;
        }
        size = reader->pos();
        cut = reader->cut();
        reader.reset();
        if (cut > 0)
            if (err = file->truncate(size); err) return {nullptr, err};
        // An earlier process can leave its writes only in the OS cache.
        if (!created || cut > 0)
            if (err = cfg.on_sync(cfg.disk.sync(*file)); err) return {nullptr, err};
    }
    // A crash leaves no more unsynced bytes than the file start allows.
    cfg.sync_bytes = std::min(cfg.sync_bytes, header.sync_bytes);
    cfg.max_payload = std::min(cfg.max_payload, header.max_payload);
    auto writer = std::unique_ptr<Writer>(
        new Writer(std::move(cfg), std::move(file), size, header.salt)
    );
    writer->cut_bytes = cut;
    return {std::move(writer), x::errors::NIL};
}

x::errors::Error Writer::write(const Record &record) {
    if ((record.type & ~SKIPPABLE) == 0)
        return x::errors::Error(BASE_ERROR, "record type has no value");
    if (record.payload.size() > this->cfg.max_payload)
        return x::errors::Error(
            TOO_LARGE,
            "the payload has " + std::to_string(record.payload.size()) +
                " bytes, and the file takes at most " +
                std::to_string(this->cfg.max_payload)
        );
    std::string buf;
    encode_record(buf, this->salt, record);
    {
        std::lock_guard lock(this->mu);
        if (this->failed) return this->failed;
        if (this->cfg.buffer_bytes == 0) {
            if (auto err = this->file->write(buf)) {
                this->failed = err;
                return err;
            }
            this->size += buf.size();
            this->unsynced += buf.size();
        } else {
            this->pending += buf;
            this->size += buf.size();
            this->unsynced += buf.size();
            if (this->pending.size() >= this->cfg.buffer_bytes)
                if (auto err = this->flush_locked()) return err;
        }
    }
    return this->sync_if_due();
}

x::errors::Error Writer::flush_locked() {
    if (this->pending.empty()) return x::errors::NIL;
    if (auto err = this->file->write(this->pending)) {
        // A write can store some records before it fails. A retry could then write
        // them twice, and a reopen would read records that pos() left out.
        this->size -= this->pending.size();
        this->unsynced -= this->pending.size();
        this->pending.clear();
        this->failed = err;
        if (const auto cut_err = this->file->truncate(this->size))
            this->failed = x::errors::Error(
                err,
                err.data() + ", then failed to cut the file back: " + cut_err.data()
            );
        return this->failed;
    }
    this->pending.clear();
    return x::errors::NIL;
}

x::errors::Error Writer::sync_if_due() {
    {
        std::lock_guard lock(this->mu);
        if (this->failed || this->unsynced == 0) return this->failed;
        if (this->unsynced < this->cfg.sync_bytes &&
            this->cfg.now() - this->last_sync < this->cfg.sync_interval)
            return x::errors::NIL;
    }
    return this->sync();
}

x::errors::Error Writer::sync() {
    std::lock_guard sync_lock(this->sync_mu);
    std::uint64_t target = 0;
    {
        std::lock_guard lock(this->mu);
        if (this->file == nullptr || this->sync_failed || this->unsynced == 0)
            return this->failed;
        if (const auto err = this->flush_locked()) return err;
        target = this->size;
    }
    const auto err = this->cfg.on_sync(this->cfg.disk.sync(*this->file));
    std::lock_guard lock(this->mu);
    if (err) {
        this->sync_failed = err;
        if (!this->failed) this->failed = err;
        // No later sync writes the records that a write buffered during this one.
        this->size -= this->pending.size();
        this->unsynced -= this->pending.size();
        this->pending.clear();
        return err;
    }
    this->unsynced = this->size - target;
    this->synced = target;
    this->last_sync = this->cfg.now();
    return this->failed;
}

x::errors::Error Writer::close() {
    if (this->file == nullptr) return this->failed;
    const auto err = this->sync();
    std::lock_guard lock(this->mu);
    this->file.reset();
    if (!this->failed) this->failed = x::errors::Error(BASE_ERROR, "writer is closed");
    return err;
}

std::size_t Writer::buffered() const {
    std::lock_guard lock(this->mu);
    return this->pending.size();
}

std::uint64_t Writer::pos() const {
    std::lock_guard lock(this->mu);
    return this->size;
}

std::uint64_t Writer::synced_pos() const {
    std::lock_guard lock(this->mu);
    return this->synced;
}

std::uint64_t Writer::cut() const {
    return this->cut_bytes;
}

Reader::Reader(ReaderConfig cfg): cfg(std::move(cfg)) {}

std::pair<std::unique_ptr<Reader>, x::errors::Error> Reader::open(ReaderConfig cfg) {
    if (auto err = validate(cfg.magic)) return {nullptr, err};
    const auto path = cfg.path.string();
    auto reader = std::unique_ptr<Reader>(new Reader(std::move(cfg)));
    auto [file, err] = x::fs::File::open_read(reader->cfg.path);
    if (err) return {nullptr, err};
    reader->file = std::move(file);
    auto [size, size_err] = reader->file->size();
    if (size_err) return {nullptr, size_err};
    reader->size = size;
    if (const auto end = reader->cfg.end; end.has_value()) {
        if (*end > reader->size)
            return {nullptr, x::errors::Error(CORRUPT, "end is outside " + path)};
        reader->size = *end;
    }
    std::array<char, HEADER_SIZE> buf{};
    if (reader->size >= HEADER_SIZE)
        if (err = reader->read(0, buf.data(), buf.size()); err) return {nullptr, err};
    // A crash while a writer writes the start in place can leave zeros.
    if (reader->size < HEADER_SIZE || (reader->size == HEADER_SIZE && zeros(buf))) {
        reader->cfg.pos = 0;
        reader->cut_bytes = reader->size;
        return {std::move(reader), x::errors::NIL};
    }
    auto [header, h_err] = decode_header(
        buf,
        reader->cfg.magic,
        reader->cfg.flags,
        path
    );
    if (h_err) return {nullptr, h_err};
    reader->header = header;
    auto &pos = reader->cfg.pos;
    if (pos == 0) pos = HEADER_SIZE;
    if (pos < HEADER_SIZE || pos > reader->size)
        return {nullptr, x::errors::Error(CORRUPT, "position is outside " + path)};
    return {std::move(reader), x::errors::NIL};
}

x::errors::Error
Reader::read(const std::uint64_t pos, char *dst, const std::size_t size) {
    if (pos >= this->buf_pos && pos + size <= this->buf_pos + this->buf_len) {
        std::copy_n(this->buf.get() + (pos - this->buf_pos), size, dst);
        return x::errors::NIL;
    }
    auto *to = dst;
    auto len = size;
    if (size < READ_BUFFER_SIZE) {
        if (this->buf == nullptr)
            this->buf = std::make_unique_for_overwrite<char[]>(READ_BUFFER_SIZE);
        to = this->buf.get();
        len = std::max<std::size_t>(
            size,
            std::min<std::uint64_t>(READ_BUFFER_SIZE, this->size - pos)
        );
        this->buf_len = 0;
    }
    auto [n, err] = this->file->read(pos, to, len);
    if (err) return err;
    // The size at open says these bytes exist.
    if (n < len)
        return x::errors::Error(
            BASE_ERROR,
            "the file " + this->cfg.path.string() + " is shorter than at open"
        );
    if (to != dst) {
        this->buf_pos = pos;
        this->buf_len = len;
        std::copy_n(to, size, dst);
    }
    return x::errors::NIL;
}

std::pair<std::optional<Record>, x::errors::Error> Reader::next_record() {
    const auto pos = this->cfg.pos;
    if (this->cut_bytes > 0 || pos == this->size) return {std::nullopt, x::errors::NIL};
    if (this->size - pos < RECORD_PREFIX_SIZE) return this->damaged();
    std::array<char, RECORD_PREFIX_SIZE> prefix{};
    if (auto err = this->read(pos, prefix.data(), prefix.size()))
        return {std::nullopt, err};
    const auto len = get<std::uint32_t>(prefix.data());
    const auto end = pos + RECORD_PREFIX_SIZE + len;
    if (len > this->header.max_payload) return this->damaged();
    if (end > this->size) return this->damaged();
    Record record{.type = static_cast<std::uint8_t>(prefix[8])};
    x::errors::Error err;
    record.payload.resize_and_overwrite(len, [&](char *data, const std::size_t n) {
        err = this->read(pos + RECORD_PREFIX_SIZE, data, n);
        return n;
    });
    if (err) return {std::nullopt, err};
    if (checksum(this->header.salt, prefix.data(), record.type, record.payload) !=
        get<std::uint32_t>(prefix.data() + 4))
        return this->damaged();
    if ((record.type & ~SKIPPABLE) == 0)
        return {std::nullopt, x::errors::Error(CORRUPT, "record type has no value")};
    this->cfg.pos = end;
    return {std::move(record), x::errors::NIL};
}

std::pair<std::optional<Record>, x::errors::Error> Reader::damaged() {
    const auto pos = this->cfg.pos;
    // A writer syncs once sync_bytes are unsynced, after the write of one record.
    std::uint64_t unsynced = 0;
    if (!this->cfg.end.has_value())
        unsynced = this->header.sync_bytes +
                   std::min<std::uint64_t>(
                       RECORD_PREFIX_SIZE + this->header.max_payload,
                       UINT64_MAX - this->header.sync_bytes
                   );
    if (this->size - pos > unsynced)
        return {
            std::nullopt,
            x::errors::Error(
                CORRUPT,
                "the record at " + std::to_string(pos) + " of " +
                    this->cfg.path.string() + " is damaged before its last " +
                    std::to_string(unsynced) + " bytes"
            )
        };
    this->cut_bytes = this->size - pos;
    return {std::nullopt, x::errors::NIL};
}

std::pair<std::optional<Record>, x::errors::Error> Reader::next() {
    while (true) {
        const auto start = this->cfg.pos;
        auto [record, err] = this->next_record();
        if (err || !record || this->cfg.types.contains(record->type))
            return {std::move(record), err};
        if ((record->type & SKIPPABLE) == 0) {
            this->cfg.pos = start;
            return {
                std::nullopt,
                x::errors::Error(UNKNOWN_TYPE, std::to_string(record->type))
            };
        }
    }
}

std::uint64_t Reader::pos() const {
    return this->cfg.pos;
}

std::uint64_t Reader::cut() const {
    return this->cut_bytes;
}

namespace {
/// @brief one copy of the offset in an offset file.
struct Slot {
    /// @brief grows by one with each commit, so the newer of two slots wins.
    std::uint64_t seq = 0;
    Offset offset;
};

/// @brief the start and the newest valid slot of an offset file.
struct Slots {
    Header header;
    Slot newest;
    /// @brief the slot that holds newest, 0 or 1.
    std::uint64_t index = 0;
};

std::uint64_t slot_size(const Header &header) {
    return RECORD_PREFIX_SIZE + header.max_payload;
}

void encode_slot(std::string &buf, const std::uint32_t salt, const Slot &slot) {
    Record record{.type = OFFSET_TYPE};
    put(record.payload, slot.seq);
    put(record.payload, slot.offset.segment);
    put(record.payload, slot.offset.pos);
    encode_record(buf, salt, record);
}

/// @returns the slot at data, or std::nullopt when a crash tore it or it was never
/// written.
std::optional<Slot> decode_slot(const Header &header, const char *data) {
    const auto len = get<std::uint32_t>(data);
    const auto type = static_cast<std::uint8_t>(data[RECORD_PREFIX_SIZE - 1]);
    if (len < OFFSET_SIZE || len > header.max_payload || type != OFFSET_TYPE)
        return std::nullopt;
    // A later Driver can append fields to the slot.
    const char *payload = data + RECORD_PREFIX_SIZE;
    if (checksum(header.salt, data, type, {payload, len}) !=
        get<std::uint32_t>(data + 4))
        return std::nullopt;
    return Slot{
        .seq = get<std::uint64_t>(payload),
        .offset = {
            .segment = get<std::uint64_t>(payload + 8),
            .pos = get<std::uint64_t>(payload + 16),
        },
    };
}

/// @brief reads the offset file in file.
/// @returns std::nullopt for a file start of zeros, or a shorter file of zeros. The
/// errors of OffsetFile::open.
std::pair<std::optional<Slots>, x::errors::Error> load_slots(
    const x::fs::File &file,
    const std::filesystem::path &path,
    const Magic &magic
) {
    std::array<char, HEADER_SIZE> head{};
    auto [n, err] = file.read(0, head.data(), head.size());
    if (err) return {{}, err};
    // A crash during the first commit can leave zeros.
    if (zeros({head.data(), n})) return {std::nullopt, x::errors::NIL};
    if (n < head.size())
        return {
            {},
            x::errors::Error(
                CORRUPT,
                "the file " + path.string() + " has no full start"
            )
        };
    auto [header, h_err] = decode_header(head, magic, 0, path.string());
    if (h_err) return {{}, h_err};
    if (header.max_payload < OFFSET_SIZE || header.max_payload > MAX_PAYLOAD)
        return {
            {},
            x::errors::Error(
                CORRUPT,
                "the file " + path.string() + " has a bad max_payload"
            )
        };
    const auto size = slot_size(header);
    std::string buf(2 * size, '\0');
    std::tie(n, err) = file.read(HEADER_SIZE, buf.data(), buf.size());
    if (err) return {{}, err};
    if (n < buf.size())
        return {
            {},
            x::errors::Error(
                CORRUPT,
                "the file " + path.string() + " is missing a slot"
            )
        };
    Slots slots{.header = header};
    bool found = false;
    for (std::uint64_t i = 0; i < 2; i++) {
        const auto slot = decode_slot(header, buf.data() + i * size);
        if (!slot || (found && slot->seq <= slots.newest.seq)) continue;
        slots.newest = *slot;
        slots.index = i;
        found = true;
    }
    // A commit writes only the slot that does not hold the newest offset, so a crash
    // cannot tear both.
    if (!found)
        return {
            {},
            x::errors::Error(
                CORRUPT,
                "the file " + path.string() + " has no valid slot"
            )
        };
    return {slots, x::errors::NIL};
}
}

OffsetFile::OffsetFile(
    std::filesystem::path path,
    const Magic &magic,
    x::fs::OnCreate on_create,
    x::fs::Disk disk
):
    path(std::move(path)),
    magic(magic),
    on_create(std::move(on_create)),
    disk(std::move(disk)) {}

std::pair<std::unique_ptr<OffsetFile>, x::errors::Error> OffsetFile::open(
    std::filesystem::path path,
    const Magic &magic,
    x::fs::OnCreate on_create,
    x::fs::Disk disk
) {
    auto f = std::unique_ptr<OffsetFile>(
        new OffsetFile(std::move(path), magic, std::move(on_create), std::move(disk))
    );
    std::error_code ec;
    if (!std::filesystem::exists(f->path, ec)) {
        if (ec) return {nullptr, fs_error("failed to stat " + f->path.string(), ec)};
        return {std::move(f), x::errors::NIL};
    }
    if (auto err = f->open_existing()) return {nullptr, err};
    return {std::move(f), x::errors::NIL};
}

x::errors::Error OffsetFile::open_existing() {
    auto [file, err] = x::fs::File::open_rw(this->path);
    if (err) return err;
    auto [slots, l_err] = load_slots(*file, this->path, this->magic);
    if (l_err) return l_err;
    this->file = std::move(file);
    if (slots) {
        this->salt = slots->header.salt;
        this->slot_bytes = slot_size(slots->header);
        this->seq = slots->newest.seq;
        this->index = slots->index;
        this->committed = slots->newest.offset;
    }
    return x::errors::NIL;
}

x::errors::Error OffsetFile::create() {
    auto [file, err] = x::fs::File::create_rw(this->path);
    // A commit that failed after the create left the file.
    if (err.matches(x::fs::EXISTS)) return this->open_existing();
    if (err) return err;
    if (err = this->on_create(this->path); err) {
        file.reset();
        std::error_code ec;
        std::filesystem::remove(this->path, ec);
        return err;
    }
    this->file = std::move(file);
    return x::errors::NIL;
}

std::optional<Offset> OffsetFile::offset() const {
    return this->committed;
}

x::errors::Error OffsetFile::commit(const Offset &offset) {
    if (this->file == nullptr)
        if (auto err = this->create()) return err;
    if (this->seq == 0) {
        const Header header{
            .salt = static_cast<std::uint32_t>(std::random_device()()),
            .sync_bytes = 0,
            .max_payload = OFFSET_SIZE,
        };
        auto buf = encode_header(this->magic, header);
        encode_slot(buf, header.salt, {.seq = 1, .offset = offset});
        buf.resize(HEADER_SIZE + 2 * slot_size(header), '\0');
        if (auto err = this->file->write_at(0, buf)) return err;
        if (auto err = this->disk.sync(*this->file)) return err;
        const auto dir = this->path.parent_path();
        if (auto err = this->disk.sync_dir(dir.empty() ? "." : dir)) return err;
        this->salt = header.salt;
        this->slot_bytes = slot_size(header);
        this->seq = 1;
        this->index = 0;
        this->committed = offset;
        return x::errors::NIL;
    }
    std::string buf;
    encode_slot(buf, this->salt, {.seq = this->seq + 1, .offset = offset});
    const auto other = 1 - this->index;
    if (auto err = this->file->write_at(HEADER_SIZE + other * this->slot_bytes, buf))
        return err;
    if (auto err = this->disk.sync(*this->file)) return err;
    this->seq++;
    this->index = other;
    this->committed = offset;
    return x::errors::NIL;
}
}
