#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import itertools
from dataclasses import dataclass

import synnax as sy
from framework.utils import create_virtual_channels
from tests.arc.arc import ArcCase

ARC_VARIABLES_SOURCE = """
import time

// ──────────────────────────────── Literal ────────────────────────────────
vars_start => literal_main_sequence()

sequence literal_main_sequence() {
    c_f64 f64 := 10.0
    c_u32 u32 := 7
    c_i64 i64 := -5
    c_str str := "hi"
    c_bool bool := true
    c_f64 -> f64_initial
    c_u32 -> u32_initial
    c_i64 -> i64_initial
    c_str -> str_initial
    c_bool -> bool_initial
    c_f64 = 42.0
    c_u32 = 99
    c_i64 = -100
    c_str = "bye"
    c_f64 -> f64_final
    c_u32 -> u32_final
    c_i64 -> i64_final
    c_str -> str_final
    c_bool -> bool_final
}

// ────────────────────────── ChannelReadWrite ───────────────────────────
vars_start => channel_read_write_main_sequence()

sequence channel_read_write_main_sequence() {
    al_f64 := channel_read_write_f64_a
    al_u32 := channel_read_write_u32_a
    al_i64 := channel_read_write_i64_a
    al_str := channel_read_write_str_a
    al_f64 -> f64_initial
    al_u32 -> u32_initial
    al_i64 -> i64_initial
    al_str -> str_initial
    al_f64 = channel_read_write_f64_b
    al_u32 = channel_read_write_u32_b
    al_i64 = channel_read_write_i64_b
    al_str = channel_read_write_str_b
    al_f64 -> f64_final
    al_u32 -> u32_final
    al_i64 -> i64_final
    al_str -> str_final
}

// ────────────────────────────── ChannelRead ────────────────────────────
vars_start => channel_read_main_sequence()

sequence channel_read_main_sequence() {
    r_f64 := channel_read_f64 + 1.0
    r_u32 := channel_read_u32 + 1
    r_i64 := channel_read_i64 + 1
    r_str := channel_read_str + "!"
    r_bool := not channel_read_bool
    r_f64 -> f64_initial
    r_u32 -> u32_initial
    r_i64 -> i64_initial
    r_str -> str_initial
    r_f64 = channel_read_f64 + 100.0
    r_u32 = channel_read_u32 + 10
    r_i64 = channel_read_i64 + 10
    r_str = channel_read_str + "?"
    r_f64 -> f64_final
    r_u32 -> u32_final
    r_i64 -> i64_final
    r_str -> str_final
    r_bool -> bool_initial
    r_bool = channel_read_bool
    r_bool -> bool_final
}

// ─────────── variable inherited into an anonymous stage/sequence ────────────
vars_start => inherit_main()

sequence inherit_main() {
    vc f64 := 0.0

    stage inherit_load {
        inherit_in -> vc
        inherit_to_run_cmd => inherit_run
    }

    stage inherit_run {
        1 => inline stage {
            vc -> inherit_out_anonymous_stage
            f"vc={vc}" -> inherit_out_anonymous_fmt
        }
        1 => inline sequence {
            vc -> inherit_out_anonymous_seq
        }
    }
}

// ─────────────────────────── top-level scope ───────────────────────────
top_literal str := "top"

vars_start => toplevel_seq_reader()
vars_start => toplevel_stage_reader()

sequence toplevel_seq_reader() {
    top_literal -> toplevel_from_seq
}

stage toplevel_stage_reader() {
    top_literal -> toplevel_from_stage
}

// ────────────────────────── stage-scoped var ───────────────────────────
vars_start => stage_scope_main()

stage stage_scope_main() {
    ss_var str := "stage"
    ss_var -> stage_scoped_out
}

// ── channel-read/write & channel-read inherited into a nested anonymous body ──
vars_start => inherit_kind_main()

sequence inherit_kind_main() {
    ik_channel_read_write := inherit_channel_read_write_src
    ik_channel_read := inherit_channel_read_src + "!"

    inline stage {
        ik_channel_read_write -> inherit_channel_read_write_direct
        f"a={ik_channel_read_write}" -> inherit_channel_read_write_fmt
        ik_channel_read -> inherit_channel_read_direct
    }
}

// ────────────── scope-entry reset across nested re-entry ────────────────
vars_start => reset_matrix_main()

sequence reset_matrix_main() {
    counter_1 i64 := 0
    counter_2 i64 $= 0
    counter_6 i64 $= 2 + 3

    stage s1 {
        counter_3 i64 := 0
        counter_4 i64 $= 5
        counter_5 i64 $= 0
        counter_7 i64 $= 2 + 3

        1 => counter_1 + 1 => counter_1
        1 => counter_2 + 1 => counter_2
        1 => counter_3 + 1 => counter_3
        1 => counter_4 + 1 => counter_4
        1 => counter_5 + 1 => counter_5
        1 => counter_6 + 1 => counter_6
        1 => counter_7 + 1 => counter_7

        counter_1 -> counter_out_1
        counter_2 -> counter_out_2
        counter_3 -> counter_out_3
        counter_4 -> counter_out_4
        counter_5 -> counter_out_5
        counter_6 -> counter_out_6
        counter_7 -> counter_out_7

        counter_5 >= 3 => reset_done_stage
        time.wait(100ms) => s2
    }
    stage s2 {
        1 => s1
    }
    stage reset_done_stage {
        1 -> reset_done
    }
}

// ─────────────── reassignment across jumps (skip + reorder) ───────────────
vars_start => reassign_main()

sequence reassign_main() {
    // Five reassignables on one jump path: rx channel-read, ra channel-read/write
    // read, wa channel-read/write write, rc literal, rs stateful. Each stage mutates
    // its vars (first block) then emits the readable ones (second block); wa is
    // write-only.
    rx str := "init: " + rx_src
    ra := ch_init
    wa := wa_init
    rc str := "init"
    rs str $= "init"
    rb bool := true

    stage r_entry {
        // initial bindings; "entry" -> wa_init
        "entry" -> wa

        rx -> rx_out
        ra -> ra_out
        rc -> rc_out
        rs -> rs_out
        rb -> rb_out

        e_to_b >= 1 => r_b
        e_to_c >= 1 => r_c
    }
    stage r_a {
        // jumped back from r_c; out-of-order "a" -> live wa_c
        rx = "a: " + rx_src
        "a" -> wa

        rx -> rx_out
        ra -> ra_out
        rc -> rc_out
        rs -> rs_out
        rb -> rb_out
        rb = true

        a_to_d >= 1 => r_d
    }
    stage r_b {
        // skipped on this path (the e_to_b branch)
        rx = "b: " + rx_src
        ra = chb
        wa = wa_b
        rc = "b"
        rs = "b"

        rx -> rx_out
        ra -> ra_out
        rc -> rc_out
        rs -> rs_out
        rb -> rb_out
        rb = false
    }
    stage r_c {
        // rebind ra -> chc, wa -> wa_c
        rx = "c: " + rx_src
        ra = chc
        wa = wa_c
        rc = "c"
        rs = "c"

        rx -> rx_out
        ra -> ra_out
        rc -> rc_out
        rs -> rs_out
        rb -> rb_out
        rb = false

        c_to_a >= 1 => r_a
    }
    stage r_d {
        // rebind ra -> chd, wa -> wa_d
        rx = "d: " + rx_src
        ra = chd
        wa = wa_d
        rc = "d"
        rs = "d"

        rx -> rx_out
        ra -> ra_out
        rc -> rc_out
        rs -> rs_out
        rb -> rb_out
        rb = false

        d_to_e >= 1 => r_e
    }
    stage r_e {
            // forward: "e" -> wa_d (rebound in r_d)
        rx = "e: " + rx_src
        "e" -> wa

        rx -> rx_out
        ra -> ra_out
        rc -> rc_out
        rs -> rs_out
        rb -> rb_out
        rb = true
    }
}

// ──────────────────── value variables as brace inputs ────────────────────
vars_start => input_value_main()

func suffix(tag str) {s str} str {
    return s + ":" + tag
}
sequence input_value_main() {
    label str := "first"
    input_value_src -> suffix(tag=label) -> input_value_out
    label = "second"
    input_value_src -> suffix(tag=label) -> input_value_out
}

// ──────────────────── channel aliases as brace inputs ────────────────────
vars_start => input_alias_main()

func chan_reader(channel chan str) {n u8} str {
    return channel
}

func chan_writer(channel chan str) {value str} str {
    channel = value
    return value
}

sequence input_alias_main() {
    rd_alias := alias_src_a
    wr_alias := alias_dst_a

    rd_alias -> alias_probe
    alias_fire -> chan_reader(channel=rd_alias) -> alias_out
    alias_write_src -> chan_writer(channel=wr_alias)

    rd_alias = alias_src_b
    wr_alias = alias_dst_b

    rd_alias -> alias_probe
    alias_fire -> chan_reader(channel=rd_alias) -> alias_out
    alias_write_src -> chan_writer(channel=wr_alias)
}

// ──────────────────── channels as the value of an input ───────────────────
vars_start => input_chan_main()

func halve(x i64) i64 {
    return x / 2
}

halve(input_chan_src) -> input_chan_first_out
input_chan_fire -> pass_through(input_chan_src) -> input_chan_fired_out

sequence input_chan_main() {
    src_alias := input_chan_src
    stage input_chan_hold {
        1 -> input_chan_ready
        input_chan_fire -> pass_through(src_alias) -> input_chan_alias_out
    }
}

// ───────────────────────── calls that start a flow ────────────────────────
func median3() {a i64, b i64, c i64} i64 {
    if (a - b) * (c - a) >= 0 {
        return a
    } else if (b - a) * (c - b) >= 0 {
        return b
    }
    return c
}

median3(call_src_a, call_src_b, call_src_c) -> call_median_out
len(call_text_src) -> call_len_out

// ───────────────── literals written to a channel alias ──────────────────
vars_start => alias_literal_main()

sequence alias_literal_main() {
    lit_alias := alias_lit_a
    1 -> lit_alias
    lit_alias = alias_lit_b
    2 -> lit_alias
}

// ──────────── falsy values written to an alias and a literal ────────────
vars_start => falsy_seq_alias_u8_main()
vars_start => falsy_seq_alias_bool_main()
vars_start => falsy_seq_alias_str_main()
vars_start => falsy_seq_assign_u8_main()
vars_start => falsy_seq_assign_bool_main()
vars_start => falsy_seq_assign_str_main()
vars_start => falsy_seq_flow_u8_main()
vars_start => falsy_seq_flow_bool_main()
vars_start => falsy_seq_flow_str_main()
vars_start => falsy_seq_copy_u8_main()
vars_start => falsy_seq_copy_bool_main()
vars_start => falsy_seq_copy_str_main()
vars_start => falsy_stg_main()

sequence falsy_seq_alias_u8_main() {
    falsy_seq_alias_u8_v := falsy_seq_alias_u8
    1 -> falsy_seq_alias_u8_v
    inline stage { falsy_go => next }
    0 -> falsy_seq_alias_u8_v
    1 -> falsy_seq_alias_u8_done
}

sequence falsy_seq_alias_bool_main() {
    falsy_seq_alias_bool_v := falsy_seq_alias_bool
    true -> falsy_seq_alias_bool_v
    inline stage { falsy_go => next }
    false -> falsy_seq_alias_bool_v
    1 -> falsy_seq_alias_bool_done
}

sequence falsy_seq_alias_str_main() {
    falsy_seq_alias_str_v := falsy_seq_alias_str
    "x" -> falsy_seq_alias_str_v
    inline stage { falsy_go => next }
    "" -> falsy_seq_alias_str_v
    1 -> falsy_seq_alias_str_done
}

sequence falsy_seq_assign_u8_main() {
    falsy_seq_assign_u8_v u8 := 1
    falsy_seq_assign_u8_v -> falsy_seq_assign_u8
    inline stage { falsy_go => next }
    falsy_seq_assign_u8_v = 0
    falsy_seq_assign_u8_v -> falsy_seq_assign_u8
}

sequence falsy_seq_assign_bool_main() {
    falsy_seq_assign_bool_v bool := true
    falsy_seq_assign_bool_v -> falsy_seq_assign_bool
    inline stage { falsy_go => next }
    falsy_seq_assign_bool_v = false
    falsy_seq_assign_bool_v -> falsy_seq_assign_bool
}

sequence falsy_seq_assign_str_main() {
    falsy_seq_assign_str_v str := "x"
    falsy_seq_assign_str_v -> falsy_seq_assign_str
    inline stage { falsy_go => next }
    falsy_seq_assign_str_v = ""
    falsy_seq_assign_str_v -> falsy_seq_assign_str
}

sequence falsy_seq_flow_u8_main() {
    falsy_seq_flow_u8_v u8 := 1
    falsy_seq_flow_u8_v -> falsy_seq_flow_u8
    inline stage { falsy_go => next }
    0 -> falsy_seq_flow_u8_v
    falsy_seq_flow_u8_v -> falsy_seq_flow_u8
}

sequence falsy_seq_flow_bool_main() {
    falsy_seq_flow_bool_v bool := true
    falsy_seq_flow_bool_v -> falsy_seq_flow_bool
    inline stage { falsy_go => next }
    false -> falsy_seq_flow_bool_v
    falsy_seq_flow_bool_v -> falsy_seq_flow_bool
}

sequence falsy_seq_flow_str_main() {
    falsy_seq_flow_str_v str := "x"
    falsy_seq_flow_str_v -> falsy_seq_flow_str
    inline stage { falsy_go => next }
    "" -> falsy_seq_flow_str_v
    falsy_seq_flow_str_v -> falsy_seq_flow_str
}

sequence falsy_seq_copy_u8_main() {
    falsy_seq_copy_u8_src u8 := 1
    falsy_seq_copy_u8_v u8 := 1
    falsy_seq_copy_u8_v -> falsy_seq_copy_u8
    inline stage { falsy_go => next }
    falsy_seq_copy_u8_src = 0
    falsy_seq_copy_u8_src -> falsy_seq_copy_u8_v
    falsy_seq_copy_u8_v -> falsy_seq_copy_u8
}

sequence falsy_seq_copy_bool_main() {
    falsy_seq_copy_bool_src bool := true
    falsy_seq_copy_bool_v bool := true
    falsy_seq_copy_bool_v -> falsy_seq_copy_bool
    inline stage { falsy_go => next }
    falsy_seq_copy_bool_src = false
    falsy_seq_copy_bool_src -> falsy_seq_copy_bool_v
    falsy_seq_copy_bool_v -> falsy_seq_copy_bool
}

sequence falsy_seq_copy_str_main() {
    falsy_seq_copy_str_src str := "x"
    falsy_seq_copy_str_v str := "x"
    falsy_seq_copy_str_v -> falsy_seq_copy_str
    inline stage { falsy_go => next }
    falsy_seq_copy_str_src = ""
    falsy_seq_copy_str_src -> falsy_seq_copy_str_v
    falsy_seq_copy_str_v -> falsy_seq_copy_str
}

sequence falsy_stg_main() {
    falsy_stg_alias_u8_v := falsy_stg_alias_u8
    falsy_stg_alias_bool_v := falsy_stg_alias_bool
    falsy_stg_alias_str_v := falsy_stg_alias_str
    falsy_stg_assign_u8_v u8 := 1
    falsy_stg_assign_bool_v bool := true
    falsy_stg_assign_str_v str := "x"
    falsy_stg_flow_u8_v u8 := 1
    falsy_stg_flow_bool_v bool := true
    falsy_stg_flow_str_v str := "x"
    falsy_stg_copy_u8_src u8 := 1
    falsy_stg_copy_u8_v u8 := 1
    falsy_stg_copy_bool_src bool := true
    falsy_stg_copy_bool_v bool := true
    falsy_stg_copy_str_src str := "x"
    falsy_stg_copy_str_v str := "x"

    stage falsy_stg_before {
        1 -> falsy_stg_alias_u8_v
        true -> falsy_stg_alias_bool_v
        "x" -> falsy_stg_alias_str_v
        falsy_stg_assign_u8_v -> falsy_stg_assign_u8
        falsy_stg_assign_bool_v -> falsy_stg_assign_bool
        falsy_stg_assign_str_v -> falsy_stg_assign_str
        falsy_stg_flow_u8_v -> falsy_stg_flow_u8
        falsy_stg_flow_bool_v -> falsy_stg_flow_bool
        falsy_stg_flow_str_v -> falsy_stg_flow_str
        falsy_stg_copy_u8_v -> falsy_stg_copy_u8
        falsy_stg_copy_bool_v -> falsy_stg_copy_bool
        falsy_stg_copy_str_v -> falsy_stg_copy_str
        falsy_go => next
    }
    stage falsy_stg_after {
        0 -> falsy_stg_alias_u8_v
        false -> falsy_stg_alias_bool_v
        "" -> falsy_stg_alias_str_v
        falsy_stg_assign_u8_v = 0
        falsy_stg_assign_bool_v = false
        falsy_stg_assign_str_v = ""
        0 -> falsy_stg_flow_u8_v
        false -> falsy_stg_flow_bool_v
        "" -> falsy_stg_flow_str_v
        falsy_stg_copy_u8_src = 0
        falsy_stg_copy_bool_src = false
        falsy_stg_copy_str_src = ""
        falsy_stg_copy_u8_src -> falsy_stg_copy_u8_v
        falsy_stg_copy_bool_src -> falsy_stg_copy_bool_v
        falsy_stg_copy_str_src -> falsy_stg_copy_str_v
        falsy_stg_assign_u8_v -> falsy_stg_assign_u8
        falsy_stg_assign_bool_v -> falsy_stg_assign_bool
        falsy_stg_assign_str_v -> falsy_stg_assign_str
        falsy_stg_flow_u8_v -> falsy_stg_flow_u8
        falsy_stg_flow_bool_v -> falsy_stg_flow_bool
        falsy_stg_flow_str_v -> falsy_stg_flow_str
        falsy_stg_copy_u8_v -> falsy_stg_copy_u8
        falsy_stg_copy_bool_v -> falsy_stg_copy_bool
        falsy_stg_copy_str_v -> falsy_stg_copy_str
    }
}

// ─────────────────── conditional write to a variable ────────────────────
vars_start => cond_write_main()
cond_write_src -> cond_write_seen

sequence cond_write_main() {
    cond_write_v u8 := 1
    1 -> cond_write_ready
    cond_write_src => cond_write_v
    cond_write_v -> cond_write_out
}

// ──────────────────────── computed initializers ─────────────────────────
top_computed i64 := 2 + 3
vars_start => toplevel_computed_reader()
vars_start => computed_main()

sequence toplevel_computed_reader() {
    top_computed -> computed_top_out
}

func pass_through(v i64) {n u8} i64 {
    return v
}

func stamp(t i64 ns) {n u8} i64 ns {
    return t
}

computed_now_fire -> stamp(time.now()) -> computed_now_out

sequence computed_main() {
    seed i64 := 0
    persisted i64 $= 2 + 3
    started $= time.now()
    from_seed i64 $= seed + 100

    stage computed_first {
        entry i64 := seed + 1
        entered := time.now()
        stage_kept i64 $= seed + 50
        entry -> computed_entry_out
        stage_kept = stage_kept + 1
        stage_kept -> computed_stage_kept_out
        persisted = persisted + 1
        started = started + 1
        persisted -> computed_stateful_out
        from_seed -> computed_scoped_out
        computed_fire -> pass_through(entry * 2) -> computed_input_out
        computed_fire -> started + 0 -> computed_started_out
        computed_fire -> entered + 0 -> computed_entered_out
        computed_to_second => computed_second
    }
    stage computed_second {
        1 -> computed_second_ready
        seed = seed + 10
        computed_to_first => computed_first
    }
}

vars_start => inline sequence {
    stamp_entry $= time.now()
    stamp_entry -> stamp_control_out
    stage stamp_1 {
        stamp_1_time $= time.now()
        stamp_1_time -> stamp_out_1
        time.wait(100ms) => next
    }
    stage stamp_2 {
        stamp_2_time $= time.now()
        stamp_2_time -> stamp_out_2
        time.wait(100ms) => next
    }
    stage stamp_3 {
        stamp_3_time $= time.now()
        stamp_3_time -> stamp_out_3
        time.wait(100ms) => next
    }
    stage stamp_4 {
        stamp_4_time $= time.now()
        stamp_4_time -> stamp_out_4
        time.wait(100ms) => next
    }
    stage stamp_5 {
        stamp_5_time $= time.now()
        stamp_5_time -> stamp_out_5
    }
}

computed_late_start => computed_late()
sequence computed_late() {
    late_seed i64 := 20
    late_visits i64 $= 0
    late_entries i64 $= 0
    stage late_first {
        kept i64 $= late_seed + 1
        late_entries = late_entries + 1
        late_entries -> computed_late_first_ready
        computed_late_fire -> kept + 0 -> computed_late_out
        computed_late_bump -> 7 -> kept
        computed_late_to_second => computed_late_second
    }
    stage computed_late_second {
        late_visits = late_visits + 1
        late_visits -> computed_late_second_ready
        0 -> computed_late_out
        computed_late_to_first => late_first
    }
}
"""

VAR_OUTPUTS = [
    "f64_initial",
    "u32_initial",
    "i64_initial",
    "str_initial",
    "bool_initial",
    "f64_final",
    "u32_final",
    "i64_final",
    "str_final",
    "bool_final",
]
INHERIT_OUTPUTS = [
    "inherit_out_anonymous_stage",
    "inherit_out_anonymous_fmt",
    "inherit_out_anonymous_seq",
]
SCOPE_OUTPUTS = [
    "toplevel_from_seq",
    "toplevel_from_stage",
    "stage_scoped_out",
    "inherit_channel_read_write_direct",
    "inherit_channel_read_write_fmt",
    "inherit_channel_read_direct",
]
RESET_OUTPUTS = [
    "counter_out_1",
    "counter_out_2",
    "counter_out_3",
    "counter_out_4",
    "counter_out_5",
    "counter_out_6",
    "counter_out_7",
    "reset_done",
]
REEXPR_OUTPUTS = [
    "rx_out",
    "ra_out",
    "rc_out",
    "rs_out",
    "rb_out",
    "wa_init",
    "wa_c",
    "wa_d",
]
INPUT_OUTPUTS = [
    "input_value_out",
    "alias_probe",
    "alias_out",
    "alias_dst_a",
    "alias_dst_b",
    "input_chan_ready",
    "input_chan_first_out",
    "input_chan_fired_out",
    "input_chan_alias_out",
    "call_median_out",
    "call_len_out",
]
ALIAS_LITERAL_OUTPUTS = [
    "alias_lit_a",
    "alias_lit_b",
]
FALSY_SINKS = [
    "seq_alias",
    "seq_assign",
    "seq_flow",
    "seq_copy",
    "stg_alias",
    "stg_assign",
    "stg_flow",
    "stg_copy",
]


@dataclass
class FalsyCase:
    type: str
    data_type: sy.DataType
    truthy: int | str
    falsy: int | str


FALSY_CASES = [
    FalsyCase("u8", sy.DataType.UINT8, 1, 0),
    FalsyCase("bool", sy.DataType.BOOLEAN, 1, 0),
    FalsyCase("str", sy.DataType.STRING, "x", ""),
]
FALSY_DONE = [f"falsy_seq_alias_{case.type}_done" for case in FALSY_CASES]
FALSY_CHANNELS = [
    (f"falsy_{sink}_{case.type}", case.data_type)
    for case in FALSY_CASES
    for sink in FALSY_SINKS
]
FALSY_OUTPUTS = [name for name, _ in FALSY_CHANNELS] + FALSY_DONE
COND_WRITE_OUTPUTS = [
    "cond_write_ready",
    "cond_write_seen",
    "cond_write_out",
]
COMPUTED_OUTPUTS = [
    "computed_top_out",
    "computed_entry_out",
    "computed_stateful_out",
    "computed_input_out",
    "computed_now_out",
    "computed_started_out",
    "computed_entered_out",
    "computed_scoped_out",
    "computed_stage_kept_out",
    "computed_second_ready",
    "computed_late_out",
    "computed_late_first_ready",
    "computed_late_second_ready",
    "stamp_control_out",
    "stamp_out_1",
    "stamp_out_2",
    "stamp_out_3",
    "stamp_out_4",
    "stamp_out_5",
]
OUTPUTS = (
    VAR_OUTPUTS
    + INHERIT_OUTPUTS
    + SCOPE_OUTPUTS
    + RESET_OUTPUTS
    + REEXPR_OUTPUTS
    + INPUT_OUTPUTS
    + ALIAS_LITERAL_OUTPUTS
    + FALSY_OUTPUTS
    + COND_WRITE_OUTPUTS
    + COMPUTED_OUTPUTS
)

F64_CHANNELS = [
    "channel_read_write_f64_a",
    "channel_read_write_f64_b",
    "channel_read_f64",
    "inherit_in",
    "f64_initial",
    "f64_final",
    "inherit_out_anonymous_stage",
    "inherit_out_anonymous_seq",
]
U32_CHANNELS = [
    "channel_read_write_u32_a",
    "channel_read_write_u32_b",
    "channel_read_u32",
    "u32_initial",
    "u32_final",
]
I64_CHANNELS = [
    "channel_read_write_i64_a",
    "channel_read_write_i64_b",
    "channel_read_i64",
    "i64_initial",
    "i64_final",
    "counter_out_1",
    "counter_out_2",
    "counter_out_3",
    "counter_out_4",
    "counter_out_5",
    "counter_out_6",
    "counter_out_7",
    "computed_top_out",
    "computed_entry_out",
    "computed_stateful_out",
    "computed_input_out",
    "computed_now_out",
    "computed_started_out",
    "computed_entered_out",
    "computed_scoped_out",
    "computed_stage_kept_out",
    "computed_late_out",
    "computed_late_first_ready",
    "computed_late_second_ready",
    "stamp_control_out",
    "stamp_out_1",
    "stamp_out_2",
    "stamp_out_3",
    "stamp_out_4",
    "stamp_out_5",
    "input_chan_src",
    "input_chan_first_out",
    "input_chan_fired_out",
    "input_chan_alias_out",
    "call_src_a",
    "call_src_b",
    "call_src_c",
    "call_median_out",
    "call_len_out",
]
STR_CHANNELS = [
    "call_text_src",
    "channel_read_write_str_a",
    "channel_read_write_str_b",
    "channel_read_str",
    "str_initial",
    "str_final",
    "inherit_out_anonymous_fmt",
    "toplevel_from_seq",
    "toplevel_from_stage",
    "stage_scoped_out",
    "inherit_channel_read_write_src",
    "inherit_channel_read_src",
    "inherit_channel_read_write_direct",
    "inherit_channel_read_write_fmt",
    "inherit_channel_read_direct",
    "rx_src",
    "rx_out",
    "ch_init",
    "chb",
    "chc",
    "chd",
    "wa_init",
    "wa_b",
    "wa_c",
    "wa_d",
    "ra_out",
    "rc_out",
    "rs_out",
    "input_value_src",
    "input_value_out",
    "alias_src_a",
    "alias_src_b",
    "alias_probe",
    "alias_out",
    "alias_write_src",
    "alias_dst_a",
    "alias_dst_b",
]
U8_CHANNELS = [
    "inherit_to_run_cmd",
    "reset_done",
    "e_to_c",
    "e_to_b",
    "c_to_a",
    "a_to_d",
    "d_to_e",
    "alias_fire",
    "input_chan_fire",
    "input_chan_ready",
    "alias_lit_a",
    "alias_lit_b",
    "falsy_go",
    "cond_write_src",
    "cond_write_ready",
    "cond_write_seen",
    "cond_write_out",
    "computed_fire",
    "computed_now_fire",
    "computed_to_second",
    "computed_to_first",
    "computed_second_ready",
    "computed_late_start",
    "computed_late_fire",
    "computed_late_to_second",
    "computed_late_to_first",
    "computed_late_bump",
]

BOOL_CHANNELS = [
    "channel_read_bool",
    "bool_initial",
    "bool_final",
    "rb_out",
]

CHANNELS: list[tuple[str, sy.DataType]] = (
    [(name, sy.DataType.FLOAT64) for name in F64_CHANNELS]
    + [(name, sy.DataType.UINT8) for name in U8_CHANNELS]
    + [(name, sy.DataType.UINT32) for name in U32_CHANNELS]
    + [(name, sy.DataType.INT64) for name in I64_CHANNELS]
    + [(name, sy.DataType.STRING) for name in STR_CHANNELS]
    + [(name, sy.DataType.BOOLEAN) for name in BOOL_CHANNELS]
    + [(name, sy.DataType.UINT8) for name in FALSY_DONE]
    + FALSY_CHANNELS
)


class Variables(ArcCase):
    """Runtime coverage for scoped Arc variables and channel read/write variables.

    Literal, ChannelReadWrite, and ChannelRead variables across the f64/u32/i64/str data
    types, each read to its own channel, plus reassignment (literal overwrite,
    channel read/write rebind, channel-read re-express), inheritance into anonymous
    bodies, and variables as brace inputs (value and chan params, reassignment tracked).
    """

    arc_source = ARC_VARIABLES_SOURCE
    arc_name_prefix = "ArcVariables"
    start_cmd_channel = "vars_start"
    subscribe_channels = OUTPUTS

    def setup(self) -> None:
        create_virtual_channels(self.client, CHANNELS)
        super().setup()

    def verify_sequence_execution(self) -> None:
        self._verify_literal()
        self._verify_channel_read_write()
        self._verify_channel_read()
        self._verify_anonymous_inheritance()
        self._verify_top_level_scope()
        self._verify_stage_scope()
        self._verify_kind_inheritance()
        self._verify_scope_reset_matrix()
        self._verify_reexpr()
        self._verify_value_inputs()
        self._verify_alias_inputs()
        self._verify_channel_inputs()
        self._verify_flow_calls()
        self._verify_alias_literal()
        self._verify_falsy_writes()
        self._verify_conditional_write()
        self._verify_computed()
        self._verify_stage_stamps()

    def _verify_literal(self) -> None:
        self.log("=== Literal ===")
        self.wait_for_eq("f64_initial", 10.0)
        self.wait_for_eq("u32_initial", 7)
        self.wait_for_eq("i64_initial", -5)
        self.wait_for_eq("str_initial", "hi")
        self.wait_for_eq("bool_initial", 1)
        self.wait_for_eq("f64_final", 42.0)
        self.wait_for_eq("u32_final", 99)
        self.wait_for_eq("i64_final", -100)
        self.wait_for_eq("str_final", "bye")
        self.wait_for_eq("bool_final", 1)

    def _verify_channel_read_write(self) -> None:
        self.log("=== ChannelAlias ===")
        self.writer.write("channel_read_write_f64_a", 1.5)
        self.writer.write("channel_read_write_u32_a", 2)
        self.writer.write("channel_read_write_i64_a", -3)
        self.writer.write("channel_read_write_str_a", "a")
        self.wait_for_eq("f64_initial", 1.5)
        self.wait_for_eq("u32_initial", 2)
        self.wait_for_eq("i64_initial", -3)
        self.wait_for_eq("str_initial", "a")

        self.writer.write("channel_read_write_f64_b", 9.0)
        self.writer.write("channel_read_write_u32_b", 8)
        self.writer.write("channel_read_write_i64_b", -7)
        self.writer.write("channel_read_write_str_b", "b")
        self.wait_for_eq("f64_final", 9.0)
        self.wait_for_eq("u32_final", 8)
        self.wait_for_eq("i64_final", -7)
        self.wait_for_eq("str_final", "b")

    def _verify_channel_read(self) -> None:
        self.log("=== Reactive ===")
        self.writer.write("channel_read_f64", 2.0)
        self.writer.write("channel_read_u32", 5)
        self.writer.write("channel_read_i64", -4)
        self.writer.write("channel_read_str", "x")
        self.wait_for_eq("f64_initial", 3.0)
        self.wait_for_eq("u32_initial", 6)
        self.wait_for_eq("i64_initial", -3)
        self.wait_for_eq("str_initial", "x!")

        self.writer.write("channel_read_f64", 2.0)
        self.writer.write("channel_read_u32", 5)
        self.writer.write("channel_read_i64", -4)
        self.writer.write("channel_read_str", "x")
        self.wait_for_eq("f64_final", 102.0)
        self.wait_for_eq("u32_final", 15)
        self.wait_for_eq("i64_final", 6)
        self.wait_for_eq("str_final", "x?")

        # The literal section left both bool outputs at 1, so expect 0 from each. The
        # sequence runs one step at a time: the bool_initial step takes the first
        # write, and the bool_final step waits for the next one.
        self.writer.write("channel_read_bool", 1)
        self.wait_for_eq("bool_initial", 0)
        self.writer.write("channel_read_bool", 0)
        self.wait_for_eq("bool_final", 0)

    def _verify_anonymous_inheritance(self) -> None:
        self.log("=== inherited into anonymous stage/sequence ===")
        self.writer.write("inherit_in", 12.0)
        self.writer.write("inherit_to_run_cmd", 1)
        self.wait_for_eq("inherit_out_anonymous_seq", 12.0)
        self.wait_for_eq("inherit_out_anonymous_stage", 12.0)
        self.wait_for_eq("inherit_out_anonymous_fmt", "vc=12")

    def _verify_top_level_scope(self) -> None:
        self.log("=== top-level scope ===")
        self.wait_for_eq("toplevel_from_seq", "top")
        self.wait_for_eq("toplevel_from_stage", "top")

    def _verify_stage_scope(self) -> None:
        self.log("=== stage-scoped var ===")
        self.wait_for_eq("stage_scoped_out", "stage")

    def _verify_kind_inheritance(self) -> None:
        self.log(
            "=== channel-read/write & channel-read inherited into a nested stage ==="
        )
        self.writer.write("inherit_channel_read_write_src", "A")
        self.writer.write("inherit_channel_read_src", "R")
        self.wait_for_eq("inherit_channel_read_write_direct", "A")
        self.wait_for_eq("inherit_channel_read_write_fmt", "a=A")
        self.wait_for_eq("inherit_channel_read_direct", "R!")

    def _verify_scope_reset_matrix(self) -> None:
        self.log("=== scope-entry reset across nested re-entry ===")
        self.wait_for_eq("reset_done", 1)
        self.wait_for_eq("counter_out_3", 1)
        self.wait_for_eq("counter_out_1", 3)
        self.wait_for_eq("counter_out_2", 3)
        self.wait_for_eq("counter_out_4", 8)
        self.wait_for_eq("counter_out_5", 3)
        self.wait_for_eq("counter_out_6", 8)
        self.wait_for_eq("counter_out_7", 8)

    def _verify_reexpr(self) -> None:
        self.log("=== reassignment across jumps (skip + reorder) ===")
        # reassign_main drives five reassignable variables through one jump path,
        # entry -> c -> a -> d -> e (skipping b), so each is exercised across the
        # out-of-order jump back into r_a (earlier in source than r_c / r_d):
        #   rx: channel-read re-expr    ra: channel-read/write read
        #   rc: literal re-expr    wa: channel-read/write write
        #   rs: stateful re-expr
        # Reads (rx / ra / rc / rs) converge on the live binding every stage. wa
        # writes are one-shot, so each lands a stage after its rebind (a same-stage
        # rebind+write races - all nodes in a stage fire at once): "entry" -> wa_init,
        # out-of-order "a" -> wa_c, forward "e" -> wa_d, then a sweep proves no leak.

        # entry: seed initial values; "entry" lands in the initial binding wa_init.
        self.writer.write("rx_src", "1")
        self.writer.write("ch_init", "init")
        self.wait_for_eq("rx_out", "init: 1")
        self.wait_for_eq("rc_out", "init")
        self.wait_for_eq("rs_out", "init")
        self.wait_for_eq("ra_out", "init")
        self.wait_for_eq("rb_out", 1)
        self.wait_for_eq("wa_init", "entry")

        # c: rebind ra -> chc and wa -> wa_c; reads reflect the new bindings.
        self.writer.write("e_to_c", 1)
        self.writer.write("rx_src", "2")
        self.writer.write("chc", "c1")
        self.wait_for_eq("rx_out", "c: 2")
        self.wait_for_eq("rc_out", "c")
        self.wait_for_eq("rs_out", "c")
        self.wait_for_eq("ra_out", "c1")
        self.wait_for_eq("rb_out", 0)

        # a: jump back to the earlier-in-source r_a. Reads still track chc, and the
        # out-of-order "a" write lands in the live wa_c, not the baked wa_init.
        self.writer.write("c_to_a", 1)
        self.writer.write("rx_src", "3")
        self.writer.write("chc", "c2")
        self.wait_for_eq("rx_out", "a: 3")
        self.wait_for_eq("rc_out", "c")
        self.wait_for_eq("rs_out", "c")
        self.wait_for_eq("ra_out", "c2")
        self.wait_for_eq("rb_out", 1)
        self.wait_for_eq("wa_c", "a")

        # d: rebind ra -> chd and wa -> wa_d.
        self.writer.write("a_to_d", 1)
        self.writer.write("rx_src", "4")
        self.writer.write("chd", "d")
        self.wait_for_eq("rx_out", "d: 4")
        self.wait_for_eq("rc_out", "d")
        self.wait_for_eq("rs_out", "d")
        self.wait_for_eq("ra_out", "d")
        self.wait_for_eq("rb_out", 0)

        # e: forward "e" write lands in wa_d; sweep confirms wa_c / wa_init intact.
        self.writer.write("d_to_e", 1)
        self.writer.write("rx_src", "5")
        self.wait_for_eq("rx_out", "e: 5")
        self.wait_for_eq("rb_out", 1)
        self.wait_for_eq("wa_d", "e")
        self.wait_for_eq("wa_c", "a")
        self.wait_for_eq("wa_init", "entry")

    def _verify_value_inputs(self) -> None:
        self.log("=== value variables as brace inputs ===")
        self.writer.write("input_value_src", "a")
        self.wait_for_eq("input_value_out", "a:first")

        self.writer.write("input_value_src", "b")
        self.wait_for_eq("input_value_out", "b:second")

    def _verify_alias_inputs(self) -> None:
        self.log("=== channel aliases as brace inputs ===")
        self.writer.write("alias_src_a", "s1")
        self.wait_for_eq("alias_probe", "s1")
        self.writer.write("alias_fire", 1)
        self.wait_for_eq("alias_out", "s1")
        self.writer.write("alias_write_src", "w1")
        self.wait_for_eq("alias_dst_a", "w1")

        self.writer.write("alias_src_b", "s2")
        self.wait_for_eq("alias_probe", "s2")
        self.writer.write("alias_fire", 1)
        self.wait_for_eq("alias_out", "s2")
        self.writer.write("alias_write_src", "w2")
        self.wait_for_eq("alias_dst_b", "w2")
        self.wait_for_eq("alias_dst_a", "w1")

    def _verify_channel_inputs(self) -> None:
        self.log("=== channels as the value of an input ===")
        self.wait_for_eq("input_chan_ready", 1)
        for value in (10, 40):
            self.writer.write("input_chan_src", value)
            self.wait_for_eq("input_chan_first_out", value // 2)
            self.writer.write("input_chan_fire", 1)
            self.wait_for_eq("input_chan_fired_out", value)
            self.wait_for_eq("input_chan_alias_out", value)

    def _verify_flow_calls(self) -> None:
        self.log("=== calls that start a flow ===")
        for name, value in (("a", 1), ("b", 2), ("c", 3)):
            self.writer.write(f"call_src_{name}", value)
        self.wait_for_eq("call_median_out", 2)
        self.writer.write("call_src_a", 10)
        self.wait_for_eq("call_median_out", 3)
        self.writer.write("call_src_b", 20)
        self.wait_for_eq("call_median_out", 10)
        self.writer.write("call_text_src", "abcd")
        self.wait_for_eq("call_len_out", 4)

    def _verify_alias_literal(self) -> None:
        self.log("=== literals written to a channel alias ===")
        self.wait_for_eq("alias_lit_a", 1)
        self.wait_for_eq("alias_lit_b", 2)

    def _verify_falsy_writes(self) -> None:
        self.log("=== falsy values written to an alias and a literal ===")
        for case in FALSY_CASES:
            for sink in FALSY_SINKS:
                self.wait_for_eq(f"falsy_{sink}_{case.type}", case.truthy)
        self.writer.write("falsy_go", 1)
        for case in FALSY_CASES:
            for sink in FALSY_SINKS:
                self.wait_for_eq(f"falsy_{sink}_{case.type}", case.falsy)
        for done in FALSY_DONE:
            self.wait_for_eq(done, 1)

    def _verify_conditional_write(self) -> None:
        self.log("=== conditional write to a variable ===")
        self.wait_for_eq("cond_write_ready", 1)
        self.writer.write("cond_write_src", 0)
        self.wait_for_eq("cond_write_seen", 0)
        self.writer.write("cond_write_src", 7)
        self.wait_for_eq("cond_write_out", 7)

    def _verify_stage_stamps(self) -> None:
        self.log("=== stateful stamps on stage entry ===")
        self.wait_for_gt("stamp_control_out", 0)
        stamps = [int(self.read_tlm("stamp_control_out", 0))]
        for i in range(1, 6):
            self.wait_for_gt(f"stamp_out_{i}", 0)
            stamps.append(int(self.read_tlm(f"stamp_out_{i}", 0)))
        if stamps[1] < stamps[0]:
            self.fail("the first stage stamp must not precede the sequence entry")
        for prev, cur in itertools.pairwise(stamps[1:]):
            delta = sy.TimeSpan(cur - prev)
            if delta < 90 * sy.TimeSpan.MILLISECOND:
                self.fail(f"stage stamps {delta} apart, expected about 100ms")

    def _verify_computed(self) -> None:
        self.log("=== computed initializers ===")
        self.wait_for_eq("computed_top_out", 5)
        # First entry: entry samples seed=0; the statefuls ran once on entry, so
        # from_seed read seed=0 and the stage incremented persisted.
        self.wait_for_eq("computed_entry_out", 1)
        self.wait_for_eq("computed_stateful_out", 6)
        self.wait_for_eq("computed_scoped_out", 100)
        self.wait_for_eq("computed_stage_kept_out", 51)
        self.writer.write("computed_fire", 1)
        self.wait_for_eq("computed_input_out", 2)
        self.wait_for_gt("computed_started_out", 0)
        self.wait_for_gt("computed_entered_out", 0)
        started = self.read_tlm("computed_started_out", 0)
        entered = self.read_tlm("computed_entered_out", 0)

        # A call input is computed when the trigger fires, not at program start.
        before = int(sy.Timestamp.now())
        self.writer.write("computed_now_fire", 1)
        self.wait_for_gt("computed_now_out", before)

        # Re-entry: seed moved to 10, so entry recomputes to 11; the statefuls keep
        # their assigned values and increment once more. The stage stamp is
        # recomputed.
        self.writer.write("computed_to_second", 1)
        self.wait_for_eq("computed_second_ready", 1)
        self.writer.write("computed_to_first", 1)
        self.wait_for_eq("computed_entry_out", 11)
        self.wait_for_eq("computed_stateful_out", 7)
        self.wait_for_eq("computed_scoped_out", 100)
        # A stage stateful keeps its written value; a re-run would read seed=10.
        self.wait_for_eq("computed_stage_kept_out", 52)
        self.writer.write("computed_fire", 1)
        self.wait_for_eq("computed_input_out", 22)
        self.wait_for_gt("computed_entered_out", entered)
        self.wait_for_eq("computed_started_out", started + 1)

        # A stage stateful initializes on the first entry from a sequence variable,
        # keeps that value across re-entry, and keeps a written value the same way.
        # The second stage clears the output, so each value after re-entry is new.
        self.writer.write("computed_late_start", 1)
        self.wait_for_eq("computed_late_first_ready", 1)
        self.writer.write("computed_late_fire", 1)
        self.wait_for_eq("computed_late_out", 21)
        self.writer.write("computed_late_to_second", 1)
        self.wait_for_eq("computed_late_second_ready", 1)
        self.wait_for_eq("computed_late_out", 0)
        self.writer.write("computed_late_to_first", 1)
        self.wait_for_eq("computed_late_first_ready", 2)
        self.writer.write("computed_late_fire", 1)
        self.wait_for_eq("computed_late_out", 21)
        self.writer.write("computed_late_bump", 1)
        self.writer.write("computed_late_fire", 1)
        self.wait_for_eq("computed_late_out", 7)
        self.writer.write("computed_late_to_second", 1)
        self.wait_for_eq("computed_late_second_ready", 2)
        self.wait_for_eq("computed_late_out", 0)
        self.writer.write("computed_late_to_first", 1)
        self.wait_for_eq("computed_late_first_ready", 3)
        self.writer.write("computed_late_fire", 1)
        self.wait_for_eq("computed_late_out", 7)
