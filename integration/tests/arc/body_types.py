#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from dataclasses import dataclass
from string import Template

import synnax as sy
from framework.utils import create_virtual_channels
from tests.arc.arc import ArcCase

# Each stage writes its own number, so a value shows the stage that a copy is at.
BODIES = """
sequence ox(at chan f32) {
    stage s1 {
        1 -> at
    }
    stage s2 {
        2 -> at
    }
    sequence s3 {
        stage open {
            3 -> at
        }
        stage close {
            4 -> at
        }
    }
}

sequence fuel(at chan f32) {
    stage s1 {
        11 -> at
    }
    sequence s3 {
        stage close {
            14 -> at
        }
    }
    stage s4 {
        15 -> at
    }
}

stage safe(at chan f32) {
    9 -> at
}
"""

# The sequence idle is private, and held is the one copy of it that the module exports.
LIBRARY_SOURCE = """
export sequence vent(at chan f32) {
    stage open {
        1 -> at
    }
    stage close {
        2 -> at
    }
    sequence purge {
        stage flow {
            3 -> at
        }
        stage stop {
            4 -> at
        }
    }
}

export stage safe(at chan f32) {
    9 -> at
}

sequence idle(at chan f32) {
    stage wait {
        5 -> at
    }
    stage work {
        6 -> at
    }
}

export held := idle(bt_mod_held)

export stage shut(v sequence vent) {
    bt_go => v.close
}

export stage flush(v sequence { sequence purge { stage stop } }) {
    bt_go => v.purge.stop
}

export stage wake(v sequence idle) {
    bt_go => v.work
}
"""

# Each type names an export of the library through the alias of the import.
RELIEF_SOURCE = Template("""
import $library as lib

export stage relief(v sequence lib.vent) {
    bt_go => v.purge.flow
}

export stage settle(done stage lib.safe) {
    bt_go => done
}
""")

# Two modules have this text, so each one exports its own sequence press.
PRESS_SOURCE = """
export sequence press(at chan f32) {
    stage open {
        1 -> at
    }
}
"""

# The stage has a wrong member, and no flow calls the stage.
UNCALLED_SOURCE = """
sequence cycle() {
    stage low {
        1 -> bt_err
    }
}

export stage skip(v sequence cycle) {
    bt_go => v.high
}
"""

# The parameter has no type, so the module compiles with a warning.
WARNED_SOURCE = """
export stage skip(v sequence) {
    bt_go => v.high
}
"""

# bt_start starts each stage, and bt_go fires the line of each stage.
AUTOMATION_SOURCE = Template("""
import $library
import $relief as rl
import $tank as mt
import $deep

authority 200
$bodies
// ──── a name ────
stage name_seq(v sequence ox) {
    bt_go => v.s2
}
stage name_stage(done stage safe) {
    bt_go => done
}
stage name_below(v sequence late) {
    bt_go => v.b
}
sequence late(at chan f32) {
    stage a {
        1 -> at
    }
    stage b {
        2 -> at
    }
}
stage name_nested(v sequence ox) {
    bt_go => v.s3.close
}
stage name_inner(v sequence ox) {
    bt_go => v.s3
}
stage name_whole(v sequence ox) {
    bt_go => v
}
name_seq_v := ox(bt_name_seq)
name_second_v := ox(bt_name_second)
name_second_w := name_second_v
name_stage_v := safe(bt_name_stage)
name_below_v := late(bt_name_below)
name_nested_v := ox(bt_name_nested)
name_inner_v := ox(bt_name_inner)
name_whole_v := ox(bt_name_whole)
bt_start => name_seq(name_seq_v)
bt_start => name_seq(name_second_w)
bt_start => name_stage(name_stage_v)
bt_start => name_below(name_below_v)
bt_start => name_nested(name_nested_v)
bt_start => name_inner(name_inner_v)
bt_start => name_whole(name_whole_v)

// ──── a list of members ────
stage list_one(v sequence { stage s2 }) {
    bt_go => v.s2
}
stage list_inner(v sequence { sequence s3 }) {
    bt_go => v.s3
}
stage list_commas(v sequence { stage s1, sequence s3 { stage close, }, }) {
    bt_go => v.s3.close
}
stage list_lines(
    v sequence {
        stage s1,
        sequence s3 {
            stage close,
        },
    },
) {
    bt_go => v.s3.close
}
list_one_v := ox(bt_list_one)
list_inner_v := fuel(bt_list_inner)
list_commas_v := ox(bt_list_commas)
list_ox_v := ox(bt_list_ox)
list_fuel_v := fuel(bt_list_fuel)
bt_start => list_one(list_one_v)
bt_start => list_inner(list_inner_v)
bt_start => list_commas(list_commas_v)
bt_start => list_lines(list_ox_v)
bt_start => list_lines(list_fuel_v)

// ──── a parameter of a sequence ────
sequence seq_name(v sequence ox) {
    stage wait {
        bt_go => v.s2
    }
}
sequence seq_list(v sequence { sequence s3 { stage open } }) {
    stage wait {
        bt_go => v.s3.open
    }
}
sequence seq_stage(done stage safe) {
    stage wait {
        bt_go => done
    }
}
seq_name_v := ox(bt_seq_name)
seq_list_v := ox(bt_seq_list)
seq_stage_v := safe(bt_seq_stage)
bt_start => seq_name(seq_name_v)
bt_start => seq_list(seq_list_v)
bt_start => seq_stage(seq_stage_v)

// ──── a parameter as an argument ────
stage inner_name(v sequence ox) {
    bt_go => v.s2
}
stage inner_list(v sequence { stage s2 }) {
    bt_go => v.s2
}
stage inner_plain(v sequence) {
    bt_go => v.s2
}
stage inner_close(v sequence { stage close }) {
    bt_go => v.close
}
stage inner_stage(target stage) {
    bt_go => target
}
stage pass_name_name(v sequence ox) {
    inner_name(v)
}
stage pass_name_list(v sequence ox) {
    inner_list(v)
}
stage pass_list_list(v sequence { stage s1, stage s2 }) {
    inner_list(v)
}
stage pass_plain_name(v sequence) {
    inner_name(v)
}
stage pass_plain_list(v sequence) {
    inner_list(v)
}
stage pass_name_plain(v sequence ox) {
    inner_plain(v)
}
stage pass_member_list(v sequence { sequence s3 { stage close } }) {
    inner_close(v.s3)
}
stage pass_member_stage(v sequence ox) {
    inner_stage(v.s2)
}
pass_name_name_v := ox(bt_pass_name_name)
pass_name_list_v := ox(bt_pass_name_list)
pass_list_list_v := ox(bt_pass_list_list)
pass_plain_name_v := ox(bt_pass_plain_name)
pass_plain_list_v := ox(bt_pass_plain_list)
pass_name_plain_v := ox(bt_pass_name_plain)
pass_member_list_v := ox(bt_pass_member_list)
pass_member_stage_v := ox(bt_pass_member_stage)
bt_start => pass_name_name(pass_name_name_v)
bt_start => pass_name_list(pass_name_list_v)
bt_start => pass_list_list(pass_list_list_v)
bt_start => pass_plain_name(pass_plain_name_v)
bt_start => pass_plain_list(pass_plain_list_v)
bt_start => pass_name_plain(pass_name_plain_v)
bt_start => pass_member_list(pass_member_list_v)
bt_start => pass_member_stage(pass_member_stage_v)

// ──── a variable of a sequence as an argument ────
sequence member_main() {
    stage hold {
        name_seq(c)
    }
    c := ox(bt_member)
}
bt_start => member_main()

// ──── a member of a variable as an argument ────
member_list_v := ox(bt_member_list)
bt_start => inner_close(member_list_v.s3)

// ──── one copy for two parameters ────
stage share_list(v sequence { sequence s3 { stage open } }) {
    bt_again => v.s3.open
}
shared := ox(bt_shared)
bt_start => shared
bt_start => name_seq(shared)
bt_start => share_list(shared)

// ──── named arguments, with a channel parameter ────
stage mixed(go chan bool, v sequence ox, done stage safe) {
    bt_again => done
    go => v.s3.open
}
mixed_v := ox(bt_mixed)
mixed_done := safe(bt_mixed_done)
bt_start => mixed(done=mixed_done, v=mixed_v, go=bt_go)
bt_start => mixed(v=mixed_v, go=bt_again, done=mixed_done)

// ──── a module ────
stage mod_name(v sequence $library.vent) {
    bt_go => v.close
}
stage mod_nested(v sequence $library.vent) {
    bt_go => v.purge.stop
}
stage mod_stage(done stage $library.safe) {
    bt_go => done
}
stage mod_list(v sequence { sequence purge { stage flow } }) {
    bt_go => v.purge.flow
}
stage mod_alias(p sequence mt.press) {
    bt_go => p.open
}
stage mod_deep(p sequence $deep_name.press) {
    bt_go => p.open
}
stage mod_member(v sequence { stage stop }) {
    bt_go => v.stop
}
sequence drain(at chan f32) {
    sequence purge {
        stage stop {
            24 -> at
        }
    }
}
mod_name_v := $library.vent(bt_mod_name)
mod_nested_v := $library.vent(bt_mod_nested)
mod_stage_v := $library.safe(bt_mod_stage)
mod_list_v := $library.vent(bt_mod_list)
mod_alias_v := mt.press(bt_mod_alias)
mod_deep_v := $deep_name.press(bt_mod_deep)
mod_shut_v := $library.vent(bt_mod_shut)
mod_flush_v := $library.vent(bt_mod_flush)
mod_drain_v := drain(bt_mod_drain)
mod_relief_v := $library.vent(bt_mod_relief)
mod_settle_v := $library.safe(bt_mod_settle)
mod_member_v := $library.vent(bt_mod_member)
bt_start => mod_name(mod_name_v)
bt_start => mod_nested(mod_nested_v)
bt_start => mod_stage(mod_stage_v)
bt_start => mod_list(mod_list_v)
bt_start => mod_alias(mod_alias_v)
bt_start => mod_deep(mod_deep_v)
bt_start => $library.shut(mod_shut_v)
bt_start => $library.flush(mod_flush_v)
bt_start => $library.flush(mod_drain_v)
bt_start => $library.wake($library.held)
bt_start => rl.relief(mod_relief_v)
bt_start => rl.settle(mod_settle_v)
bt_start => mod_member(mod_member_v.purge)

// ──── ready ────
stage ready() {
    true -> bt_ready
}
bt_start => ready()
""")

BOOL = sy.DataType.BOOLEAN
F32 = sy.DataType.FLOAT32

# The case writes these channels, and the automation reads them.
INPUTS = ["bt_start", "bt_go", "bt_again"]

# After bt_go, each copy writes the number of the stage that its line names.
AFTER_GO: dict[str, float] = {
    "bt_name_seq": 2,
    "bt_name_second": 2,
    "bt_name_stage": 9,
    "bt_name_below": 2,
    "bt_name_nested": 4,
    "bt_name_inner": 3,
    "bt_name_whole": 1,
    "bt_list_one": 2,
    "bt_list_inner": 14,
    "bt_list_commas": 4,
    "bt_list_ox": 4,
    "bt_list_fuel": 14,
    "bt_seq_name": 2,
    "bt_seq_list": 3,
    "bt_seq_stage": 9,
    "bt_pass_name_name": 2,
    "bt_pass_name_list": 2,
    "bt_pass_list_list": 2,
    "bt_pass_plain_name": 2,
    "bt_pass_plain_list": 2,
    "bt_pass_name_plain": 2,
    "bt_pass_member_list": 4,
    "bt_pass_member_stage": 2,
    "bt_member": 2,
    "bt_member_list": 4,
    "bt_shared": 2,
    "bt_mixed": 3,
    "bt_mod_name": 2,
    "bt_mod_nested": 4,
    "bt_mod_stage": 9,
    "bt_mod_list": 3,
    "bt_mod_alias": 1,
    "bt_mod_deep": 1,
    "bt_mod_shut": 2,
    "bt_mod_flush": 4,
    "bt_mod_drain": 24,
    "bt_mod_held": 6,
    "bt_mod_relief": 3,
    "bt_mod_settle": 9,
    "bt_mod_member": 4,
}

# After bt_again, the copy that two stages got moves, and the last parameter starts.
AFTER_AGAIN: dict[str, float] = {"bt_shared": 3, "bt_mixed_done": 9}

OUTPUTS = [*AFTER_GO, "bt_mixed_done", "bt_ready"]


@dataclass(frozen=True)
class Rejected:
    """An automation that must not compile, with the error and the note it gets."""

    label: str
    source: str
    error: str
    note: str = ""
    imports: str = ""


REJECTED = [
    Rejected(
        "NameOtherSequence",
        """
stage only(v sequence ox) {
    bt_go => v.s2
}
f := fuel(bt_err)
bt_start => only(f)
""",
        "argument for parameter 'v' of stage 'only' must be a 'ox' sequence",
        "'f' is a 'fuel' sequence",
    ),
    Rejected(
        "NameStep",
        """
stage guard(target stage safe) {
    bt_go => target
}
sequence main() {
    stage press {
        guard(vent)
    }
    stage vent {
        0 -> bt_err
    }
}
bt_start => main()
""",
        "argument for parameter 'target' of stage 'guard' must be a 'safe' stage",
        "'vent' is no copy of a top-level stage or sequence",
    ),
    Rejected(
        "NameMember",
        """
stage only(v sequence ox) {
    bt_go => v.s2
}
stage outer(v sequence fuel) {
    only(v.s3)
}
f := fuel(bt_err)
bt_start => outer(f)
""",
        "argument for parameter 'v' of stage 'only' must be a 'ox' sequence",
        "'v.s3' is no copy of a top-level stage or sequence",
    ),
    Rejected(
        "NameMemberOfVariable",
        """
stage only(v sequence ox) {
    bt_go => v.s2
}
x := ox(bt_err)
bt_start => only(x.s3)
""",
        "argument for parameter 'v' of stage 'only' must be a 'ox' sequence",
        "'x.s3' is no copy of a top-level stage or sequence",
    ),
    Rejected(
        "NameOtherParameter",
        """
stage only(v sequence ox) {
    bt_go => v.s2
}
stage outer(v sequence fuel) {
    only(v)
}
f := fuel(bt_err)
bt_start => outer(f)
""",
        "argument for parameter 'v' of stage 'only' must be a 'ox' sequence",
        "'v' is a 'fuel' sequence",
    ),
    Rejected(
        "NameListParameter",
        """
stage only(v sequence ox) {
    bt_go => v.s2
}
stage outer(v sequence { stage s2 }) {
    only(v)
}
x := ox(bt_err)
bt_start => outer(x)
""",
        "argument for parameter 'v' of stage 'only' must be a 'ox' sequence",
        "the type of 'v' is a list of members",
    ),
    Rejected(
        "NameNoMember",
        """
stage skip(v sequence ox) {
    bt_go => v.s9
}
""",
        "member 's9' of sequence 'ox' does not exist",
    ),
    Rejected(
        "NameNoMemberOfMember",
        """
stage skip(v sequence ox) {
    bt_go => v.s3.vent
}
""",
        "member 's3.vent' of sequence 'ox' does not exist",
    ),
    Rejected(
        "NameNotDeclared",
        """
stage skip(v sequence nope) {
    bt_go => v
}
""",
        "undefined symbol: nope",
    ),
    Rejected(
        "NameOfAStage",
        """
stage skip(v sequence safe) {
    bt_go => v
}
""",
        "'safe' is not a sequence",
    ),
    Rejected(
        "NameOfASequence",
        """
stage skip(done stage ox) {
    bt_go => done
}
""",
        "'ox' is not a stage",
    ),
    Rejected(
        "NameOfAVariable",
        """
x := ox(bt_err)
stage skip(v sequence x) {
    bt_go => v
}
""",
        "'x' is not a sequence",
    ),
    Rejected(
        "ListNoMember",
        """
stage skip(v sequence { stage s9 }) {
    bt_go => v.s9
}
x := ox(bt_err)
bt_start => skip(x)
""",
        "argument for parameter 'v' of stage 'skip' must have stage 's9'",
        "'x' is a 'ox' sequence",
    ),
    Rejected(
        "ListNoMemberOfMember",
        """
stage skip(v sequence { sequence s3 { stage open } }) {
    bt_go => v.s3.open
}
f := fuel(bt_err)
bt_start => skip(f)
""",
        "argument for parameter 'v' of stage 'skip' must have stage 's3.open'",
        "'f' is a 'fuel' sequence",
    ),
    Rejected(
        "ListOtherKind",
        """
stage skip(v sequence { sequence s1 }) {
    bt_go => v.s1
}
x := ox(bt_err)
bt_start => skip(x)
""",
        "argument for parameter 'v' of stage 'skip' must have sequence 's1'",
        "'x' is a 'ox' sequence",
    ),
    Rejected(
        "ListStep",
        """
stage skip(v sequence { stage open }) {
    bt_go => v.open
}
sequence main() {
    stage press {
        skip(s3)
    }
    sequence s3 {
        stage open {
            0 -> bt_err
        }
    }
}
bt_start => main()
""",
        "argument for parameter 'v' of stage 'skip' cannot be a step",
        "'s3' is no copy of a top-level stage or sequence",
    ),
    Rejected(
        "ListMemberOfVariable",
        """
stage skip(v sequence { stage s9 }) {
    bt_go => v.s9
}
x := ox(bt_err)
bt_start => skip(x.s3)
""",
        "argument for parameter 'v' of stage 'skip' must have stage 's9'",
        "'x.s3' is no copy of a top-level stage or sequence",
    ),
    Rejected(
        "ListSmallerParameter",
        """
stage skip(v sequence { stage s2 }) {
    bt_go => v.s2
}
stage outer(v sequence { stage s1 }) {
    skip(v)
}
x := ox(bt_err)
bt_start => outer(x)
""",
        "argument for parameter 'v' of stage 'skip' must have stage 's2'",
        "the type of 'v' is a list of members",
    ),
    Rejected(
        "ListNotInTheList",
        """
stage skip(v sequence { stage s1 }) {
    bt_go => v.s2
}
""",
        "member 's2' of the type of 'v' does not exist",
    ),
    Rejected(
        "ListNotInTheListOfAMember",
        """
stage skip(v sequence { sequence s3 { stage close } }) {
    bt_go => v.s3.open
}
""",
        "member 's3.open' of the type of 'v' does not exist",
    ),
    Rejected(
        "ListOnAStage",
        """
stage skip(done stage { stage s1 }) {
    bt_go => done
}
""",
        "a stage parameter cannot have a list of members",
    ),
    Rejected(
        "ListSameMember",
        """
stage skip(v sequence { stage s1, stage s1 }) {
    bt_go => v.s1
}
""",
        "name s1 conflicts with existing stage",
    ),
    Rejected(
        "ListEmpty",
        """
stage skip(v sequence {}) {
    bt_go => v
}
""",
        "syntax error",
    ),
    Rejected(
        "ListNoComma",
        """
stage skip(v sequence { stage s1 stage s2 }) {
    bt_go => v.s1
}
""",
        "syntax error",
    ),
    Rejected(
        "NoTypeNoMember",
        """
stage skip(v sequence) {
    bt_go => v.nope
}
x := ox(bt_err)
bt_start => skip(x)
""",
        "member 'nope' of sequence 'ox' does not exist",
        "'skip' goes to 'v.nope'",
    ),
    Rejected(
        "ModuleOtherModule",
        """
stage tank_23(p sequence mt.press) {
    bt_go => p.open
}
b := mb.press(bt_err)
bt_start => tank_23(b)
""",
        "argument for parameter 'p' of stage 'tank_23' must be a '$tank.press' "
        "sequence",
        "'b' is a '$button.press' sequence",
        imports="import ($tank as mt $button as mb)",
    ),
    Rejected(
        "ModuleNoMember",
        """
stage skip(v sequence $library.vent) {
    bt_go => v.nope
}
""",
        "member 'nope' of sequence '$library.vent' does not exist",
        imports="import $library",
    ),
    Rejected(
        "ModuleNoExport",
        """
stage skip(v sequence $library.idle) {
    bt_go => v.work
}
""",
        "not exported: 'idle' in module \"$library\"",
        imports="import $library",
    ),
]


class BodyTypes(ArcCase):
    """A stage or sequence parameter with a type takes only what the type allows.

    1. A name of a sequence, of a stage, and of a sequence that is declared below.
       A line goes to the parameter, to a stage of it, to a sequence in it, and to a
       stage of that sequence. A stage names the parameter alone on a line. A call
       passes a second name of a variable.
    2. A list of members, with and with no commas, and with a sequence that has its
       own list or none. One list takes a copy of each of two sequences.
    3. A sequence with a parameter that has a type. Its stage names the parameter.
    4. A stage passes its parameter to a second stage, for each pair of a name, a
       list, and no type. A stage passes a member of its parameter.
    5. A call passes a variable that its sequence declares, or a member of a variable.
    6. Two stages get one variable. Each line moves the one copy that runs.
    7. A call names its arguments, and one parameter is a channel.
    8. A type names an export of a module, by its path and by an alias, and one
       module is in a directory. A list takes a copy of an export. A stage of a
       module has a name or a list as the type of its parameter, and one name is of
       a sequence that the module does not export. A module names an export of a
       second module as a type.
    9. Each automation with a wrong argument, a wrong member, or a wrong type does
       not compile, and its error has the expected text.
    10. A module with a wrong member of a parameter with a type has an error, with no
        call of its stage. A module with a parameter with no type compiles.
    """

    arc_source = AUTOMATION_SOURCE.template
    arc_name_prefix = "ArcBodyTypes"
    start_cmd_channel = "bt_start"
    subscribe_channels = OUTPUTS
    paths: dict[str, str]

    def setup(self) -> None:
        create_virtual_channels(
            self.client,
            [
                *((name, BOOL) for name in [*INPUTS, "bt_ready"]),
                *((name, F32) for name in [*AFTER_GO, "bt_mixed_done", "bt_err"]),
            ],
        )
        super().setup()

    def run(self) -> None:
        self._retrieve_rack()
        library = self.load_module(LIBRARY_SOURCE, name_prefix="bt_library")
        self.paths = {
            "library": library,
            "relief": self.load_module(
                RELIEF_SOURCE.substitute(library=library), name_prefix="bt_relief"
            ),
            "tank": self.load_module(PRESS_SOURCE, name_prefix="bt_tank"),
            "button": self.load_module(PRESS_SOURCE, name_prefix="bt_button"),
            "deep": self.load_module(
                PRESS_SOURCE,
                name_prefix="bt_deep",
                parent=self.create_directory("bt_folder"),
            ),
        }
        self.paths["deep_name"] = self.paths["deep"].rsplit(".", 1)[-1]
        self.arc_name = self.load_arc(
            AUTOMATION_SOURCE.substitute(self.paths, bodies=BODIES),
            name_prefix=self.arc_name_prefix,
            trigger=self.start_cmd_channel,
        )
        self.verify_sequence_execution()

    def verify_sequence_execution(self) -> None:
        self._verify_copies()
        self._verify_rejected()
        self._verify_modules()

    def _verify_copies(self) -> None:
        self.wait_for_eq("bt_ready", 1)
        self.wait_for_eq("bt_shared", 1)
        for channel in [*AFTER_GO, "bt_mixed_done"]:
            if channel != "bt_shared" and self.read_tlm(channel) is not None:
                self.fail(f"{channel} has a value before bt_go")
        self.log("Writing bt_go=1 for each stage to go to what its parameter names")
        self.writer.write("bt_go", 1)
        for channel, value in AFTER_GO.items():
            self.wait_for_eq(channel, value)
        if self.read_tlm("bt_mixed_done") is not None:
            self.fail("bt_mixed_done has a value before bt_again")
        self.log("Writing bt_again=1 to move the shared copy and start the last stage")
        self.writer.write("bt_again", 1)
        for channel, value in AFTER_AGAIN.items():
            self.wait_for_eq(channel, value)

    def _verify_rejected(self) -> None:
        for case in REJECTED:
            self.log(f"[{case.label}] The automation must not compile")
            source, error, note = (
                Template(text).substitute(self.paths)
                for text in (case.imports + BODIES + case.source, case.error, case.note)
            )
            self._assert_configure_error(
                source,
                name_prefix=f"BodyTypes{case.label}",
                substr=error,
                expect=[note],
            )

    def _verify_modules(self) -> None:
        timeout = 10 * sy.TimeSpan.SECOND
        self.log("The module with a wrong member in a stage that no flow calls")
        uncalled = self.load_module(UNCALLED_SOURCE, name_prefix="bt_uncalled")
        status = self.wait_for_module_status(uncalled, "error", timeout)
        assert (
            "member 'high' of sequence 'cycle' does not exist" in status.description
        ), status
        self.log("The module with a parameter that has no type")
        warned = self.load_module(WARNED_SOURCE, name_prefix="bt_warned")
        self.wait_for_module_status(warned, "success", timeout)
