#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from dataclasses import dataclass
from itertools import product
from string import Template

import synnax as sy
from framework.utils import create_indexed_pair, create_virtual_channels, hold
from tests.arc.arc import ArcCase

# The exported sequence calls one that the module keeps private.
LIBRARY_SOURCE = """
offset f32 := 5

sequence send(out chan f32, value f32) {
    stage write {
        value + offset -> out
    }
}

export sequence relay(out chan f32, value f32, ready chan bool) {
    stage wait {
        true -> ready
        pb_mod_go => send(out, value)
    }
}

export stage hold(out chan f32, value f32) {
    value + offset -> out
}
"""

# No flow calls the sequence, and it starts a sequence that has no steps.
UNCALLED_SOURCE = """
sequence empty {}

export sequence drain(valve chan bool) {
    stage open {
        true -> valve
        pb_mod_go => empty
    }
}
"""

# A channel parameter has a default value, in a sequence and in a stage.
CHANNEL_DEFAULT_SOURCES = {
    "sequence": """
export sequence hold(valve chan bool = false) {
    stage open {
        true -> valve
    }
}
""",
    "stage": """
export stage hold(valve chan bool = false) {
    true -> valve
}
""",
}


def _marks(kind: str, out: str) -> str:
    """Returns the braces of a stage or sequence that marks out when it starts."""
    if kind == "stage":
        return f"{{\n    true -> {out}\n}}"
    return f"{{\n    stage run {{\n        true -> {out}\n    }}\n}}"


@dataclass(frozen=True)
class Exit:
    """One line of a stage or sequence that names a top-level stage or sequence."""

    kind: str
    form: str
    holder: str

    @property
    def channel(self) -> str:
        """The channel that the named body marks when it starts."""
        return f"pb_x_{self.kind}_{self.form}_{self.holder}"

    @property
    def alive(self) -> str:
        """The channel that the holder writes the probe to while it runs."""
        return f"{self.channel}_alive"

    @property
    def body(self) -> str:
        """The name of the body with no parameters that this line names."""
        return self.channel.removeprefix("pb_")

    @property
    def source(self) -> str:
        """The holder, and the flow that starts it."""
        target = {
            "named": self.body,
            "call": f"mark_{self.kind}({self.channel})",
        }[self.form]
        lines = f"pb_exit_probe -> {self.alive}\npb_exit_go => {target}"
        holder = f"{self.body}_holder"
        if self.holder == "stage":
            text = f"stage {holder} {{\n{lines}\n}}"
        else:
            text = f"sequence {holder} {{\nstage run {{\n{lines}\n}}\n}}"
        return f"{text}\npb_start => {holder}"


EXITS = [
    Exit(*vector)
    for vector in product(
        ("stage", "sequence"),
        ("named", "call"),
        ("stage", "sequence"),
    )
]


def _exits_source() -> str:
    """Returns the Arc source that holds each exit."""
    parts = [
        "stage mark_stage(out chan bool) " + _marks("stage", "out"),
        "sequence mark_sequence(out chan bool) " + _marks("sequence", "out"),
    ]
    parts += [
        f"{line.kind} {line.body} {_marks(line.kind, line.channel)}"
        for line in EXITS
        if line.form == "named"
    ]
    parts += [line.source for line in EXITS]
    return "\n".join(parts)


# pb_start starts every instance, and each instance marks its readiness on entry.
AUTOMATION_SOURCE = Template("""
import $library
import control
import time

authority 200

// ──── two instances ────
sequence fill(
    limit f32,
    level chan f32,
    valve chan bool,
    echo chan f32,
    ready chan bool
) {
    stage open {
        level + limit -> echo
        true -> valve
        true -> ready
        level > limit => next
    }
    stage close {
        false -> valve
    }
}
pb_start => fill(
    limit=10,
    level=pb_fill_level_a,
    valve=pb_fill_valve_a,
    echo=pb_fill_echo_a,
    ready=pb_fill_ready_a
)
pb_start => fill(
    limit=20,
    level=pb_fill_level_b,
    valve=pb_fill_valve_b,
    echo=pb_fill_echo_b,
    ready=pb_fill_ready_b
)

// ──── defaults and names ────
sequence set(out chan f32, value f32 = 7.5) {
    stage write {
        value -> out
    }
}
pb_start => set(out=pb_set_default)
pb_start => set(value=-2.5, out=pb_set_named)

// ──── top-level constant and alias ────
threshold f32 := 5
sink := pb_set_const
pb_start => set(sink, threshold)

// ──── top-level stage ────
stage mark(out chan bool) {
    true -> out
}
pb_start => mark(pb_mark_a)
pb_start => mark(pb_mark_b)

// ──── variables and expressions ────
sequence scale(
    src chan f32,
    gain f32,
    id i64,
    out chan f32,
    text chan str,
    ready chan bool
) {
    doubled := src * 2
    stage run {
        true -> ready
        doubled + gain -> out
        f"id {id}" -> text
    }
}
pb_start => scale(pb_scale_src, 1, 1, pb_scale_a, pb_text_a, pb_scale_ready_a)
pb_start => scale(pb_scale_src, 10, 2, pb_scale_b, pb_text_b, pb_scale_ready_b)

// ──── function input ────
func add(offset f32) {value f32} f32 {
    return value + offset
}
sequence shift(offset f32, src chan f32, out chan f32, ready chan bool) {
    stage run {
        true -> ready
        src -> add(offset=offset) -> out
    }
}
pb_start => shift(1, pb_shift_src, pb_shift_a, pb_shift_ready_a)
pb_start => shift(100, pb_shift_src, pb_shift_b, pb_shift_ready_b)

// ──── call from an instance ────
sequence pulse(valve chan bool) {
    stage on {
        true -> valve
        pb_stop => safe
    }
}
sequence arm(valve chan bool, ready chan bool) {
    stage wait {
        true -> ready
        pb_go => pulse(valve)
    }
}
sequence safe {
    stage all {
        true -> pb_safe
    }
}
pb_start => arm(pb_pulse_a, pb_arm_ready_a)
pb_start => arm(pb_pulse_b, pb_arm_ready_b)

// ──── anonymous body ────
sequence watch(level chan f32, out chan bool, ready chan bool) {
    stage armed {
        true -> ready
        level > 5 => inline stage {
            true -> out
        }
    }
}
pb_start => watch(pb_watch_level_a, pb_watch_a, pb_watch_ready_a)
pb_start => watch(pb_watch_level_b, pb_watch_b, pb_watch_ready_b)

// ──── variable and expression arguments ────
sequence lift(base f32, src chan f32, out chan f32, ready chan bool) {
    stage run {
        true -> ready
        src + base -> out
    }
}
sequence lift_variable {
    amount f32 := 1
    stage wait {
        10 -> amount
        true -> pb_live_armed_a
        pb_live_go => lift(amount, pb_live_src, pb_live_a, pb_live_ready_a)
    }
}
sequence lift_expression {
    amount f32 := 1
    stage wait {
        10 -> amount
        true -> pb_live_armed_b
        pb_live_go => lift(amount * 2, pb_live_src, pb_live_b, pb_live_ready_b)
    }
}
computed f32 := 2.5 * 2.0
pb_start => lift_variable
pb_start => lift_expression
pb_start => lift(computed, pb_live_src, pb_live_c, pb_live_ready_c)

// ──── reassigned variable ────
sequence rescale_seq(src chan f32, gain f32, out chan f32, ready chan bool) {
    x := src * gain
    stage first {
        true -> ready
        x -> out
        pb_rescale_go => next
    }
    stage second {
        x = src * gain * 2
        false -> ready
        x -> out
    }
}
stage rescale_stage(src chan f32, gain f32, out chan f32, ready chan bool) {
    x := src * gain
    x = src * gain * 2
    true -> ready
    x -> out
}
pb_start => rescale_seq(
    pb_rescale_src,
    3,
    pb_rescale_seq_a,
    pb_rescale_seq_ready_a
)
pb_start => rescale_seq(
    pb_rescale_src,
    5,
    pb_rescale_seq_b,
    pb_rescale_seq_ready_b
)
pb_start => rescale_stage(
    pb_rescale_src,
    3,
    pb_rescale_stage_a,
    pb_rescale_stage_ready_a
)
pb_start => rescale_stage(
    pb_rescale_src,
    5,
    pb_rescale_stage_b,
    pb_rescale_stage_ready_b
)

// ──── parameter with a unit ────
func long(x i64 ns) {tick bool} bool {
    return x > 1s
}
sequence unit_seq(d i64 ms, out chan bool, ready chan bool) {
    stage run {
        true -> ready
        pb_unit_go -> long(x=d) -> out
    }
}
stage unit_stage(d i64 ms, out chan bool, ready chan bool) {
    true -> ready
    pb_unit_go -> long(x=d) -> out
}
pb_start => unit_seq(2s, pb_unit_seq, pb_unit_seq_ready)
pb_start => unit_stage(2s, pb_unit_stage, pb_unit_stage_ready)

// ──── wait for a parameter ────
sequence wait_seq(d i64 ms, out chan bool, ready chan bool) {
    stage hold {
        true -> ready
        time.wait(duration=d) => next
    }
    stage open {
        true -> out
    }
}
stage wait_open(out chan bool) {
    true -> out
}
stage wait_stage(d i64 ms, out chan bool, ready chan bool) {
    true -> ready
    time.wait(duration=d) => wait_open(out)
}
pb_start => wait_seq(1s, pb_wait_seq_end, pb_wait_seq_begin)
pb_start => wait_stage(1s, pb_wait_stage_end, pb_wait_stage_begin)

// ──── module ────
pb_start => $library.relay(pb_mod_a, 1, pb_mod_ready_a)
pb_start => $library.relay(pb_mod_b, 2, pb_mod_ready_b)
pb_start => $library.hold(pb_mod_hold_a, 3)
pb_start => $library.hold(pb_mod_hold_b, 4)

// ──── authority ────
stage take_stage(level u8, low chan bool, high chan bool, other chan bool) {
    control.set_authority(value=level, channel=low)
    control.set_authority(value=level, channel=high)
    true -> low
    true -> high
    true -> other
}
sequence take_seq(level u8, low chan bool, high chan bool, other chan bool) {
    stage run {
        control.set_authority(value=level, channel=low)
        control.set_authority(value=level, channel=high)
        true -> low
        true -> high
        true -> other
    }
}
pb_auth_go => take_stage(
    230,
    pb_auth_stage_low_a,
    pb_auth_stage_high_a,
    pb_auth_stage_other_a
)
pb_auth_go => take_stage(
    250,
    pb_auth_stage_low_b,
    pb_auth_stage_high_b,
    pb_auth_stage_other_b
)
pb_auth_go => take_seq(
    230,
    pb_auth_seq_low_a,
    pb_auth_seq_high_a,
    pb_auth_seq_other_a
)
pb_auth_go => take_seq(
    250,
    pb_auth_seq_low_b,
    pb_auth_seq_high_b,
    pb_auth_seq_other_b
)

// ──── copies at the top level ────
stage note_stage {
    true -> pb_copy_stage
}
sequence note_sequence {
    stage run {
        true -> pb_copy_sequence
    }
}
pb_copy_a => note_stage
pb_copy_b => note_stage
pb_copy_a => note_sequence
pb_copy_b => note_sequence

// ──── a line that names its own body ────
sequence again_seq(valve chan bool, count chan bool) {
    stage open {
        true -> count
        true -> valve
        pb_again_go => next
    }
    stage close {
        false -> valve
        pb_again_back => again_seq(valve, count)
    }
}
stage again_stage(count chan bool) {
    true -> count
    pb_again_back => again_stage(count)
}
pb_start => again_seq(pb_again_valve, pb_again_seq)
pb_start => again_stage(pb_again_stage)

// ──── two bodies that name each other ────
sequence loop_main {
    stage press {
        true -> pb_loop_valve
        pb_loop_abort => loop_abort
    }
}
stage loop_abort {
    false -> pb_loop_valve
    pb_loop_restart => loop_main
}
pb_start => loop_main

// ──── arguments of an inline call ────
stage follow {
    amount f32 := 10
    pb_follow_amount -> amount
    amount -> pb_follow_seen
    inline fill(
        limit=amount,
        level=pb_follow_level,
        valve=pb_follow_valve_a,
        echo=pb_follow_echo_a,
        ready=pb_follow_ready_a
    )
    inline fill(
        limit=amount * 2,
        level=pb_follow_level,
        valve=pb_follow_valve_b,
        echo=pb_follow_echo_b,
        ready=pb_follow_ready_b
    )
}
pb_start => follow

// ──── exit to a named body ────
$exits

// ──── start by a variable ────
tank_a := fill(10, pb_tank_level, pb_tank_valve_a, pb_tank_echo_a, pb_tank_ready_a)
tank_b := fill(20, pb_tank_level, pb_tank_valve_b, pb_tank_echo_b, pb_tank_ready_b)
pb_tank_go_a => tank_a
pb_tank_go_b => tank_b

// ──── start at a stage of a sequence ────
sequence route(
    base f32,
    src chan f32,
    loading chan bool,
    seen chan f32,
    kept chan f32,
    out chan f32
) {
    held f32 := 0
    stage load {
        true -> loading
        src -> held
        held -> seen
    }
    stage send {
        false -> loading
        held -> kept
        src + base -> out
    }
}
route_run := route(
    10,
    pb_route_src,
    pb_route_run_loading,
    pb_route_run_seen,
    pb_route_run_kept,
    pb_route_run_out
)
route_stop := route(
    20,
    pb_route_src,
    pb_route_stop_loading,
    pb_route_stop_seen,
    pb_route_stop_kept,
    pb_route_stop_out
)
pb_start => route_run
pb_route_go => route_run.send
pb_route_go => route_stop.send

// ──── go to any stage of a sequence ────
sequence tour(at chan f32, entries chan bool) {
    stage one {
        1 -> at
        true -> entries
    }
    stage two {
        2 -> at
        true -> entries
    }
    stage three {
        3 -> at
        true -> entries
    }
}
tour_a := tour(pb_tour_at, pb_tour_entries)
pb_start => tour_a
pb_tour_one => tour_a.one
pb_tour_two => tour_a.two
pb_tour_three => tour_a.three

// ──── start at a member of a stage ────
stage monitor(
    offset f32,
    level chan f32,
    echo chan f32,
    pressure_starts chan bool,
    temp_starts chan bool
) {
    level + offset -> echo
    stage pressure {
        true -> pressure_starts
    }
    stage temp {
        true -> temp_starts
    }
}
mon_run := monitor(
    100,
    pb_mon_level,
    pb_mon_run_echo,
    pb_mon_run_pressure,
    pb_mon_run_temp
)
mon_stop := monitor(
    200,
    pb_mon_level,
    pb_mon_stop_echo,
    pb_mon_stop_pressure,
    pb_mon_stop_temp
)
pb_start => mon_run
pb_mon_go => mon_run.pressure
pb_mon_go => mon_stop.pressure
pb_mon_all => mon_stop

// ──── restart of a member that ended ────
stage station(level chan f32, echo chan f32, valve chan bool, seen chan f32) {
    level -> echo
    sequence purge {
        stage open {
            true -> valve
            level > 5 => next
        }
        stage close {
            false -> valve
            level -> seen
            level > 8 => next
        }
    }
}
station_a := station(pb_purge_level, pb_purge_echo, pb_purge_valve, pb_purge_seen)
pb_start => station_a
pb_purge_again => station_a.purge

// ──── inline with a variable ────
sequence dose(limit f32, level chan f32, opened chan bool, at chan f32) {
    stage open {
        true -> opened
        1 -> at
        level > limit => next
    }
    stage close {
        2 -> at
    }
}
dose_top := dose(10, pb_inl_level, pb_inl_top_opened, pb_inl_top_at)
dose_end := dose(10, pb_inl_level, pb_inl_end_opened, pb_inl_end_at)
stage inl_top {
    inline dose_top
}
stage inl_end {
    inline dose_end.close
}
pb_inl_go => inl_top
pb_inl_go => inl_end

// ──── inline with a member of a stage ────
mon_inl := monitor(
    300,
    pb_mon_level,
    pb_mon_inl_echo,
    pb_mon_inl_pressure,
    pb_mon_inl_temp
)
stage inl_mon {
    inline mon_inl.pressure
}
pb_inl_go => inl_mon

// ──── a variable that a stage declares ────
stage own_holder {
    pb_own_level -> pb_own_alive
    own_dose := dose(10, pb_own_level, pb_own_opened, pb_own_at)
    pb_own_go => own_dose
}
pb_start => own_holder

// ──── a line before the declaration of its variable ────
pb_start => early_holder
early_dose := dose(10, pb_early_level, pb_early_opened, pb_early_at)
stage early_holder {
    pb_early_go => early_dose
}

// ──── a line in chain_first that starts chain_dose, declared after it ────
chain_first := chain_starter
chain_dose := dose(10, pb_chain_level, pb_chain_opened, pb_chain_at)
sequence chain_starter {
    stage wait {
        pb_chain_go => chain_dose
    }
}
pb_start => chain_first

// ──── a line in redo_dose that starts redo_dose again ────
redo_dose := redo(pb_redo_level, pb_redo_at)
sequence redo(level chan f32, at chan f32) {
    stage open {
        1 -> at
        level > 10 => next
    }
    stage close {
        2 -> at
        pb_redo_go => redo_dose
    }
}
pb_start => redo_dose

// ──── a line in self_mon that starts a member of self_mon again ────
self_mon := self_watch
stage self_watch {
    pb_self_level -> pb_self_alive
    sequence count {
        stage low {
            1 -> pb_self_at
            pb_self_level > 10 => next
        }
        stage high {
            2 -> pb_self_at
        }
    }
    pb_self_go => self_mon.count
}
pb_start => self_mon

// ──── two stages of twin_main that each declare a variable p ────
sequence twin_main {
    stage one {
        p := dose(10, pb_twin_level, pb_twin_opened_a, pb_twin_at_a)
        pb_twin_go => p
    }
    stage two {
        p := dose(10, pb_twin_level, pb_twin_opened_b, pb_twin_at_b)
        pb_twin_go => p
    }
}
pb_start => twin_main

// ──── a line in a member of sib_mon that starts a second member ────
sib_mon := sib_watch
stage sib_watch {
    sequence count {
        stage low {
            1 -> pb_sib_at
            pb_sib_level > 10 => next
        }
        stage high {
            2 -> pb_sib_at
        }
    }
    stage other {
        pb_sib_go => sib_mon.count
    }
}
pb_start => sib_mon

// ──── a line in a later stage of back_seq that starts a member of hold ────
back_seq := back_outer
sequence back_outer {
    stage hold {
        sequence count {
            stage low {
                1 -> pb_back_at
                pb_back_level > 10 => next
            }
            stage high {
                2 -> pb_back_at
            }
        }
        pb_back_next => next
    }
    stage finish {
        3 -> pb_back_at
        pb_back_go => back_seq.hold.count
    }
}
pb_start => back_seq

// ──── a line in away_wait that starts a stage of away_dose, which exits to it ────
away_dose := away_cycle
sequence away_cycle {
    stage open {
        1 -> pb_away_at
        pb_away_next => away_wait
    }
    stage close {
        2 -> pb_away_at
    }
}
sequence away_wait {
    stage wait {
        3 -> pb_away_at
        pb_away_go => away_dose.close
    }
}
pb_start => away_dose

// ──── two variables whose sequences start each other ────
ping_var := ping
pong_var := pong
sequence ping {
    stage wait {
        1 -> pb_ping_at
        pb_ping_go => pong_var
    }
}
sequence pong {
    stage wait {
        2 -> pb_ping_at
        pb_pong_go => ping_var
    }
}
pb_start => ping_var

// ──── a stage of the caller as an argument ────
stage arg_watch(level chan f32, target stage) {
    level > 10 => target
}
sequence arg_main {
    stage press {
        1 -> pb_arg_step_at
        inline arg_watch(pb_arg_step_level, vent)
    }
    stage vent {
        2 -> pb_arg_step_at
    }
}
pb_start => arg_main

// ──── a call of a sequence as an argument ────
sequence arg_cycle(at chan f32, level chan f32, echo chan f32) {
    stage low {
        1 -> at
        level -> echo
        level > 10 => next
    }
    stage high {
        2 -> at
    }
}
stage arg_skip(go chan bool, alive chan f32, run sequence) {
    pb_arg_probe -> alive
    go => run.high
}
pb_start => arg_skip(
    pb_arg_own_go_a,
    pb_arg_own_alive_a,
    arg_cycle(pb_arg_own_at_a, pb_arg_own_level, pb_arg_own_echo_a)
)
pb_start => arg_skip(
    pb_arg_own_go_b,
    pb_arg_own_alive_b,
    arg_cycle(pb_arg_own_at_b, pb_arg_own_level, pb_arg_own_echo_b)
)

// ──── a variable as an argument ────
arg_var := arg_cycle(pb_arg_var_at, pb_arg_var_level, pb_arg_var_echo)
pb_start => arg_var
pb_start => arg_skip(pb_arg_var_go, pb_arg_var_alive, arg_var)

// ──── a sequence by its name as an argument ────
sequence arg_named {
    stage low {
        1 -> pb_arg_named_at
        pb_arg_named_level > 10 => next
    }
    stage high {
        2 -> pb_arg_named_at
    }
}
stage arg_start(go chan bool, run sequence) {
    go => run
}
pb_start => arg_start(pb_arg_named_go, arg_named)

// ──── inline of a parameter ────
stage arg_inline(run sequence) {
    inline run
}
stage arg_inline_high(run sequence) {
    inline run.high
}
arg_inl := arg_cycle(pb_arg_inl_top_at, pb_arg_inl_level, pb_arg_inl_top_echo)
pb_arg_inl_go => arg_inline(arg_inl)
pb_arg_inl_go => arg_inline_high(
    arg_cycle(pb_arg_inl_end_at, pb_arg_inl_level, pb_arg_inl_end_echo)
)

// ──── a parameter as an argument ────
stage arg_outer(go chan bool, run sequence) {
    inline arg_start(go, run)
}
pb_start => arg_outer(
    pb_arg_pass_go,
    arg_cycle(pb_arg_pass_at, pb_arg_pass_level, pb_arg_pass_echo)
)
""")

BOOL = sy.DataType.BOOLEAN
F32 = sy.DataType.FLOAT32
STR = sy.DataType.STRING

# The case writes these channels, and the automation reads them.
INPUTS: dict[str, sy.DataType] = {
    "pb_start": BOOL,
    "pb_fill_level_a": F32,
    "pb_fill_level_b": F32,
    "pb_scale_src": F32,
    "pb_shift_src": F32,
    "pb_go": BOOL,
    "pb_stop": BOOL,
    "pb_watch_level_a": F32,
    "pb_watch_level_b": F32,
    "pb_live_go": BOOL,
    "pb_live_src": F32,
    "pb_mod_go": BOOL,
    "pb_auth_go": BOOL,
    "pb_unit_go": BOOL,
    "pb_rescale_src": F32,
    "pb_rescale_go": BOOL,
    "pb_copy_a": BOOL,
    "pb_copy_b": BOOL,
    "pb_follow_amount": F32,
    "pb_follow_level": F32,
    "pb_exit_go": BOOL,
    "pb_exit_probe": F32,
    "pb_again_go": BOOL,
    "pb_again_back": BOOL,
    "pb_loop_abort": BOOL,
    "pb_loop_restart": BOOL,
    "pb_tank_go_a": BOOL,
    "pb_tank_go_b": BOOL,
    "pb_tank_level": F32,
    "pb_route_go": BOOL,
    "pb_route_src": F32,
    "pb_tour_one": BOOL,
    "pb_tour_two": BOOL,
    "pb_tour_three": BOOL,
    "pb_mon_go": BOOL,
    "pb_mon_all": BOOL,
    "pb_mon_level": F32,
    "pb_purge_level": F32,
    "pb_purge_again": BOOL,
    "pb_inl_go": BOOL,
    "pb_inl_level": F32,
    "pb_own_go": BOOL,
    "pb_own_level": F32,
    "pb_early_go": BOOL,
    "pb_early_level": F32,
    "pb_chain_go": BOOL,
    "pb_chain_level": F32,
    "pb_redo_go": BOOL,
    "pb_redo_level": F32,
    "pb_self_go": BOOL,
    "pb_self_level": F32,
    "pb_twin_go": BOOL,
    "pb_twin_level": F32,
    "pb_sib_go": BOOL,
    "pb_sib_level": F32,
    "pb_back_go": BOOL,
    "pb_back_next": BOOL,
    "pb_back_level": F32,
    "pb_away_go": BOOL,
    "pb_away_next": BOOL,
    "pb_ping_go": BOOL,
    "pb_pong_go": BOOL,
    "pb_arg_step_level": F32,
    "pb_arg_probe": F32,
    "pb_arg_own_go_a": BOOL,
    "pb_arg_own_go_b": BOOL,
    "pb_arg_own_level": F32,
    "pb_arg_var_go": BOOL,
    "pb_arg_var_level": F32,
    "pb_arg_named_go": BOOL,
    "pb_arg_named_level": F32,
    "pb_arg_inl_go": BOOL,
    "pb_arg_inl_level": F32,
    "pb_arg_pass_go": BOOL,
    "pb_arg_pass_level": F32,
}

# The automation writes these channels, and the case reads them.
OUTPUTS: dict[str, sy.DataType] = {
    "pb_fill_ready_a": BOOL,
    "pb_fill_ready_b": BOOL,
    "pb_fill_valve_a": BOOL,
    "pb_fill_valve_b": BOOL,
    "pb_fill_echo_a": F32,
    "pb_fill_echo_b": F32,
    "pb_set_default": F32,
    "pb_set_named": F32,
    "pb_set_const": F32,
    "pb_mark_a": BOOL,
    "pb_mark_b": BOOL,
    "pb_scale_ready_a": BOOL,
    "pb_scale_ready_b": BOOL,
    "pb_scale_a": F32,
    "pb_scale_b": F32,
    "pb_text_a": STR,
    "pb_text_b": STR,
    "pb_shift_ready_a": BOOL,
    "pb_shift_ready_b": BOOL,
    "pb_shift_a": F32,
    "pb_shift_b": F32,
    "pb_arm_ready_a": BOOL,
    "pb_arm_ready_b": BOOL,
    "pb_pulse_a": BOOL,
    "pb_pulse_b": BOOL,
    "pb_safe": BOOL,
    "pb_watch_ready_a": BOOL,
    "pb_watch_ready_b": BOOL,
    "pb_watch_a": BOOL,
    "pb_watch_b": BOOL,
    "pb_live_armed_a": BOOL,
    "pb_live_armed_b": BOOL,
    "pb_live_ready_a": BOOL,
    "pb_live_ready_b": BOOL,
    "pb_live_ready_c": BOOL,
    "pb_live_a": F32,
    "pb_live_b": F32,
    "pb_live_c": F32,
    "pb_rescale_seq_ready_a": BOOL,
    "pb_rescale_seq_ready_b": BOOL,
    "pb_rescale_stage_ready_a": BOOL,
    "pb_rescale_stage_ready_b": BOOL,
    "pb_rescale_seq_a": F32,
    "pb_rescale_seq_b": F32,
    "pb_rescale_stage_a": F32,
    "pb_rescale_stage_b": F32,
    "pb_unit_seq_ready": BOOL,
    "pb_unit_stage_ready": BOOL,
    "pb_unit_seq": BOOL,
    "pb_unit_stage": BOOL,
    "pb_mod_ready_a": BOOL,
    "pb_mod_ready_b": BOOL,
    "pb_mod_a": F32,
    "pb_mod_b": F32,
    "pb_mod_hold_a": F32,
    "pb_mod_hold_b": F32,
    "pb_follow_ready_a": BOOL,
    "pb_follow_ready_b": BOOL,
    "pb_follow_valve_a": BOOL,
    "pb_follow_valve_b": BOOL,
    "pb_follow_echo_a": F32,
    "pb_follow_echo_b": F32,
    "pb_follow_seen": F32,
    "pb_again_valve": BOOL,
    "pb_loop_valve": BOOL,
    "pb_tank_ready_a": BOOL,
    "pb_tank_ready_b": BOOL,
    "pb_tank_valve_a": BOOL,
    "pb_tank_valve_b": BOOL,
    "pb_tank_echo_a": F32,
    "pb_tank_echo_b": F32,
    "pb_route_run_loading": BOOL,
    "pb_route_stop_loading": BOOL,
    "pb_route_run_seen": F32,
    "pb_route_stop_seen": F32,
    "pb_route_run_kept": F32,
    "pb_route_stop_kept": F32,
    "pb_route_run_out": F32,
    "pb_route_stop_out": F32,
    "pb_tour_at": F32,
    "pb_mon_run_echo": F32,
    "pb_mon_stop_echo": F32,
    "pb_purge_echo": F32,
    "pb_purge_valve": BOOL,
    "pb_purge_seen": F32,
    "pb_inl_top_opened": BOOL,
    "pb_inl_top_at": F32,
    "pb_inl_end_opened": BOOL,
    "pb_inl_end_at": F32,
    "pb_mon_inl_echo": F32,
    "pb_own_alive": F32,
    "pb_own_opened": BOOL,
    "pb_own_at": F32,
    "pb_early_opened": BOOL,
    "pb_early_at": F32,
    "pb_chain_opened": BOOL,
    "pb_chain_at": F32,
    "pb_redo_at": F32,
    "pb_self_alive": F32,
    "pb_self_at": F32,
    "pb_twin_opened_a": BOOL,
    "pb_twin_at_a": F32,
    "pb_twin_opened_b": BOOL,
    "pb_twin_at_b": F32,
    "pb_sib_at": F32,
    "pb_back_at": F32,
    "pb_away_at": F32,
    "pb_ping_at": F32,
    "pb_arg_step_at": F32,
    "pb_arg_own_alive_a": F32,
    "pb_arg_own_alive_b": F32,
    "pb_arg_own_at_a": F32,
    "pb_arg_own_at_b": F32,
    "pb_arg_own_echo_a": F32,
    "pb_arg_own_echo_b": F32,
    "pb_arg_var_alive": F32,
    "pb_arg_var_at": F32,
    "pb_arg_var_echo": F32,
    "pb_arg_named_at": F32,
    "pb_arg_inl_top_at": F32,
    "pb_arg_inl_top_echo": F32,
    "pb_arg_inl_end_at": F32,
    "pb_arg_inl_end_echo": F32,
    "pb_arg_pass_at": F32,
    "pb_arg_pass_echo": F32,
}
OUTPUTS |= {line.channel: BOOL for line in EXITS}
OUTPUTS |= {line.alive: F32 for line in EXITS}

# The case holds the low and other channels at 220 and the high channels at 240, above
# the automation at 200. Each name is pb_auth_<stage or seq>_<channel>_<instance>.
HELD: dict[str, int] = {
    f"pb_auth_{body}_{channel}_{instance}": 240 if channel == "high" else 220
    for body in ("stage", "seq")
    for channel in ("low", "high", "other")
    for instance in ("a", "b")
}
OUTPUTS |= dict.fromkeys(HELD, BOOL)

# Each of these has an index, so the Driver stamps the samples that time a wait.
STAMPED: list[str] = [
    f"pb_wait_{body}_{edge}" for body in ("seq", "stage") for edge in ("begin", "end")
]

# Each of these has an index, so the case can count the samples that the copies wrote.
COUNTED: list[str] = [
    "pb_copy_stage",
    "pb_copy_sequence",
    "pb_again_seq",
    "pb_again_stage",
    "pb_tour_entries",
    "pb_mon_run_pressure",
    "pb_mon_run_temp",
    "pb_mon_stop_pressure",
    "pb_mon_stop_temp",
    "pb_mon_inl_pressure",
    "pb_mon_inl_temp",
]


class ParameterizedBodies(ArcCase):
    """Each call of a sequence or stage with parameters runs as its own instance.

    1. Two calls of one sequence run at the same time. Each one has its own value
       argument, its own channels, and its own active stage.
    2. A call leaves out a parameter that has a default, and a call names its
       arguments.
    3. A call takes a top-level constant and a top-level channel alias.
    4. A top-level stage takes a channel parameter.
    5. The body reads its parameters in a variable, an expression, and a format
       string.
    6. The body passes a value parameter to a function input.
    7. An instance calls a second sequence with its own parameters. That instance
       starts a sequence with no parameters by its name.
    8. An anonymous body in the sequence belongs to one instance.
    9. The automation calls a sequence and a stage that a module exports, two times
       each. The sequence calls one that the module does not export.
    10. Two calls of a stage and two calls of a sequence set their own authority on
        two channel parameters each. Each call takes only the channels that its
        authority is above.
    11. A module does not compile when a sequence that no flow calls has an error.
    12. A module does not compile when a channel parameter of a sequence or of a
        stage has a default value.
    13. A call takes a variable that its sequence writes, an expression over that
        variable, and a top-level variable that is computed at program start.
    14. A sequence and a stage reassign a variable that reads a channel parameter
        and a value parameter. Each instance keeps its own arguments.
    15. A sequence and a stage pass a parameter in milliseconds to a function input
        in nanoseconds. The function gets the argument of 2 s as more than 1 s.
    16. A sequence and a stage wait for a parameter in milliseconds that gets an
        argument of 1 s. The Driver stamps a sample before and after the wait, and
        the case fails if the two are less than 500 ms apart.
    17. Two top-level flows start one stage, and two start one sequence. Each flow
        starts its own copy.
    18. A stage holds two inline calls of a sequence. One argument is a variable of
        the stage, and one is an expression over that variable. Each copy keeps
        the value that its argument has when the copy starts.
    19. A line of a stage and of a sequence names a top-level stage and a top-level
        sequence, by name and by call. The holder stops, and the named body starts.
    20. A line of a sequence and of a stage names its own body. The body starts
        again.
    21. A sequence and a stage name each other. Control goes from one to the other
        and back.
    22. Two variables name two copies of one sequence. A line that names a variable
        starts that copy of the sequence, and restarts it while it runs. Each copy
        of the sequence keeps its own arguments.
    23. A line names a stage of a sequence through a variable. A stopped copy of the
        sequence starts at that stage. One that runs goes to that stage and keeps
        its variable.
    24. Three lines name the three stages of one copy of a sequence. The copy of the
        sequence goes ahead over a stage, goes back, and restarts its active stage.
    25. A line names a member of a stage through a variable. A stopped copy of the
        stage starts only that member, and a later start runs all of it. One that
        runs restarts only that member.
    26. A member of a copy of a stage ends, and the stage runs on. A line that names
        the member restarts it.
    27. An inline names a variable. It runs a new copy of the sequence with the
        arguments of the variable. With a stage after the variable, the new copy of
        the sequence starts at that stage.
    28. An inline names a member of a stage through a variable. The new copy of the
        stage runs only that member.
    29. A stage declares a variable, and a line of the stage names it. The stage
        ends, and the copy of the sequence runs on.
    30. A line starts a stage before the declaration of a variable that the stage
        names. The line of the stage starts the copy of the sequence.
    31. A line in the copy of a sequence of one variable starts a second variable,
        which the text declares after the first. The copy of the sequence of the
        second variable starts.
    32. A line in the copy of a sequence of a variable starts that same variable.
        The copy of the sequence starts again.
    33. A line in the copy of a stage of a variable starts a member of that stage
        through the variable. The member starts again, and the copy of the stage
        runs on.
    34. Two stages of one sequence each declare a variable of the same name. A line
        of the first stage starts only the copy of the sequence of its own variable.
    35. A line in one member of the copy of a stage of a variable starts a second
        member through the variable. The second member starts again.
    36. A line in a later stage of the copy of a sequence of a variable starts a
        member of an earlier stage through the variable. The member starts.
    37. The copy of a sequence of a variable exits to a second sequence. A line of
        the second sequence starts a stage of the first through the variable.
    38. Two variables name two sequences, and a line in each sequence starts the
        other variable. Each line starts the copy of the other sequence.
    39. An inline call passes a stage of its sequence to a stage parameter. A line
        of the called stage names the parameter, and the sequence goes to that
        stage.
    40. Two calls of one stage each pass a call of one sequence to a sequence
        parameter. Each call has its own copy of the sequence. A line that names a
        stage of the parameter starts that copy of the sequence at the stage, and
        the stage that holds the line ends.
    41. A call passes a variable to a sequence parameter. A line that names a stage
        of the parameter moves the copy of the sequence of the variable to that
        stage.
    42. A call passes a sequence with no parameters by its name. A line that names
        the parameter starts the copy of the sequence from its first stage.
    43. An inline names a sequence parameter. It runs a new copy of the sequence in
        place. With a stage after the parameter, the new copy of the sequence
        starts at that stage.
    44. An inline call passes its sequence parameter to a second stage. A line of
        the second stage starts the copy of the sequence that the first call got.
    """

    arc_source = AUTOMATION_SOURCE.template
    arc_name_prefix = "ArcParameterizedBodies"
    start_cmd_channel = "pb_start"
    subscribe_channels = [*OUTPUTS, *STAMPED, *COUNTED]
    start: sy.TimeStamp

    def setup(self) -> None:
        create_virtual_channels(self.client, list((INPUTS | OUTPUTS).items()))
        for name in [*STAMPED, *COUNTED]:
            create_indexed_pair(self.client, name, data_type=BOOL)
        self.start = sy.TimeStamp.now()
        super().setup()
        self.set_manual_timeout(60)

    def run(self) -> None:
        self._retrieve_rack()
        library = self.load_module(LIBRARY_SOURCE, name_prefix="pb_library")
        self.arc_name = self.load_arc(
            AUTOMATION_SOURCE.substitute(library=library, exits=_exits_source()),
            name_prefix=self.arc_name_prefix,
            trigger=self.start_cmd_channel,
        )
        self.verify_sequence_execution()

    def verify_sequence_execution(self) -> None:
        # The modules compile, and the instances wait, while the other checks run.
        self.log("Creating the modules that must not compile")
        uncalled = self.load_module(UNCALLED_SOURCE, name_prefix="pb_uncalled")
        defaults = {
            body: self.load_module(source, name_prefix=f"pb_default_{body}")
            for body, source in CHANNEL_DEFAULT_SOURCES.items()
        }
        self._verify_two_instances()
        self._verify_defaults_and_names()
        self._verify_top_level_stage()
        self._verify_variables_and_expressions()
        self._verify_function_input()
        self._verify_call_from_an_instance()
        self._verify_anonymous_body()
        self._verify_variable_arguments()
        self._verify_reassigned_variable()
        self._verify_parameter_unit()
        self._verify_module()
        self._verify_authority()
        self._verify_uncalled_declaration(uncalled)
        self._verify_channel_default(defaults)
        self._verify_parameter_wait()
        self._verify_copies_at_the_top_level()
        self._verify_inline_arguments()
        self._verify_exits()
        self._verify_restart()
        self._verify_loop()
        self._verify_start_by_variable()
        self._verify_start_at_a_stage()
        self._verify_go_to_any_stage()
        self._verify_start_at_a_member()
        self._verify_restart_of_an_ended_member()
        self._verify_inline_of_a_variable()
        self._verify_variable_in_a_stage()
        self._verify_line_before_the_declaration()
        self._verify_start_of_a_later_variable()
        self._verify_restart_from_its_own_line()
        self._verify_member_start_from_its_own_stage()
        self._verify_two_variables_of_one_name()
        self._verify_start_of_a_second_member()
        self._verify_start_in_an_earlier_stage()
        self._verify_start_from_an_exit()
        self._verify_two_variables_that_start_each_other()
        self._verify_step_as_an_argument()
        self._verify_call_as_an_argument()
        self._verify_variable_as_an_argument()
        self._verify_name_as_an_argument()
        self._verify_inline_of_a_parameter()
        self._verify_parameter_as_an_argument()

    def _wait_for_ready(self, *channels: str) -> None:
        for channel in channels:
            self.wait_for_eq(channel, 1)

    def _verify_two_instances(self) -> None:
        self.log("Waiting for both fill instances to open their valves")
        self._wait_for_ready("pb_fill_ready_a", "pb_fill_ready_b")
        self.wait_for_eq("pb_fill_valve_a", 1)
        self.wait_for_eq("pb_fill_valve_b", 1)
        self.log("Each instance must add its own limit to its level")
        self.writer.write("pb_fill_level_a", 5.0)
        self.wait_for_eq("pb_fill_echo_a", 15)
        self.writer.write("pb_fill_level_b", 15.0)
        self.wait_for_eq("pb_fill_echo_b", 35)
        self.log("Instance B must stay open above the limit of instance A")
        self.writer.write("pb_fill_level_b", 16.0)
        self.wait_for_eq("pb_fill_echo_b", 36)
        self.log("Driving level A above 10 to close the valve of instance A")
        self.writer.write("pb_fill_level_a", 15.0)
        self.wait_for_eq("pb_fill_valve_a", 0)
        self.log("Instance B must stay open after instance A closes")
        self.writer.write("pb_fill_level_b", 17.0)
        self.wait_for_eq("pb_fill_echo_b", 37)
        self.log("Driving level B above 20 to close the valve of instance B")
        self.writer.write("pb_fill_level_b", 25.0)
        self.wait_for_eq("pb_fill_valve_b", 0)

    def _verify_defaults_and_names(self) -> None:
        self.log("Waiting for the default, the named, and the constant values")
        self.wait_for_eq("pb_set_default", 7.5)
        self.wait_for_eq("pb_set_named", -2.5)
        self.wait_for_eq("pb_set_const", 5)

    def _verify_top_level_stage(self) -> None:
        self.log("Waiting for both instances of the top-level stage")
        self.wait_for_eq("pb_mark_a", 1)
        self.wait_for_eq("pb_mark_b", 1)

    def _verify_variables_and_expressions(self) -> None:
        self._wait_for_ready("pb_scale_ready_a", "pb_scale_ready_b")
        self.log("Each instance must format its own id")
        self.wait_for_eq("pb_text_a", "id 1")
        self.wait_for_eq("pb_text_b", "id 2")
        self.log("Writing pb_scale_src=3 for each instance to double and add its gain")
        self.writer.write("pb_scale_src", 3.0)
        self.wait_for_eq("pb_scale_a", 7)
        self.wait_for_eq("pb_scale_b", 16)

    def _verify_function_input(self) -> None:
        self._wait_for_ready("pb_shift_ready_a", "pb_shift_ready_b")
        self.log("Writing pb_shift_src=5 for each instance to add its own offset")
        self.writer.write("pb_shift_src", 5.0)
        self.wait_for_eq("pb_shift_a", 6)
        self.wait_for_eq("pb_shift_b", 105)

    def _verify_call_from_an_instance(self) -> None:
        self._wait_for_ready("pb_arm_ready_a", "pb_arm_ready_b")
        self.log("Writing pb_go=1 for each arm instance to call pulse with its valve")
        self.writer.write("pb_go", 1)
        self.wait_for_eq("pb_pulse_a", 1)
        self.wait_for_eq("pb_pulse_b", 1)
        self.log("Writing pb_stop=1 for the pulse instances to start safe")
        self.writer.write("pb_stop", 1)
        self.wait_for_eq("pb_safe", 1)

    def _verify_anonymous_body(self) -> None:
        self._wait_for_ready("pb_watch_ready_a", "pb_watch_ready_b")
        self.log(
            "Driving watch level A above 5 to run the anonymous body of instance A"
        )
        self.writer.write("pb_watch_level_a", 10.0)
        self.wait_for_eq("pb_watch_a", 1)
        if self.read_tlm("pb_watch_b") is not None:
            self.fail("Instance B ran its anonymous body on the level of instance A")
        self.log(
            "Driving watch level B above 5 to run the anonymous body of instance B"
        )
        self.writer.write("pb_watch_level_b", 10.0)
        self.wait_for_eq("pb_watch_b", 1)

    def _verify_variable_arguments(self) -> None:
        self._wait_for_ready("pb_live_armed_a", "pb_live_armed_b")
        self.log("Writing pb_live_go=1 for each sequence to call lift")
        self.writer.write("pb_live_go", 1)
        self._wait_for_ready("pb_live_ready_a", "pb_live_ready_b", "pb_live_ready_c")
        self.log("Writing pb_live_src=1 for each instance to add its argument")
        self.writer.write("pb_live_src", 1.0)
        self.wait_for_eq("pb_live_a", 11)
        self.wait_for_eq("pb_live_b", 21)
        self.wait_for_eq("pb_live_c", 6)

    def _verify_reassigned_variable(self) -> None:
        self._wait_for_ready(
            "pb_rescale_seq_ready_a",
            "pb_rescale_seq_ready_b",
            "pb_rescale_stage_ready_a",
            "pb_rescale_stage_ready_b",
        )
        self.log("Writing pb_rescale_src=10 for each instance to scale by its gain")
        self.writer.write("pb_rescale_src", 10.0)
        self.wait_for_eq("pb_rescale_seq_a", 30)
        self.wait_for_eq("pb_rescale_seq_b", 50)
        self.log("Each stage instance must use the value its body assigns last")
        self.wait_for_eq("pb_rescale_stage_a", 60)
        self.wait_for_eq("pb_rescale_stage_b", 100)
        self.log("Writing pb_rescale_go=1 for each sequence to reassign its variable")
        self.writer.write("pb_rescale_go", 1)
        self.wait_for_eq("pb_rescale_seq_ready_a", 0)
        self.wait_for_eq("pb_rescale_seq_ready_b", 0)
        self.writer.write("pb_rescale_src", 20.0)
        self.wait_for_eq("pb_rescale_seq_a", 120)
        self.wait_for_eq("pb_rescale_seq_b", 200)

    def _verify_parameter_unit(self) -> None:
        self._wait_for_ready("pb_unit_seq_ready", "pb_unit_stage_ready")
        self.log("Writing pb_unit_go=1 for each instance to compare its 2 s to 1 s")
        self.writer.write("pb_unit_go", 1)
        self.wait_for_eq("pb_unit_seq", 1)
        self.wait_for_eq("pb_unit_stage", 1)

    def _verify_parameter_wait(self) -> None:
        self.log("Each instance must write 1 s after it starts its wait")
        span = sy.TimeRange(self.start, sy.TimeStamp.MAX)
        for body in ("seq", "stage"):
            begin, end = f"pb_wait_{body}_begin_time", f"pb_wait_{body}_end_time"
            self.wait_for_eq(f"pb_wait_{body}_end", 1)
            frame = self.client.read(span, [begin, end])
            held = sy.TimeSpan(
                int(frame[end].to_numpy()[0]) - int(frame[begin].to_numpy()[0])
            )
            if held < 500 * sy.TimeSpan.MILLISECOND:
                self.fail(f"pb_wait_{body} held its wait of 1 s for only {held}")

    def _verify_module(self) -> None:
        self._wait_for_ready("pb_mod_ready_a", "pb_mod_ready_b")
        self.log("Writing pb_mod_go=1 for each relay instance to send its value plus 5")
        self.writer.write("pb_mod_go", 1)
        self.wait_for_eq("pb_mod_a", 6)
        self.wait_for_eq("pb_mod_b", 7)
        self.log("Waiting for each instance of the exported stage")
        self.wait_for_eq("pb_mod_hold_a", 8)
        self.wait_for_eq("pb_mod_hold_b", 9)

    def _verify_authority(self) -> None:
        self.log("Holding the authority channels above the automation")
        # A retrieve by name does not keep the order of the names.
        by_name = {ch.name: ch.key for ch in self.client.channels.retrieve(list(HELD))}
        keys = [by_name[name] for name in HELD]
        with self.client.open_writer(
            sy.TimeStamp.now(), keys, authorities=list(HELD.values())
        ) as override:
            override.write(dict.fromkeys(keys, 0))
            for channel in HELD:
                self.wait_for_eq(channel, 0)
            self.log("Writing pb_auth_go=1 for each instance to set its authority")
            self.writer.write("pb_auth_go", 1)
            for body in ("stage", "seq"):
                self.log(f"The {body} instance at 250 must take both of its channels")
                self.wait_for_eq(f"pb_auth_{body}_low_b", 1)
                self.wait_for_eq(f"pb_auth_{body}_high_b", 1)
                self.log(f"The {body} instance at 230 must take only its low channel")
                self.wait_for_eq(f"pb_auth_{body}_low_a", 1)
                for channel in ("high_a", "other_a", "other_b"):
                    if self.read_tlm(f"pb_auth_{body}_{channel}") != 0:
                        self.fail(f"The {body} wrote pb_auth_{body}_{channel}")

    def _verify_uncalled_declaration(self, path: str) -> None:
        self.log("The module with an error in a sequence that no flow calls")
        status = self.wait_for_module_status(path, "error", 10 * sy.TimeSpan.SECOND)
        assert "sequence 'empty' has no steps" in status.description, status

    def _verify_channel_default(self, paths: dict[str, str]) -> None:
        for body, path in paths.items():
            self.log(f"The module with a channel default in a {body}")
            status = self.wait_for_module_status(path, "error", 10 * sy.TimeSpan.SECOND)
            assert (
                "channel parameter 'valve' cannot have a default" in status.description
            ), status

    def _wait_for_count(self, name: str, count: int, after: str) -> None:
        span = sy.TimeRange(self.start, sy.TimeStamp.MAX)

        def written() -> bool | None:
            return len(self.client.read(span, name)) == count or None

        if sy.poll(written, timeout=5 * sy.TimeSpan.SECOND, interval=0.05) is None:
            self.fail(f"{name} does not hold {count} samples after {after}")

    def _verify_copies_at_the_top_level(self) -> None:
        for trigger, count in (("pb_copy_a", 1), ("pb_copy_b", 2)):
            self.log(f"Writing {trigger}=1 for copy {count} of each body to start")
            self.writer.write(trigger, 1)
            for name in ("pb_copy_stage", "pb_copy_sequence"):
                self._wait_for_count(name, count, trigger)

    def _verify_inline_arguments(self) -> None:
        self._wait_for_ready("pb_follow_ready_a", "pb_follow_ready_b")
        self.log("Writing pb_follow_level=5 for each copy to add its argument")
        self.writer.write("pb_follow_level", 5.0)
        self.wait_for_eq("pb_follow_echo_a", 15)
        self.wait_for_eq("pb_follow_echo_b", 25)
        self.log("Writing pb_follow_amount=20 for the variable of the holder")
        self.writer.write("pb_follow_amount", 20.0)
        self.wait_for_eq("pb_follow_seen", 20)
        self.log("Each copy must add the value that its argument had at its start")
        self.writer.write("pb_follow_level", 6.0)
        self.wait_for_eq("pb_follow_echo_a", 16)
        self.wait_for_eq("pb_follow_echo_b", 26)
        self.log("Each copy must close its valve above the limit from its start only")
        self.writer.write("pb_follow_level", 15.0)
        self.wait_for_eq("pb_follow_valve_a", 0)
        if self.read_tlm("pb_follow_valve_b") != 1:
            self.fail("The copy with a limit of 20 closed its valve at a level of 15")

    def _verify_exits(self) -> None:
        self.log("Writing pb_exit_probe=1 for each holder to show that it runs")
        self.writer.write("pb_exit_probe", 1.0)
        for line in EXITS:
            self.wait_for_eq(line.alive, 1)
            if self.read_tlm(line.channel) is not None:
                self.fail(f"{line.channel} ran before pb_exit_go")
        self.log("Writing pb_exit_go=1 for each holder to start the body it names")
        self.writer.write("pb_exit_go", 1)
        for line in EXITS:
            self.wait_for_eq(line.channel, 1)
        self.log("No holder can run after the body that it names starts")
        self.writer.write("pb_exit_probe", 2.0)
        hold(0.5, reason="nothing may change")
        for line in EXITS:
            if self.read_tlm(line.alive) != 1:
                self.fail(f"{line.alive} changed, so the holder of {line.channel} runs")

    def _verify_restart(self) -> None:
        self.log("Each body must start one time")
        self.wait_for_eq("pb_again_valve", 1)
        self._wait_for_count("pb_again_seq", 1, "pb_start")
        self._wait_for_count("pb_again_stage", 1, "pb_start")
        self.log("Writing pb_again_go=1 for the sequence to move to its last stage")
        self.writer.write("pb_again_go", 1)
        self.wait_for_eq("pb_again_valve", 0)
        self.log("Writing pb_again_back=1 for each body to start again")
        self.writer.write("pb_again_back", 1)
        self.wait_for_eq("pb_again_valve", 1)
        self._wait_for_count("pb_again_seq", 2, "pb_again_back")
        self._wait_for_count("pb_again_stage", 2, "pb_again_back")

    def _verify_loop(self) -> None:
        for turn in (1, 2):
            self.log(f"Turn {turn}: loop_main must hold the valve open")
            self.wait_for_eq("pb_loop_valve", 1)
            self.log("Writing pb_loop_abort=1 for loop_main to exit to loop_abort")
            self.writer.write("pb_loop_abort", 1)
            self.wait_for_eq("pb_loop_valve", 0)
            self.log("Writing pb_loop_restart=1 for loop_abort to exit to loop_main")
            self.writer.write("pb_loop_restart", 1)
        self.wait_for_eq("pb_loop_valve", 1)

    def _verify_start_by_variable(self) -> None:
        self.log("A declaration must not start the copy of fill that it names")
        for tank in ("a", "b"):
            if self.read_tlm(f"pb_tank_ready_{tank}") is not None:
                self.fail(f"tank_{tank} started before its trigger")
        self.log("Writing pb_tank_go_a=1 to start tank_a")
        self.writer.write("pb_tank_go_a", 1)
        self._wait_for_ready("pb_tank_ready_a", "pb_tank_valve_a")
        if self.read_tlm("pb_tank_ready_b") is not None:
            self.fail("tank_b started on the trigger of tank_a")
        self.log("Writing pb_tank_go_b=1 to start tank_b")
        self.writer.write("pb_tank_go_b", 1)
        self._wait_for_ready("pb_tank_ready_b", "pb_tank_valve_b")
        self.log("Each copy of fill must add its own limit to the level")
        self.writer.write("pb_tank_level", 5.0)
        self.wait_for_eq("pb_tank_echo_a", 15)
        self.wait_for_eq("pb_tank_echo_b", 25)
        self.log("Driving the level above 10 to close only the valve of tank_a")
        self.writer.write("pb_tank_level", 15.0)
        self.wait_for_eq("pb_tank_valve_a", 0)
        self.wait_for_eq("pb_tank_echo_b", 35)
        if self.read_tlm("pb_tank_valve_b") != 1:
            self.fail("tank_b closed its valve at the limit of tank_a")
        self.log("Driving the level above 20 to close the valve of tank_b")
        self.writer.write("pb_tank_level", 25.0)
        self.wait_for_eq("pb_tank_valve_b", 0)
        self.log("Writing pb_tank_go_a=1 again to restart only tank_a")
        self.writer.write("pb_tank_go_a", 1)
        self.wait_for_eq("pb_tank_valve_a", 1)
        if self.read_tlm("pb_tank_valve_b") != 0:
            self.fail("tank_b restarted on the trigger of tank_a")

    def _verify_start_at_a_stage(self) -> None:
        self.log("route_run must be at its stage load, and route_stop must be stopped")
        self.wait_for_eq("pb_route_run_loading", 1)
        if self.read_tlm("pb_route_stop_loading") is not None:
            self.fail("route_stop started before its trigger")
        self.log("Writing pb_route_src=5 for route_run to hold it in its variable")
        self.writer.write("pb_route_src", 5.0)
        self.wait_for_eq("pb_route_run_seen", 5)
        self.log("Writing pb_route_go=1 for each copy of route to start at send")
        self.writer.write("pb_route_go", 1)
        self.wait_for_eq("pb_route_run_loading", 0)
        self.wait_for_eq("pb_route_stop_loading", 0)
        self.log("route_run must keep its variable, and route_stop must have a new one")
        self.wait_for_eq("pb_route_run_kept", 5)
        self.wait_for_eq("pb_route_stop_kept", 0)
        self.log("Writing pb_route_src=9 for each copy of route to add its own base")
        self.writer.write("pb_route_src", 9.0)
        self.wait_for_eq("pb_route_run_out", 19)
        self.wait_for_eq("pb_route_stop_out", 29)
        self.log("No copy of route can run its stage load after the start at send")
        if self.read_tlm("pb_route_run_seen") != 5:
            self.fail("route_run ran its stage load after it went to send")
        if self.read_tlm("pb_route_stop_seen") is not None:
            self.fail("route_stop ran its stage load before send")

    def _verify_go_to_any_stage(self) -> None:
        self.log("tour_a must be at its stage one")
        self._wait_for_count("pb_tour_entries", 1, "pb_start")
        self.wait_for_eq("pb_tour_at", 1)
        steps = (("three", 3), ("one", 1), ("two", 2), ("two", 2))
        for count, (stage, at) in enumerate(steps, start=2):
            self.log(f"Writing pb_tour_{stage}=1 for tour_a to start its stage {stage}")
            self.writer.write(f"pb_tour_{stage}", 1)
            self._wait_for_count("pb_tour_entries", count, f"pb_tour_{stage}")
            self.wait_for_eq("pb_tour_at", at)

    def _verify_start_at_a_member(self) -> None:
        self.log("mon_run must run both of its members, and mon_stop must be stopped")
        for member in ("pressure", "temp"):
            self._wait_for_count(f"pb_mon_run_{member}", 1, "pb_start")
            self._wait_for_count(f"pb_mon_stop_{member}", 0, "pb_start")
        self.log("Writing pb_mon_level=1 for mon_run to add its offset")
        self.writer.write("pb_mon_level", 1.0)
        self.wait_for_eq("pb_mon_run_echo", 101)
        self.log("Writing pb_mon_go=1 for each copy of monitor to start at pressure")
        self.writer.write("pb_mon_go", 1)
        self._wait_for_count("pb_mon_run_pressure", 2, "pb_mon_go")
        self._wait_for_count("pb_mon_stop_pressure", 1, "pb_mon_go")
        self.log("Only mon_run can run the flow of the stage")
        self.writer.write("pb_mon_level", 2.0)
        self.wait_for_eq("pb_mon_run_echo", 102)
        if self.read_tlm("pb_mon_stop_echo") is not None:
            self.fail("mon_stop ran the flow of the stage with only pressure started")
        self.log("The member temp of each copy of monitor must stay as it was")
        self._wait_for_count("pb_mon_run_temp", 1, "pb_mon_go")
        self._wait_for_count("pb_mon_stop_temp", 0, "pb_mon_go")
        self.log("Writing pb_mon_all=1 to start all of mon_stop")
        self.writer.write("pb_mon_all", 1)
        self._wait_for_count("pb_mon_stop_temp", 1, "pb_mon_all")
        self._wait_for_count("pb_mon_stop_pressure", 2, "pb_mon_all")
        self.log("Writing pb_mon_level=3 for each copy of monitor to add its offset")
        self.writer.write("pb_mon_level", 3.0)
        self.wait_for_eq("pb_mon_run_echo", 103)
        self.wait_for_eq("pb_mon_stop_echo", 203)

    def _verify_restart_of_an_ended_member(self) -> None:
        self.log("The member purge of station_a must open its valve")
        self.wait_for_eq("pb_purge_valve", 1)
        self.log("Driving the level above 5 for purge to go to its last stage")
        self.writer.write("pb_purge_level", 6.0)
        self.wait_for_eq("pb_purge_valve", 0)
        self.writer.write("pb_purge_level", 7.0)
        self.wait_for_eq("pb_purge_seen", 7)
        self.log("Driving the level above 8 for purge to end")
        self.writer.write("pb_purge_level", 9.0)
        self.wait_for_eq("pb_purge_echo", 9)
        self.log("station_a must run its flow after purge ended")
        self.writer.write("pb_purge_level", 4.0)
        self.wait_for_eq("pb_purge_echo", 4)
        if self.read_tlm("pb_purge_seen") == 4:
            self.fail("purge ran its last stage after it ended")
        self.log("Writing pb_purge_again=1 for station_a to restart purge")
        self.writer.write("pb_purge_again", 1)
        self.wait_for_eq("pb_purge_valve", 1)
        self.log("Driving the level above 5 for purge to go to its last stage again")
        self.writer.write("pb_purge_level", 6.0)
        self.wait_for_eq("pb_purge_valve", 0)

    def _verify_inline_of_a_variable(self) -> None:
        self.log("No inline copy can run before its holder starts")
        for name in ("pb_inl_top_at", "pb_inl_end_at"):
            if self.read_tlm(name) is not None:
                self.fail(f"{name} has a value before pb_inl_go")
        self._wait_for_count("pb_mon_inl_pressure", 0, "pb_start")
        self.log("Writing pb_inl_go=1 for each holder to start its inline copy")
        self.writer.write("pb_inl_go", 1)
        self.wait_for_eq("pb_inl_top_opened", 1)
        self.wait_for_eq("pb_inl_top_at", 1)
        self.wait_for_eq("pb_inl_end_at", 2)
        if self.read_tlm("pb_inl_end_opened") is not None:
            self.fail("The inline copy of dose_end ran its stage open")
        self.log("Writing pb_inl_level=15 for the copy of dose_top to go to close")
        self.writer.write("pb_inl_level", 15.0)
        self.wait_for_eq("pb_inl_top_at", 2)
        self.log("The inline copy of mon_inl must run only its member pressure")
        self._wait_for_count("pb_mon_inl_pressure", 1, "pb_inl_go")
        self._wait_for_count("pb_mon_inl_temp", 0, "pb_inl_go")
        self.log("Writing pb_mon_level=4 for mon_run to add its offset")
        self.writer.write("pb_mon_level", 4.0)
        self.wait_for_eq("pb_mon_run_echo", 104)
        if self.read_tlm("pb_mon_inl_echo") is not None:
            self.fail("The inline copy of mon_inl ran the flow of its stage")

    def _verify_variable_in_a_stage(self) -> None:
        self.log("Writing pb_own_level=5 while own_holder runs")
        self.writer.write("pb_own_level", 5.0)
        self.wait_for_eq("pb_own_alive", 5)
        if self.read_tlm("pb_own_at") is not None:
            self.fail("The copy of own_dose ran before pb_own_go")
        self.log("Writing pb_own_go=1 to start own_dose and end own_holder")
        self.writer.write("pb_own_go", 1)
        self.wait_for_eq("pb_own_opened", 1)
        self.wait_for_eq("pb_own_at", 1)
        self.log("Writing pb_own_level=15 for the copy of own_dose to go to close")
        self.writer.write("pb_own_level", 15.0)
        self.wait_for_eq("pb_own_at", 2)
        if self.read_tlm("pb_own_alive") != 5:
            self.fail("own_holder ran on after pb_own_go")

    def _verify_line_before_the_declaration(self) -> None:
        if self.read_tlm("pb_early_at") is not None:
            self.fail("The copy of early_dose ran before pb_early_go")
        self.log("Writing pb_early_go=1 to start early_dose")
        self.writer.write("pb_early_go", 1)
        self.wait_for_eq("pb_early_opened", 1)
        self.wait_for_eq("pb_early_at", 1)
        self.log("Writing pb_early_level=15 for the copy of early_dose to go to close")
        self.writer.write("pb_early_level", 15.0)
        self.wait_for_eq("pb_early_at", 2)

    def _verify_start_of_a_later_variable(self) -> None:
        if self.read_tlm("pb_chain_at") is not None:
            self.fail("The copy of chain_dose ran before pb_chain_go")
        self.log("Writing pb_chain_go=1 for chain_first to start chain_dose")
        self.writer.write("pb_chain_go", 1)
        self.wait_for_eq("pb_chain_opened", 1)
        self.wait_for_eq("pb_chain_at", 1)
        self.log("Writing pb_chain_level=15 for the copy of chain_dose to go to close")
        self.writer.write("pb_chain_level", 15.0)
        self.wait_for_eq("pb_chain_at", 2)

    def _verify_restart_from_its_own_line(self) -> None:
        self.wait_for_eq("pb_redo_at", 1)
        self.log("Writing pb_redo_level=15 for the copy of redo_dose to go to close")
        self.writer.write("pb_redo_level", 15.0)
        self.wait_for_eq("pb_redo_at", 2)
        self.log("Writing pb_redo_level=5, then pb_redo_go=1 to start redo_dose again")
        self.writer.write("pb_redo_level", 5.0)
        self.writer.write("pb_redo_go", 1)
        self.wait_for_eq("pb_redo_at", 1)
        self.log("Writing pb_redo_level=15 for the copy of redo_dose to go to close")
        self.writer.write("pb_redo_level", 15.0)
        self.wait_for_eq("pb_redo_at", 2)

    def _verify_member_start_from_its_own_stage(self) -> None:
        self.wait_for_eq("pb_self_at", 1)
        self.log("Writing pb_self_level=15 for count to go to high")
        self.writer.write("pb_self_level", 15.0)
        self.wait_for_eq("pb_self_at", 2)
        self.log("Writing pb_self_level=5, then pb_self_go=1 to start count again")
        self.writer.write("pb_self_level", 5.0)
        self.wait_for_eq("pb_self_alive", 5)
        self.writer.write("pb_self_go", 1)
        self.wait_for_eq("pb_self_at", 1)
        self.log("Writing pb_self_level=6 for the copy of self_watch to run on")
        self.writer.write("pb_self_level", 6.0)
        self.wait_for_eq("pb_self_alive", 6)

    def _verify_two_variables_of_one_name(self) -> None:
        self.log("Writing pb_twin_go=1 for stage one to start its own p")
        self.writer.write("pb_twin_go", 1)
        self.wait_for_eq("pb_twin_opened_a", 1)
        self.wait_for_eq("pb_twin_at_a", 1)
        if self.read_tlm("pb_twin_at_b") is not None:
            self.fail("The line of stage one started the p of stage two")

    def _verify_start_of_a_second_member(self) -> None:
        self.wait_for_eq("pb_sib_at", 1)
        self.log("Writing pb_sib_level=15 for count to go to high")
        self.writer.write("pb_sib_level", 15.0)
        self.wait_for_eq("pb_sib_at", 2)
        self.log("Writing pb_sib_level=5, then pb_sib_go=1 to start count again")
        self.writer.write("pb_sib_level", 5.0)
        self.writer.write("pb_sib_go", 1)
        self.wait_for_eq("pb_sib_at", 1)

    def _verify_start_in_an_earlier_stage(self) -> None:
        self.wait_for_eq("pb_back_at", 1)
        self.log("Writing pb_back_next=1 for back_seq to go to finish")
        self.writer.write("pb_back_next", 1)
        self.wait_for_eq("pb_back_at", 3)
        self.log("Writing pb_back_go=1 to start count in hold")
        self.writer.write("pb_back_go", 1)
        self.wait_for_eq("pb_back_at", 1)
        self.log("Writing pb_back_level=15 for count to go to high")
        self.writer.write("pb_back_level", 15.0)
        self.wait_for_eq("pb_back_at", 2)

    def _verify_start_from_an_exit(self) -> None:
        self.wait_for_eq("pb_away_at", 1)
        self.log("Writing pb_away_next=1 for away_dose to exit to away_wait")
        self.writer.write("pb_away_next", 1)
        self.wait_for_eq("pb_away_at", 3)
        self.log("Writing pb_away_go=1 to start away_dose at close")
        self.writer.write("pb_away_go", 1)
        self.wait_for_eq("pb_away_at", 2)

    def _verify_two_variables_that_start_each_other(self) -> None:
        self.wait_for_eq("pb_ping_at", 1)
        self.log("Writing pb_ping_go=1 for ping_var to start pong_var")
        self.writer.write("pb_ping_go", 1)
        self.wait_for_eq("pb_ping_at", 2)
        self.log("Writing pb_pong_go=1 for pong_var to start ping_var")
        self.writer.write("pb_pong_go", 1)
        self.wait_for_eq("pb_ping_at", 1)

    def _verify_step_as_an_argument(self) -> None:
        self.wait_for_eq("pb_arg_step_at", 1)
        self.log("Driving the level above 10 for arg_watch to send arg_main to vent")
        self.writer.write("pb_arg_step_level", 15.0)
        self.wait_for_eq("pb_arg_step_at", 2)

    def _verify_call_as_an_argument(self) -> None:
        self.log("Writing pb_arg_probe=1 for each copy of arg_skip to show it runs")
        self.writer.write("pb_arg_probe", 1.0)
        for call in ("a", "b"):
            self.wait_for_eq(f"pb_arg_own_alive_{call}", 1)
            if self.read_tlm(f"pb_arg_own_at_{call}") is not None:
                self.fail(f"The copy of arg_cycle of call {call} started with the call")
        self.log("Writing pb_arg_own_go_a=1 to start the copy of call a at high")
        self.writer.write("pb_arg_own_go_a", 1)
        self.wait_for_eq("pb_arg_own_at_a", 2)
        if self.read_tlm("pb_arg_own_at_b") is not None:
            self.fail("The trigger of call a started the copy of arg_cycle of call b")
        self.log("The copy of arg_skip of call a must end, and call b must run on")
        self.writer.write("pb_arg_probe", 2.0)
        self.wait_for_eq("pb_arg_own_alive_b", 2)
        if self.read_tlm("pb_arg_own_alive_a") != 1:
            self.fail("The copy of arg_skip of call a ran on after its line fired")
        self.log("Writing pb_arg_own_go_b=1 to start the copy of call b at high")
        self.writer.write("pb_arg_own_go_b", 1)
        self.wait_for_eq("pb_arg_own_at_b", 2)

    def _verify_variable_as_an_argument(self) -> None:
        self.wait_for_eq("pb_arg_var_at", 1)
        self.log("Writing pb_arg_var_level=5 for the stage low of arg_var to echo it")
        self.writer.write("pb_arg_var_level", 5.0)
        self.wait_for_eq("pb_arg_var_echo", 5)
        self.log("Writing pb_arg_var_go=1 for arg_skip to move arg_var to high")
        self.writer.write("pb_arg_var_go", 1)
        self.wait_for_eq("pb_arg_var_at", 2)
        self.log("arg_var must not run its stage low after it went to high")
        self.writer.write("pb_arg_var_level", 6.0)
        hold(0.5, reason="nothing may change")
        if self.read_tlm("pb_arg_var_echo") != 5:
            self.fail("arg_var stayed at low, so arg_skip started a second copy")

    def _verify_name_as_an_argument(self) -> None:
        if self.read_tlm("pb_arg_named_at") is not None:
            self.fail("The copy of arg_named started before pb_arg_named_go")
        self.log("Writing pb_arg_named_go=1 for arg_start to start arg_named")
        self.writer.write("pb_arg_named_go", 1)
        self.wait_for_eq("pb_arg_named_at", 1)
        self.log("Driving the level above 10 for the copy of arg_named to go to high")
        self.writer.write("pb_arg_named_level", 15.0)
        self.wait_for_eq("pb_arg_named_at", 2)

    def _verify_inline_of_a_parameter(self) -> None:
        for name in ("pb_arg_inl_top_at", "pb_arg_inl_end_at"):
            if self.read_tlm(name) is not None:
                self.fail(f"{name} has a value before pb_arg_inl_go")
        self.log("Writing pb_arg_inl_go=1 for each stage to run its parameter in place")
        self.writer.write("pb_arg_inl_go", 1)
        self.wait_for_eq("pb_arg_inl_top_at", 1)
        self.wait_for_eq("pb_arg_inl_end_at", 2)
        self.log("Writing pb_arg_inl_level=5 for the copy from the top to echo it")
        self.writer.write("pb_arg_inl_level", 5.0)
        self.wait_for_eq("pb_arg_inl_top_echo", 5)
        if self.read_tlm("pb_arg_inl_end_echo") is not None:
            self.fail("The inline copy that starts at high ran its stage low")
        self.log("Driving the level above 10 for the copy from the top to go to high")
        self.writer.write("pb_arg_inl_level", 15.0)
        self.wait_for_eq("pb_arg_inl_top_at", 2)

    def _verify_parameter_as_an_argument(self) -> None:
        if self.read_tlm("pb_arg_pass_at") is not None:
            self.fail("The copy of arg_cycle started before pb_arg_pass_go")
        self.log("Writing pb_arg_pass_go=1 for arg_start to start what arg_outer got")
        self.writer.write("pb_arg_pass_go", 1)
        self.wait_for_eq("pb_arg_pass_at", 1)
