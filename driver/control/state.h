// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

#pragma once

#include <algorithm>
#include <atomic>
#include <chrono>
#include <cstdint>
#include <functional>
#include <mutex>
#include <optional>
#include <shared_mutex>
#include <string>
#include <unordered_map>
#include <unordered_set>
#include <utility>
#include <vector>

#include "absl/log/log.h"

#include "client/cpp/channel/channel.h"
#include "client/cpp/task/task.h"
#include "x/cpp/control/control.h"
#include "x/cpp/telem/frame.h"

namespace driver::control {
/// @brief returns the task with the given key as the source of a subject.
inline x::control::Reference task_source(const synnax::task::Key &key) {
    return {.type = synnax::task::TYPE_RESOURCE_ID.type, .key = key.to_string()};
}

/// @brief returns the key of the task that is the source of a subject, or "" when the
/// source is not a task.
inline std::string task_key(const std::optional<x::control::Reference> &source) {
    if (!source.has_value() || source->type != synnax::task::TYPE_RESOURCE_ID.type)
        return "";
    return source->key;
}

/// @brief returns the subject that States knows a writer of a task by. Its key is that
/// of the task, so the writer has one before it opens on the Core. It has no source,
/// because States copies a subject for each channel that changes hands.
inline x::control::Subject local_subject(const x::control::WriterSubject &subject) {
    return {
        .key = task_key(subject.source),
        .name = subject.name,
        .group = subject.group,
    };
}

/// @returns true when more than one writer can write ch at the same time.
inline bool shares_control(const synnax::channel::Channel &ch) {
    return ch.is_virtual || ch.concurrency == x::control::Concurrency::Shared;
}

/// @brief the rule of the Core for a writer that does not hold a channel: it writes
/// only a channel with shared control, at the authority of the holder or above.
/// @param shared true when the channel shares control.
/// @param holder the authority of the holder.
/// @param own the authority of the writer.
inline bool writes_beside(
    const bool shared,
    const x::control::Authority holder,
    const x::control::Authority own
) {
    return shared && own >= holder;
}

/// @brief receives a frame that the mirror lets onto the local bus, and when the writer
/// wrote it. No time means now.
using Publish = std::function<void(
    const x::telem::Frame &,
    std::optional<std::chrono::steady_clock::time_point>
)>;

/// @brief a raise of a writer to the authority of the holders of channels, which the
/// Core must decide. Pass the answer of the Core to States::settle.
struct Tied {
    std::uint64_t id = 0;
    /// @brief the tied channels. Empty when the raise ties with no holder.
    std::vector<synnax::channel::Key> channels;
    /// @brief the authority of the writer on each of the channels.
    std::vector<x::control::Authority> authorities;
};

/// @brief what States::route did with a frame.
struct Routed {
    /// @brief true when the control state decided the channels that the subject may
    /// write.
    bool checked = false;
    /// @brief the channels that the subject may write, when they are not all of them.
    std::optional<x::telem::Frame> kept;
};

/// @brief maintains a local mirror of per-channel authority state. It also keeps a gate
/// for each local writer. While the Core is connected, the Core's holder of a channel
/// decides for the writers open on the Core, and the mirror takes their authority
/// increases at once. A writer not yet open on the Core competes with that holder by
/// the Core's rule: the highest authority holds, and the earlier gate wins a tie. After
/// disconnect, the local gates compete by that rule with each other and with a holder
/// outside the Driver, which keeps a tie.
///
/// On a channel with shared control, a writer open on the Core also writes at the
/// authority of the holder or above. On any other channel, only the Core knows who wins
/// a tie, so the frames of a writer that raises its authority to a tie wait for settle.
class States {
    using State = x::control::State<synnax::channel::Key>;

    struct Gate {
        x::control::Subject subject;
        std::unordered_map<synnax::channel::Key, x::control::Authority> authorities;
        std::uint64_t order = 0;
        /// @brief the id of the writer that owns the gate.
        std::uint64_t writer = 0;
        std::function<bool()> on_connect;
    };

    mutable std::shared_mutex mu;
    /// @brief the holder of each controlled channel, which route and filter read.
    std::unordered_map<synnax::channel::Key, State> states;
    /// @brief the holder of each channel by the Core's last report, with the increases
    /// of writers open on the Core applied ahead of it.
    std::unordered_map<synnax::channel::Key, State> core;
    std::unordered_map<std::string, Gate> gates;
    /// @brief local writers that closed while the Core was connected. The Core can
    /// still name one as a holder until its transfer arrives.
    std::unordered_set<std::string> closed;
    /// @brief the ids of local writers whose Core writer is open, and the channels of
    /// each that share control.
    std::unordered_map<std::uint64_t, std::unordered_set<synnax::channel::Key>> on_core;
    /// @brief the gates whose on_connect ran since the last set.
    std::unordered_set<std::string> signalled;
    /// @brief the signalled gates that started the next gate since the last set.
    std::unordered_set<std::string> advanced;
    std::uint64_t next_order = 0;
    std::atomic<std::uint64_t> next_writer = 1;
    bool connected = true;

    /// @brief a frame that waits for the mirror to be read again, or for the Core to
    /// decide a tie.
    struct Held {
        x::telem::Frame frame;
        x::control::Subject subject;
        Publish publish;
        std::chrono::steady_clock::time_point at;
    };

    /// @brief the wait of one channel for the Core to decide a tie.
    struct Wait {
        std::uint64_t id = 0;
        x::control::Authority authority = 0;
        std::chrono::steady_clock::time_point since;
    };

    /// @brief the undecided channels of one writer, and what it wrote to them since,
    /// oldest first.
    struct Tie {
        std::unordered_map<synnax::channel::Key, Wait> waits;
        std::vector<Held> frames;
    };

    const std::function<std::chrono::steady_clock::time_point()> clock;

    /// @brief how route treats a frame.
    enum class Mode : uint8_t {
        /// @brief publishes the channels that the subject may write.
        OPEN,
        /// @brief keeps the frame until the read of the hold lands.
        HOLDING,
        /// @brief drops the frame, since the mirror was never read.
        CLOSED,
    };

    /// @brief read without hold_mu on the fast path of route, and changed only under
    /// hold_mu.
    std::atomic<Mode> mode{Mode::OPEN};
    /// @brief guards held, ties, mirror_stale, gen, and every change of mode and tied.
    /// It is held while the held frames publish, so a frame that route gets meanwhile
    /// comes after them. Lock it before mu.
    std::mutex hold_mu;
    /// @brief the frames that route held, in the order they came.
    std::vector<Held> held;
    /// @brief the ties that the Core has not decided, by the key of the subject.
    std::unordered_map<std::string, Tie> ties;
    /// @brief true while ties has an entry. The fast path of route reads it without
    /// hold_mu.
    std::atomic<bool> tied = false;
    std::uint64_t next_tie = 0;
    /// @brief true from a release until the next set, since the mirror can miss changes
    /// in that time.
    bool mirror_stale = false;
    /// @brief counts holds, stream restarts, and full logs, so set can ignore a read
    /// that began before one of them.
    uint64_t gen = 0;
    /// @brief the number of reads that began and have not ended.
    size_t open_reads = 0;
    /// @brief the updates applied while a read was open, oldest first. set applies
    /// the ones after its read began on top of the snapshot, since the snapshot can be
    /// older than they are.
    std::vector<x::control::Update<synnax::channel::Key>> log;
    /// @brief the number of updates dropped from the front of log.
    uint64_t log_base = 0;
    /// @brief guards listeners and next_listener. It is held while the listeners run,
    /// so unwatch waits for a call in progress.
    std::mutex listeners_mu;
    std::unordered_map<uint64_t, std::function<void()>> listeners;
    uint64_t next_listener = 0;
    /// @brief true once recompute changes the mirror. Requires mu.
    bool changed = false;

    /// @brief returns state with the subject of a task keyed by the task and with no
    /// source, as local_subject gives it.
    [[nodiscard]] static State filed(State state) {
        auto key = task_key(state.subject.source);
        if (!key.empty()) state.subject.key = std::move(key);
        state.subject.source.reset();
        state.subject.owner.reset();
        return state;
    }

    /// @brief calls each listener. Requires neither mu nor hold_mu.
    void notify() {
        std::lock_guard lock(this->listeners_mu);
        for (const auto &[_, listener]: this->listeners)
            listener();
    }

    [[nodiscard]] bool decided_by_core(const std::string &key) const {
        if (!this->connected) return false;
        const auto it = this->gates.find(key);
        return it != this->gates.end() && this->on_core.contains(it->second.writer);
    }

    /// @brief true when writer owns the gate of subject. Requires mu.
    [[nodiscard]] bool
    owns(const x::control::Subject &subject, const std::uint64_t writer) const {
        const auto it = this->gates.find(subject.key);
        return it != this->gates.end() && it->second.writer == writer;
    }

    /// @brief applies an increase of a writer open on the Core ahead of the Core's
    /// transfer, since the Core gives a channel to a writer with more authority than
    /// its holder. Requires mu.
    /// @returns true when g ties with another holder, so the increase does not apply.
    bool predict(const Gate &g, const synnax::channel::Key channel) {
        const auto auth = g.authorities.find(channel);
        if (auth == g.authorities.end()) return false;
        const auto it = this->core.find(channel);
        if (it != this->core.end() && it->second.authority >= auth->second)
            return it->second.authority == auth->second &&
                   it->second.subject.key != g.subject.key;
        this->core[channel] = State{
            .subject = g.subject,
            .resource = channel,
            .authority = auth->second,
        };
        return false;
    }

    /// @brief gives channel by the Core's rule to the Core's holder or a local gate
    /// that the Core decides nothing for, or leaves it uncontrolled when neither
    /// exists. When the Core's holder is a local writer that the Core does not decide
    /// for, every gate competes. Requires mu.
    void recompute(const synnax::channel::Key channel) {
        std::optional<State> best;
        // A holder outside the Driver has no local order, and keeps a tie.
        std::optional<std::uint64_t> best_order;
        bool core_decides = false;
        if (const auto it = this->core.find(channel); it != this->core.end()) {
            const auto &key = it->second.subject.key;
            const auto g = this->gates.find(key);
            if (g == this->gates.end()) {
                best = it->second;
                core_decides = true;
            } else if (this->decided_by_core(key)) {
                best = it->second;
                best_order = g->second.order;
                core_decides = true;
            }
        }
        for (const auto &[key, g]: this->gates) {
            if (core_decides && this->decided_by_core(key)) continue;
            const auto it = g.authorities.find(channel);
            if (it == g.authorities.end()) continue;
            if (best.has_value() &&
                (it->second < best->authority ||
                 (it->second == best->authority &&
                  (!best_order.has_value() || *best_order < g.order))))
                continue;
            best = State{
                .subject = g.subject,
                .resource = channel,
                .authority = it->second
            };
            best_order = g.order;
        }
        if (!best.has_value()) {
            if (this->states.erase(channel) > 0) this->changed = true;
            return;
        }
        auto [it, added] = this->states.try_emplace(channel, *best);
        if (!added && it->second.subject.key == best->subject.key &&
            it->second.authority == best->authority)
            return;
        it->second = *best;
        this->changed = true;
    }

    /// @brief applies to channel the increases of the writers open on the Core, earlier
    /// gate first, so it keeps a tie as on the Core. Requires mu.
    void predict_opened(const synnax::channel::Key channel) {
        std::vector<const Gate *> opened;
        for (const auto &[key, g]: this->gates)
            if (this->on_core.contains(g.writer) && g.authorities.contains(channel))
                opened.push_back(&g);
        std::ranges::sort(opened, {}, &Gate::order);
        for (const auto *g: opened)
            this->predict(*g, channel);
    }

    /// @brief forgets each closed writer that the Core no longer names as a holder.
    /// Requires mu.
    void prune_closed_locked() {
        std::erase_if(this->closed, [this](const std::string &key) {
            return std::ranges::none_of(this->core, [&key](const auto &entry) {
                return entry.second.subject.key == key;
            });
        });
    }

    /// @brief calls the on_connect of the earliest gate not open on the Core that has
    /// not had it since the last set, so the writers reopen on the Core in gate order
    /// and the Core breaks their ties as the gates do. Moves on to the next gate when
    /// on_connect returns false. Requires mu.
    void connect_next_locked() {
        while (true) {
            const Gate *next = nullptr;
            for (const auto &[key, g]: this->gates) {
                if (!g.on_connect || this->on_core.contains(g.writer) ||
                    this->signalled.contains(key))
                    continue;
                if (next == nullptr || g.order < next->order) next = &g;
            }
            if (next == nullptr) return;
            this->signalled.insert(next->subject.key);
            if (next->on_connect()) return;
            this->advanced.insert(next->subject.key);
        }
    }

    /// @brief lets the signalled gate of key start the next gate, once per set.
    /// Requires mu.
    void advance_locked(const std::string &key) {
        if (!this->connected || !this->signalled.contains(key)) return;
        if (this->advanced.insert(key).second) this->connect_next_locked();
    }

    /// @brief true while a signalled gate has not started the next one. Requires mu.
    [[nodiscard]] bool chain_waits_locked() const {
        return std::ranges::any_of(this->signalled, [this](const std::string &key) {
            return !this->advanced.contains(key) && this->gates.contains(key);
        });
    }

    /// @brief applies to every channel the increases of the writers open on the Core,
    /// earlier gate first, as predict_opened does for one channel. Requires mu.
    void predict_all_opened() {
        std::vector<const Gate *> opened;
        for (const auto &[key, g]: this->gates)
            if (this->on_core.contains(g.writer)) opened.push_back(&g);
        std::ranges::sort(opened, {}, &Gate::order);
        for (const auto *g: opened)
            for (const auto &[channel, _]: g->authorities)
                this->predict(*g, channel);
    }

    /// @brief recomputes every channel that the mirror, the Core, or a gate names.
    /// Requires mu.
    void recompute_all() {
        std::unordered_set<synnax::channel::Key> channels;
        for (const auto &[channel, _]: this->states)
            channels.insert(channel);
        for (const auto &[channel, _]: this->core)
            channels.insert(channel);
        for (const auto &[_, g]: this->gates)
            for (const auto &[channel, _]: g.authorities)
                channels.insert(channel);
        for (const auto channel: channels)
            this->recompute(channel);
    }

    /// @brief sets the authority of the gate of subject on each channel: authorities[0]
    /// on all when it holds one, else the one at the same index. A change ends the wait
    /// of its channel, and a raise to a tie starts one. Requires hold_mu, mu, and the
    /// gate.
    /// @returns the channels that now wait for the Core.
    Tied set_authority_locked(
        const x::control::Subject &subject,
        const std::vector<synnax::channel::Key> &channels,
        const std::vector<x::control::Authority> &authorities
    ) {
        auto &g = this->gates.at(subject.key);
        const bool by_core = this->decided_by_core(subject.key);
        const bool waits = this->ties.contains(subject.key);
        Tied out;
        std::unordered_set<synnax::channel::Key> moved;
        for (size_t i = 0; i < channels.size(); i++) {
            auto auth = x::control::AUTHORITY_ABSOLUTE;
            if (authorities.size() == 1)
                auth = authorities[0];
            else if (i < authorities.size())
                auth = authorities[i];
            const auto [it, added] = g.authorities.try_emplace(channels[i], auth);
            const auto before = std::exchange(it->second, auth);
            if (waits && before != auth) moved.insert(channels[i]);
            // A writer that opens at a tie opened after the holder, so it loses. On a
            // shared channel it writes beside the holder.
            if (by_core && this->predict(g, channels[i]) && !added && before < auth &&
                !this->on_core.at(g.writer).contains(channels[i])) {
                out.channels.push_back(channels[i]);
                out.authorities.push_back(auth);
            }
            this->recompute(channels[i]);
        }
        this->end_waits_locked(
            subject.key,
            moved,
            false,
            "the writer changed its authority"
        );
        if (out.channels.empty()) return out;
        out.id = ++this->next_tie;
        const auto now = this->clock();
        auto &tie = this->ties[subject.key];
        for (size_t i = 0; i < out.channels.size(); i++)
            tie.waits[out.channels[i]] = Wait{
                .id = out.id,
                .authority = out.authorities[i],
                .since = now,
            };
        this->tied = true;
        return out;
    }

    /// @brief ends the wait of channels in the tie of the subject with key. Publishes
    /// what the held frames have of them, in order, or drops it and logs reason.
    /// Channels that do not wait change nothing. Requires hold_mu, and not mu when it
    /// publishes.
    void end_waits_locked(
        const std::string &key,
        const std::unordered_set<synnax::channel::Key> &channels,
        const bool publish,
        const std::string &reason = ""
    ) {
        const auto it = this->ties.find(key);
        if (it == this->ties.end() || channels.empty()) return;
        auto &[waits, frames] = it->second;
        const auto ends = [&channels](const synnax::channel::Key channel) {
            return channels.contains(channel);
        };
        size_t dropped = 0;
        for (auto &h: frames) {
            const auto ended = h.frame.keep(ends);
            if (ended.empty()) continue;
            if (publish)
                h.publish(ended, h.at);
            else
                dropped++;
            h.frame = h.frame.keep([&ends](const synnax::channel::Key channel) {
                return !ends(channel);
            });
        }
        if (dropped > 0)
            LOG(WARNING) << "[bus.writer] dropped " << dropped
                         << " held frames from the bus for "
                         << frames.front().subject.name << ": " << reason;
        std::erase_if(frames, [](const Held &h) { return h.frame.empty(); });
        std::erase_if(waits, [&ends](const auto &wait) { return ends(wait.first); });
        if (waits.empty()) this->ties.erase(it);
        this->tied = !this->ties.empty();
    }

    /// @brief drops the whole tie of the subject with key. Requires hold_mu.
    void drop_tie_locked(const std::string &key, const std::string &reason) {
        const auto it = this->ties.find(key);
        if (it == this->ties.end()) return;
        std::unordered_set<synnax::channel::Key> channels;
        for (const auto &[channel, _]: it->second.waits)
            channels.insert(channel);
        this->end_waits_locked(key, channels, false, reason);
    }

    /// @returns true when wait took too long, so its frames must not publish.
    [[nodiscard]] bool late(const Wait &wait) const {
        return this->clock() - wait.since >= MAX_TIE_WAIT.chrono();
    }

    /// @brief drops what waited too long in the tie of h, and moves the channels of h
    /// that still wait there. Requires hold_mu.
    /// @returns the channels of h that do not wait.
    x::telem::Frame hold_tied_locked(const Held &h) {
        const auto &key = h.subject.key;
        if (const auto it = this->ties.find(key); it != this->ties.end()) {
            std::unordered_set<synnax::channel::Key> expired;
            for (const auto &[channel, wait]: it->second.waits)
                if (this->late(wait)) expired.insert(channel);
            this->end_waits_locked(key, expired, false, LATE);
        }
        if (const auto it = this->ties.find(key);
            it != this->ties.end() && it->second.frames.size() >= MAX_HELD)
            this->drop_tie_locked(key, "too many frames wait for the Core");
        const auto it = this->ties.find(key);
        if (it == this->ties.end()) return h.frame.shallow_copy();
        const auto &waits = it->second.waits;
        auto waiting = h.frame.keep([&waits](const synnax::channel::Key channel) {
            return waits.contains(channel);
        });
        if (!waiting.empty())
            it->second.frames.push_back(
                {std::move(waiting), h.subject, h.publish, h.at}
            );
        return h.frame.keep([&waits](const synnax::channel::Key channel) {
            return !waits.contains(channel);
        });
    }

    /// @brief publishes the channels of h that its subject may write, and holds the
    /// ones that wait for the Core to decide a tie. Requires hold_mu, and not mu.
    void publish_locked(const Held &h) {
        auto frame = this->hold_tied_locked(h);
        {
            std::shared_lock lock(this->mu);
            frame = this->filter_locked(frame, h.subject);
        }
        if (!frame.empty()) h.publish(frame, h.at);
    }

    /// @brief publishes the held frames of each tie that a transfer of update gives to
    /// its writer. Requires hold_mu, and not mu.
    void win_ties_locked(const x::control::Update<synnax::channel::Key> &update) {
        for (const auto &transfer: update.transfers) {
            if (!transfer.to.has_value()) continue;
            const auto state = filed(*transfer.to);
            const auto tie = this->ties.find(state.subject.key);
            if (tie == this->ties.end()) continue;
            const auto wait = tie->second.waits.find(state.resource);
            // A transfer at another authority is from before the raise.
            if (wait == tie->second.waits.end() ||
                wait->second.authority != state.authority)
                continue;
            const bool late = this->late(wait->second);
            this->end_waits_locked(tie->first, {state.resource}, !late, LATE);
        }
    }

    /// @brief applies update to the Core's holders. Requires mu.
    void apply_locked(const x::control::Update<synnax::channel::Key> &update) {
        for (const auto &transfer: update.transfers) {
            if (transfer.to.has_value()) {
                VLOG(1) << "[bus.authority] channel " << transfer.to->resource
                        << " now held by " << transfer.to->subject.name;
                this->core[transfer.to->resource] = filed(*transfer.to);
                this->recompute(transfer.to->resource);
            } else if (transfer.from.has_value()) {
                VLOG(1) << "[bus.authority] channel " << transfer.from->resource
                        << " released by " << transfer.from->subject.name;
                this->core.erase(transfer.from->resource);
                this->recompute(transfer.from->resource);
            }
        }
        if (!this->closed.empty()) this->prune_closed_locked();
    }

    /// @brief ends a read. Requires hold_mu.
    void end_read_locked() {
        if (--this->open_reads > 0) return;
        this->log_base += this->log.size();
        this->log.clear();
    }

    /// @brief publishes each held frame filtered against the mirror, in order, and
    /// clears them. Requires hold_mu, and not mu.
    void release_locked() {
        for (const auto &h: this->held)
            this->publish_locked(h);
        this->held.clear();
    }

    /// @brief answers which channels one subject may write. It looks up the gate of the
    /// subject once, at the first channel that another subject holds, so ask one Access
    /// about every channel of a frame. Valid while mu is held.
    class Access {
        const States &states;
        const x::control::Subject &subject;
        bool resolved = false;
        /// @brief the gate of the subject and its channels that share control, or null
        /// when it writes beside no holder.
        const Gate *gate = nullptr;
        const std::unordered_set<synnax::channel::Key> *shared = nullptr;

        void resolve() {
            this->resolved = true;
            if (!this->states.connected) return;
            const auto g = this->states.gates.find(this->subject.key);
            if (g == this->states.gates.end()) return;
            const auto it = this->states.on_core.find(g->second.writer);
            if (it == this->states.on_core.end() || it->second.empty()) return;
            this->gate = &g->second;
            this->shared = &it->second;
        }

        /// @returns true when the subject writes beside holder.
        [[nodiscard]] bool beside(const State &holder) {
            if (!this->resolved) this->resolve();
            if (this->gate == nullptr) return false;
            const auto own = this->gate->authorities.find(holder.resource);
            return own != this->gate->authorities.end() &&
                   writes_beside(
                       this->shared->contains(holder.resource),
                       holder.authority,
                       own->second
                   );
        }

    public:
        Access(const States &states, const x::control::Subject &subject):
            states(states), subject(subject) {}

        /// @returns true when the subject holds channel, no subject does, or the
        /// subject writes beside the holder.
        [[nodiscard]] bool may_write(const synnax::channel::Key channel) {
            const auto it = this->states.states.find(channel);
            return it == this->states.states.end() ||
                   it->second.subject.key == this->subject.key ||
                   this->beside(it->second);
        }
    };

    /// @brief returns true when subject may write every channel of frame. Requires mu.
    [[nodiscard]] bool all_authorized_locked(
        const x::telem::Frame &frame,
        const x::control::Subject &subject
    ) const {
        Access access(*this, subject);
        for (auto [key, _]: frame)
            if (!access.may_write(key)) return false;
        return true;
    }

    /// @brief returns the channels of frame that subject may write. Requires mu.
    [[nodiscard]] x::telem::Frame filter_locked(
        const x::telem::Frame &frame,
        const x::control::Subject &subject
    ) const {
        Access access(*this, subject);
        return frame.keep([&access](const synnax::channel::Key key) {
            return access.may_write(key);
        });
    }

    static constexpr auto CORE_LOST = "the Core was lost before it decided a tie for "
                                      "control";
    static constexpr auto LATE = "the Core took too long to decide a tie for control";

public:
    /// @brief marks a read of the cluster's control state that began, for set.
    struct Read {
        uint64_t gen;
        uint64_t log_pos;
    };

    /// @brief the most updates that an open read keeps to apply on top of its snapshot.
    static constexpr size_t MAX_LOG = 1024;

    /// @brief the most frames a hold keeps. A hold that would keep more publishes its
    /// frames filtered against the last mirror and opens the bus, and the read it waits
    /// for still replaces the mirror when it lands.
    static constexpr size_t MAX_HELD = 1024;

    /// @brief the longest time that a frame waits for the Core to decide a tie. It is
    /// the longest age of a command, so an old command never moves hardware. A tie also
    /// ends when it holds MAX_HELD frames.
    inline static const x::telem::TimeSpan MAX_TIE_WAIT = 5 * x::telem::SECOND;

    /// @param clock gives the time that frames wait by.
    explicit States(
        std::function<std::chrono::steady_clock::time_point()> clock =
            std::chrono::steady_clock::now
    ):
        clock(std::move(clock)) {}

    States(const States &) = delete;
    States &operator=(const States &) = delete;

    /// @brief applies a control update from the stream. A read that is open when it
    /// lands applies it again on top of its snapshot.
    void apply(const x::control::Update<synnax::channel::Key> &update) {
        {
            std::lock_guard hold_lock(this->hold_mu);
            if (this->open_reads > 0) {
                // A read that would apply more updates than the cap is outdated, and
                // its caller reads again.
                if (this->log.size() >= MAX_LOG) {
                    ++this->gen;
                    this->log_base += this->log.size();
                    this->log.clear();
                } else
                    this->log.push_back(update);
            }
            {
                std::unique_lock lock(this->mu);
                this->apply_locked(update);
            }
            this->win_ties_locked(update);
        }
        this->notify();
    }

    /// @brief begins a read of the cluster's control state. End it with set, or with
    /// abandon when the read fails.
    [[nodiscard]] Read begin_read() {
        std::lock_guard lock(this->hold_mu);
        ++this->open_reads;
        return {.gen = this->gen, .log_pos = this->log_base + this->log.size()};
    }

    /// @brief ignores every read that began before this call, with no hold. Call it
    /// when the stream restarts, since a read that began before can miss the
    /// transfers made while the stream was down.
    void outdate_reads() {
        std::lock_guard lock(this->hold_mu);
        ++this->gen;
    }

    /// @brief ends a read that failed.
    void abandon(const Read &) {
        std::lock_guard lock(this->hold_mu);
        this->end_read_locked();
    }

    /// @brief replaces the Core's holders with the snapshot of a read, applies the
    /// updates that landed while the read was open on top, marks the Core connected,
    /// and opens the bus. A writer open on the Core takes a channel from a holder with
    /// less authority, as an increase does. A writer not yet open on the Core keeps the
    /// local rule until opened_on_core. A closed writer that the snapshot still names
    /// keeps its channels until its transfer arrives. Calls the on_connect of the
    /// earliest gate not open on the Core, and each open on the Core calls the next, so
    /// the writers reopen in gate order. Each frame of a hold is filtered against the
    /// new mirror and published in the order it came, before any frame that route gets
    /// after this call. A read that began before a later hold, stream restart,
    /// disconnect, or full log is ignored, since it can miss changes.
    /// @returns false when the read was ignored.
    bool
    set(const std::vector<x::control::State<synnax::channel::Key>> &next,
        const Read &read) {
        if (!this->replace(next, read)) return false;
        this->notify();
        return true;
    }

    /// @brief replaces the mirror and opens the bus, for a snapshot that is current.
    void set(const std::vector<x::control::State<synnax::channel::Key>> &next) {
        this->set(next, this->begin_read());
    }

    /// @brief calls listener after each change of the mirror, on the thread that made
    /// the change. The listeners run under one lock, so a listener must not block, and
    /// must not call watch or unwatch.
    /// @returns the key to pass to unwatch.
    uint64_t watch(std::function<void()> listener) {
        std::lock_guard lock(this->listeners_mu);
        const auto key = this->next_listener++;
        this->listeners.emplace(key, std::move(listener));
        return key;
    }

    /// @brief stops calling the listener of key, and waits for a call in progress.
    void unwatch(const uint64_t key) {
        std::lock_guard lock(this->listeners_mu);
        this->listeners.erase(key);
    }

    /// @brief returns the state of channel, or nullopt when no subject controls it.
    [[nodiscard]] std::optional<x::control::State<synnax::channel::Key>>
    holder(const synnax::channel::Key channel) const {
        std::shared_lock lock(this->mu);
        const auto it = this->states.find(channel);
        if (it == this->states.end()) return std::nullopt;
        return it->second;
    }

private:
    /// @brief does the work of set, and returns false when the read was ignored.
    bool replace(
        const std::vector<x::control::State<synnax::channel::Key>> &next,
        const Read &read
    ) {
        std::lock_guard hold_lock(this->hold_mu);
        const bool current = read.gen == this->gen;
        if (current) {
            std::unique_lock lock(this->mu);
            this->connected = true;
            this->core.clear();
            for (const auto &state: next)
                this->core[state.resource] = filed(state);
            for (auto i = read.log_pos - this->log_base; i < this->log.size(); i++)
                this->apply_locked(this->log[i]);
            this->prune_closed_locked();
            this->predict_all_opened();
            this->recompute_all();
            // Under mu, so close_gate waits for a call that reaches a closing writer.
            this->signalled.clear();
            this->advanced.clear();
            this->connect_next_locked();
        }
        this->end_read_locked();
        if (!current) return false;
        this->mirror_stale = false;
        this->release_locked();
        this->mode = Mode::OPEN;
        return true;
    }

public:
    /// @brief keeps every frame that route gets until a read that begins after this
    /// call lands, because the mirror may be out of date. The frames still go to the
    /// Core. A bus that was never opened stays closed.
    void hold() {
        std::lock_guard lock(this->hold_mu);
        ++this->gen;
        if (this->mode == Mode::OPEN) this->mode = Mode::HOLDING;
    }

    /// @brief ends a hold whose read failed: publishes the held frames filtered against
    /// the last mirror, and opens the bus with it. A bus that was never opened stays
    /// closed. The mirror is stale until the next set.
    void release() {
        std::lock_guard lock(this->hold_mu);
        this->mirror_stale = true;
        if (this->mode == Mode::CLOSED) return;
        this->release_locked();
        this->mode = Mode::OPEN;
    }

    /// @returns true from a release until the next set.
    [[nodiscard]] bool stale() {
        std::lock_guard lock(this->hold_mu);
        return this->mirror_stale;
    }

    /// @brief closes the bus until the first set. Call it before the first read.
    void close() {
        std::lock_guard lock(this->hold_mu);
        this->held.clear();
        this->mode = Mode::CLOSED;
    }

    /// @brief publishes the channels of frame that subject may write. During a hold it
    /// keeps the frame instead, and before the first set it drops the frame.
    /// @returns whether the control state decided the channels of frame that subject
    /// may write, and those channels when they are not all of them. It decides none
    /// while subject waits for the Core to decide a tie.
    Routed route(
        const x::telem::Frame &frame,
        const x::control::Subject &subject,
        const Publish &publish
    ) {
        if (this->mode != Mode::OPEN || this->tied) {
            std::lock_guard lock(this->hold_mu);
            if (this->mode == Mode::HOLDING && this->held.size() >= MAX_HELD) {
                LOG(WARNING) << "[bus.writer] published " << this->held.size()
                             << " held frames with the last control state: the read "
                                "of control state is taking too long";
                this->release_locked();
                this->mode = Mode::OPEN;
            }
            if (this->mode == Mode::HOLDING) {
                this->held.push_back(
                    {frame.shallow_copy(), subject, publish, this->clock()}
                );
                return {};
            }
            if (this->mode == Mode::CLOSED) {
                LOG_EVERY_N(WARNING, 1000)
                    << "[bus.writer] dropped a frame from the bus for " << subject.name
                    << ": the control state was never read";
                return {};
            }
            if (this->ties.contains(subject.key)) {
                this->publish_locked(
                    {frame.shallow_copy(), subject, publish, this->clock()}
                );
                return {};
            }
        }
        x::telem::Frame filtered;
        {
            std::shared_lock lock(this->mu);
            if (this->all_authorized_locked(frame, subject)) {
                lock.unlock();
                publish(frame, std::nullopt);
                return {.checked = true};
            }
            filtered = this->filter_locked(frame, subject);
        }
        if (filtered.size() < frame.size())
            LOG_FIRST_N(WARNING, 10)
                << "[bus.writer] dropped " << frame.size() - filtered.size() << " of "
                << frame.size() << " channels from bus for " << subject.name
                << ": no authority. This is normal when another writer holds control.";
        // An empty frame without buffers, so this thread frees them, not the forwarder.
        if (filtered.empty()) return {.checked = true, .kept = x::telem::Frame()};
        publish(filtered, std::nullopt);
        return {.checked = true, .kept = std::move(filtered)};
    }

    /// @brief applies the control updates carried by a series from the control channel.
    void apply(const x::telem::Series &series) {
        if (series.data_type() != x::telem::JSON_T) {
            LOG(ERROR) << "[bus.authority] expected a JSON control state series, got "
                       << series.data_type();
            return;
        }
        for (const auto &json_str: series.strings()) {
            x::json::Parser parser(json_str);
            if (!parser.ok()) continue;
            auto update = x::control::Update<synnax::channel::Key>::parse(parser);
            if (parser.ok()) this->apply(update);
        }
    }

    /// @brief marks the Core as lost, so the local gates compete by the Core's rule
    /// until the next set. A holder outside the Driver stays until a gate with more
    /// authority takes its channel. The frames that wait for the Core to decide a tie
    /// drop. A read that began before this call is ignored.
    void disconnect() {
        bool changed = false;
        {
            std::lock_guard hold_lock(this->hold_mu);
            // A read that began before the loss must not mark the Core connected.
            ++this->gen;
            while (!this->ties.empty())
                this->drop_tie_locked(
                    std::string(this->ties.begin()->first),
                    CORE_LOST
                );
            std::unique_lock lock(this->mu);
            this->changed = false;
            this->connected = false;
            std::erase_if(this->core, [this](const auto &entry) {
                return this->closed.contains(entry.second.subject.key);
            });
            this->closed.clear();
            this->recompute_all();
            changed = this->changed;
        }
        if (changed) this->notify();
    }

    /// @brief records that the writer of subject opened on the Core with the newest
    /// authorities of its gate. While the Core is connected, the Core's holder then
    /// decides its channels, and its decreases and close wait for the Core's transfers.
    /// Safe to call before its gate opens.
    /// @param shared the channels of the writer that share control.
    void opened_on_core(
        const x::control::Subject &subject,
        const std::uint64_t writer,
        std::unordered_set<synnax::channel::Key> shared = {}
    ) {
        bool changed = false;
        {
            std::unique_lock lock(this->mu);
            this->changed = false;
            this->on_core.insert_or_assign(writer, std::move(shared));
            if (!this->owns(subject, writer)) return;
            const auto it = this->gates.find(subject.key);
            for (const auto &[channel, _]: it->second.authorities) {
                if (this->connected) {
                    // A holder record of this writer can be from before its decreases.
                    const auto held = this->core.find(channel);
                    if (held != this->core.end() &&
                        held->second.subject.key == subject.key)
                        this->core.erase(held);
                    this->predict_opened(channel);
                }
                this->recompute(channel);
            }
            this->advance_locked(subject.key);
            changed = this->changed;
        }
        if (changed) this->notify();
    }

    /// @brief records that the Core writer of subject closed, failed, or lost its
    /// stream, so the writer keeps the local rule until it opens on the Core again. Its
    /// frames that wait for the Core to decide a tie drop.
    void
    closed_on_core(const x::control::Subject &subject, const std::uint64_t writer) {
        bool changed = false;
        {
            std::lock_guard hold_lock(this->hold_mu);
            std::unique_lock lock(this->mu);
            this->changed = false;
            this->on_core.erase(writer);
            // A writer that a newer writer of its subject replaced decides nothing.
            if (this->gates.contains(subject.key) && !this->owns(subject, writer))
                return;
            this->drop_tie_locked(subject.key, CORE_LOST);
            // A writer that fails to reopen must not hold back the gates after it.
            this->advance_locked(subject.key);
            // A writer whose stream the set saw as open rejoins the reopen chain.
            if (this->connected && this->gates.contains(subject.key) &&
                !this->signalled.contains(subject.key) && !this->chain_waits_locked())
                this->connect_next_locked();
            const auto it = this->gates.find(subject.key);
            if (it == this->gates.end()) return;
            for (const auto &[channel, _]: it->second.authorities)
                this->recompute(channel);
            changed = this->changed;
        }
        if (changed) this->notify();
    }

    /// @returns an id for the gate calls of one local writer.
    [[nodiscard]] std::uint64_t writer_id() { return this->next_writer++; }

    /// @brief opens a gate for a local writer with the authorities it opens with, one
    /// for all channels or one per channel. An empty list means absolute authority. A
    /// writer takes the gate of an earlier writer of its subject, as a reconfigured
    /// task does.
    /// @param on_connect called at most once per set that marks the Core connected,
    /// once the earlier gates opened on the Core, until the gate closes. A writer open
    /// at the set gets it when its Core writer closes. It returns false when the writer
    /// cannot reopen, so the next gate goes at once. It runs under the lock of the
    /// States, so it must not call them.
    void open_gate(
        const x::control::Subject &subject,
        const std::uint64_t writer,
        const std::vector<synnax::channel::Key> &channels,
        const std::vector<x::control::Authority> &authorities,
        std::function<bool()> on_connect = nullptr
    ) {
        bool changed = false;
        {
            std::lock_guard hold_lock(this->hold_mu);
            std::unique_lock lock(this->mu);
            this->changed = false;
            this->drop_tie_locked(subject.key, "a new writer replaced its writer");
            auto &g = this->gates[subject.key];
            const auto replaced = std::move(g.authorities);
            g = Gate{
                .subject = subject,
                .order = this->next_order++,
                .writer = writer,
                .on_connect = std::move(on_connect),
            };
            this->signalled.erase(subject.key);
            this->advanced.erase(subject.key);
            this->set_authority_locked(subject, channels, authorities);
            for (const auto &[channel, _]: replaced)
                this->recompute(channel);
            changed = this->changed;
        }
        if (changed) this->notify();
    }

    /// @brief sets the authority of writer on channel. A higher authority than the
    /// holder's takes the channel at once. A decrease of a writer open on the connected
    /// Core waits for the Core's transfer. Opens a gate for writer when subject has
    /// none, and does nothing when another writer owns it. A change of authority drops
    /// the frames that wait for an earlier tie on its channel.
    /// @returns the channels where a raise ties with another writer, so the frames of
    /// subject wait there until settle.
    Tied set_authority(
        const x::control::Subject &subject,
        const std::uint64_t writer,
        const synnax::channel::Key channel,
        const x::control::Authority authority
    ) {
        return this->set_authority(
            subject,
            writer,
            std::vector{channel},
            std::vector{authority}
        );
    }

    /// @brief sets the authority of writer on each channel, as the single channel form
    /// does: authorities[0] on all when it holds one, else the one at the same index.
    Tied set_authority(
        const x::control::Subject &subject,
        const std::uint64_t writer,
        const std::vector<synnax::channel::Key> &channels,
        const std::vector<x::control::Authority> &authorities
    ) {
        bool changed = false;
        Tied out;
        {
            std::lock_guard hold_lock(this->hold_mu);
            std::unique_lock lock(this->mu);
            this->changed = false;
            const auto [it, added] = this->gates.try_emplace(subject.key);
            if (added)
                it->second = Gate{
                    .subject = subject,
                    .order = this->next_order++,
                    .writer = writer,
                };
            else if (it->second.writer != writer)
                return out;
            out = this->set_authority_locked(subject, channels, authorities);
            changed = this->changed;
        }
        if (changed) this->notify();
        return out;
    }

    /// @brief ends the wait of the tie with id by the decision of the Core: publishes
    /// the held frames of each channel that subject holds, in order, and drops those of
    /// each channel that another writer holds. A channel with no holder goes on
    /// waiting. Does nothing for a channel whose wait ended.
    /// @param holders the holders that the Core gave after it applied the raise.
    void settle(
        const x::control::Subject &subject,
        const std::uint64_t id,
        const std::vector<x::control::State<synnax::channel::Key>> &holders
    ) {
        bool changed = false;
        {
            std::lock_guard hold_lock(this->hold_mu);
            const auto tie = this->ties.find(subject.key);
            if (tie == this->ties.end()) return;
            std::unordered_set<synnax::channel::Key> won, lost, expired;
            {
                std::unique_lock lock(this->mu);
                this->changed = false;
                for (const auto &[channel, wait]: tie->second.waits) {
                    if (wait.id != id) continue;
                    const auto holder = std::ranges::find_if(
                        holders,
                        [channel](const State &state) {
                            return state.resource == channel;
                        }
                    );
                    if (holder == holders.end()) continue;
                    if (filed(*holder).subject.key != subject.key) {
                        lost.insert(channel);
                        continue;
                    }
                    (this->late(wait) ? expired : won).insert(channel);
                    this->core[channel] = filed(*holder);
                    this->recompute(channel);
                }
                changed = this->changed;
            }
            this->end_waits_locked(subject.key, won, true);
            this->end_waits_locked(subject.key, expired, false, LATE);
            this->end_waits_locked(
                subject.key,
                lost,
                false,
                "another writer with the same authority keeps control"
            );
        }
        if (changed) this->notify();
    }

    /// @brief closes the gate of a local writer. Each channel it held goes to the next
    /// holder, except that a writer open on the connected Core keeps its channels until
    /// the Core's transfers arrive. The frames that wait for the Core to decide a tie
    /// drop. Does nothing unless writer owns the gate.
    void close_gate(const x::control::Subject &subject, const std::uint64_t writer) {
        bool changed = false;
        {
            std::lock_guard hold_lock(this->hold_mu);
            std::unique_lock lock(this->mu);
            this->changed = false;
            if (!this->owns(subject, writer)) return;
            this->drop_tie_locked(subject.key, "the writer closed");
            const auto it = this->gates.find(subject.key);
            const auto channels = it->second.authorities;
            const bool waits = this->decided_by_core(subject.key);
            this->gates.erase(it);
            this->advance_locked(subject.key);
            if (waits) {
                this->closed.insert(subject.key);
                return;
            }
            for (const auto &[channel, _]: channels) {
                const auto held = this->core.find(channel);
                if (held != this->core.end() && held->second.subject.key == subject.key)
                    this->core.erase(held);
                this->recompute(channel);
            }
            changed = this->changed;
        }
        if (changed) this->notify();
    }

    /// @returns the keys that subject may write: the ones that it holds or writes
    /// beside the holder, and the ones with no authority state.
    [[nodiscard]] std::vector<synnax::channel::Key> writable(
        const x::control::Subject &subject,
        const std::vector<synnax::channel::Key> &keys
    ) const {
        std::shared_lock lock(this->mu);
        Access access(*this, subject);
        std::vector<synnax::channel::Key> out;
        for (const auto key: keys)
            if (access.may_write(key)) out.push_back(key);
        return out;
    }

    /// @brief filters a frame, keeping only the channels that subject may write, as
    /// writable gives them. Series are shallow copied (shared_ptr refcount bump), not
    /// deep-copied.
    x::telem::Frame
    filter(const x::telem::Frame &frame, const x::control::Subject &subject) const {
        std::shared_lock lock(this->mu);
        return this->filter_locked(frame, subject);
    }

    /// @brief returns true if subject may write every channel in the frame. Used as a
    /// fast path to avoid deep copying when the writer is fully authorized.
    bool all_authorized(
        const x::telem::Frame &frame,
        const x::control::Subject &subject
    ) const {
        std::shared_lock lock(this->mu);
        return this->all_authorized_locked(frame, subject);
    }

    /// @brief checks if subject may write a specific channel.
    bool
    is_authorized(synnax::channel::Key key, const x::control::Subject &subject) const {
        std::shared_lock lock(this->mu);
        return Access(*this, subject).may_write(key);
    }
};
}
