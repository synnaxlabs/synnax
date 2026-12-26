#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import base64
from typing import Any
from uuid import uuid4

import pytest
from pydantic import ValidationError

import synnax as sy
from tests.bus import create_write_target
from tests.task_targets import TaskTargets
from x import payload
from x.payload import Float, Integer, Unsigned
from x.testutil import assert_eventually

DBC = b"""VERSION ""

BU_: ECU

BO_ 256 EngineStatus: 8 ECU
 SG_ rpm : 0|16@1+ (0.25,0) [0|16383.75] "rpm" Vector__XXX
 SG_ temp : 16|8@1- (1,-40) [-168|87] "degC" Vector__XXX
"""


def problems_of(problems: list[sy.PathError]) -> list[tuple[str, str]]:
    """:returns: the dotted path and the message of each problem."""
    return [(".".join(p.path), str(p.error)) for p in problems]


def create_icd(name: str | None = None) -> sy.ICD:
    return sy.ICD(
        name=name if name is not None else f"ICD {uuid4()}",
        messages=[
            sy.icd.Message(
                name="Status",
                payload=sy.icd.BinaryPayload(
                    identifier=sy.icd.CANIdentifier(id=0x101, extended=False, fd=False),
                    length=8,
                    fields=[
                        sy.icd.UnsignedBinaryField(
                            name="state", start_bit=0, bit_length=8
                        ),
                        sy.icd.IntegerBinaryField(
                            name="temperature",
                            start_bit=8,
                            bit_length=16,
                            scale=0.1,
                            units="degC",
                            default=payload.Integer(250),
                        ),
                    ],
                ),
            ),
        ],
    )


@pytest.mark.icd
class TestICD:
    def test_create(self, client: sy.Synnax) -> None:
        """Should create an ICD with a CAN message."""
        name = f"ICD {uuid4()}"
        ic = client.icds.create(create_icd(name))
        assert ic.name == name
        assert len(ic.messages) == 1
        msg = ic.messages[0]
        assert msg.name == "Status"
        payload = msg.payload
        assert isinstance(payload, sy.icd.BinaryPayload)
        assert payload.identifier == sy.icd.CANIdentifier(
            id=0x101,
            extended=False,
            fd=False,
            transport=sy.icd.FrameTransport(type="frame"),
        )
        assert payload.length == 8
        assert len(payload.fields) == 2
        temp = payload.fields[1]
        assert isinstance(temp, sy.icd.IntegerBinaryField)
        assert temp.name == "temperature"
        assert temp.start_bit == 8
        assert temp.bit_length == 16
        assert temp.scale == 0.1
        assert temp.units == "degC"
        assert temp.default == Integer(250)
        keys = [msg.key, *(f.key for f in payload.fields)]
        assert len(set(keys)) == len(keys)

    def test_create_in_project(self, client: sy.Synnax) -> None:
        """Should create an ICD in a project and retrieve it by that project."""
        project = client.projects.create(name=str(uuid4()))
        ic = client.icds.create(name=f"Flow meter {uuid4()}", project=project.key)
        assert ic.project == project.key
        assert client.icds.retrieve(projects=project.key) == [ic]

    def test_create_multi_frame(self, client: sy.Synnax) -> None:
        """Should keep the transport of a CAN message."""
        identifiers = [
            sy.icd.CANIdentifier(
                id=0x18FECA00,
                extended=True,
                transport=sy.icd.J1939Transport(),
            ),
            sy.icd.CANIdentifier(
                id=0x0DF80500,
                extended=True,
                transport=sy.icd.FastPacketTransport(),
            ),
        ]
        ic = client.icds.create(
            sy.icd.ICD(
                name=f"Vessel {uuid4()}",
                messages=[
                    sy.icd.Message(
                        name=identifier.transport.type,
                        payload=sy.icd.BinaryPayload(length=43, identifier=identifier),
                    )
                    for identifier in identifiers
                ],
            )
        )
        payloads = [m.payload for m in client.icds.retrieve(key=ic.key).messages]
        assert [
            p.identifier for p in payloads if isinstance(p, sy.icd.BinaryPayload)
        ] == identifiers

    def test_create_json(self, client: sy.Synnax) -> None:
        """Should create a JSON message with each field type."""
        fields: list[sy.icd.JSONField] = [
            sy.icd.FloatJSONField(name="temp", pointer="/temp", scale=0.1),
            sy.icd.IntegerJSONField(name="delta", pointer="/delta"),
            sy.icd.UnsignedJSONField(name="count", pointer="/count"),
            sy.icd.StringJSONField(name="state", pointer="/state"),
            sy.icd.BooleanJSONField(name="armed", pointer="/armed"),
            sy.icd.TimestampJSONField(
                name="time", pointer="/ts", time_format="unix_ms"
            ),
            sy.icd.JSONJSONField(name="raw", pointer="/raw"),
            sy.icd.UUIDJSONField(name="id", pointer="/id"),
            sy.icd.BytesJSONField(name="blob", pointer="/blob"),
        ]
        match = sy.icd.UnsignedJSONMatch(pointer="/seq", value=Unsigned(2**64 - 1))
        present = sy.icd.PresentJSONMatch(pointer="/fault")
        ic = client.icds.create(
            sy.ICD(
                name=f"JSON {uuid4()}",
                messages=[
                    sy.icd.Message(
                        name="Reading",
                        payload=sy.icd.JSONPayload(match=match, fields=fields),
                    ),
                    sy.icd.Message(
                        name="Fault",
                        payload=sy.icd.JSONPayload(
                            match=present,
                            fields=[
                                sy.icd.StringJSONField(name="fault", pointer="/fault")
                            ],
                        ),
                    ),
                ],
            )
        )
        assert client.icds.retrieve(key=ic.key) == ic
        fault = ic.messages[1].payload
        assert isinstance(fault, sy.icd.JSONPayload)
        assert fault.match == present
        payload = ic.messages[0].payload
        assert isinstance(payload, sy.icd.JSONPayload)
        assert payload.match == match
        assert [type(f) for f in payload.fields] == [type(f) for f in fields]
        assert [f.pointer for f in payload.fields] == [f.pointer for f in fields]
        timestamp = payload.fields[5]
        assert isinstance(timestamp, sy.icd.TimestampJSONField)
        assert timestamp.time_format == "unix_ms"

    def test_create_json_states_and_defaults(self, client: sy.Synnax) -> None:
        """Should keep the states, enum values, and defaults of JSON fields."""
        switch = client.enumerations.create(
            name=str(uuid4()),
            entries=[
                sy.enumeration.Entry(key="off", value=0, name="Off"),
                sy.enumeration.Entry(key="on", value=1, name="On"),
            ],
        )
        fields: list[sy.icd.JSONField] = [
            sy.icd.FloatJSONField(
                name="level", pointer="/level", default=payload.Float(-1.5)
            ),
            sy.icd.IntegerJSONField(
                name="delta", pointer="/delta", default=payload.Integer(2**63 - 1)
            ),
            sy.icd.UnsignedJSONField(
                name="count", pointer="/count", default=payload.Unsigned(2**64 - 2)
            ),
            sy.icd.StringJSONField(
                name="state",
                pointer="/state",
                enum_values=[payload.StringEntry(label="on", value="ON")],
                default="OFF",
            ),
            sy.icd.BooleanJSONField(
                name="armed",
                pointer="/armed",
                states=sy.icd.States(
                    enumeration=switch.key,
                    words=[
                        sy.icd.Word(text="yes", entry="on"),
                        sy.icd.Word(text="no", entry="off"),
                    ],
                ),
                default=False,
            ),
            sy.icd.TimestampJSONField(
                name="time",
                pointer="/ts",
                time_format="unix_ns",
                default=sy.icd.ConstantTimestampDefault(value=sy.Timestamp(2**62 + 1)),
            ),
            sy.icd.TimestampJSONField(
                name="sent",
                pointer="/sent",
                time_format="iso8601",
                default=sy.icd.NowTimestampDefault(),
            ),
            sy.icd.JSONJSONField(
                name="config", pointer="/config", default='{"mode": "auto"}'
            ),
            sy.icd.UUIDJSONField(
                name="device",
                pointer="/device",
                default=sy.icd.ConstantUUIDDefault(value=uuid4()),
            ),
            sy.icd.UUIDJSONField(
                name="request",
                pointer="/request",
                default=sy.icd.RandomUUIDDefault(),
            ),
            sy.icd.BytesJSONField(name="raw", pointer="/raw", default="AQI="),
        ]
        ic = client.icds.create(
            name=f"Defaults {uuid4()}",
            messages=[
                sy.icd.Message(
                    name="Reading", payload=sy.icd.JSONPayload(fields=fields)
                )
            ],
        )
        retrieved = client.icds.retrieve(key=ic.key)
        assert retrieved == ic
        stored = retrieved.messages[0].payload
        assert isinstance(stored, sy.icd.JSONPayload)
        assert stored.fields == fields

    def test_create_exact_defaults(self, client: sy.Synnax) -> None:
        """Should keep every digit of large binary defaults and of JSON text."""
        binary: list[sy.icd.BinaryField] = [
            sy.icd.UnsignedBinaryField(
                name="max",
                bit_length=64,
                default=Unsigned(2**64 - 1),
            ),
            sy.icd.UnsignedBinaryField(
                name="odd",
                start_bit=64,
                bit_length=64,
                default=Unsigned(9007199254740993),
            ),
        ]
        text = '{"id": 9007199254740993}'
        ic = client.icds.create(
            name=f"Exact {uuid4()}",
            messages=[
                sy.icd.Message(
                    name="Frame",
                    payload=sy.icd.BinaryPayload(length=16, fields=binary),
                ),
                sy.icd.Message(
                    name="Document",
                    payload=sy.icd.JSONPayload(
                        fields=[
                            sy.icd.JSONJSONField(
                                name="doc", pointer="/doc", default=text
                            )
                        ]
                    ),
                ),
            ],
        )
        retrieved = client.icds.retrieve(key=ic.key)
        frame = retrieved.messages[0].payload
        assert isinstance(frame, sy.icd.BinaryPayload)
        assert [f.default for f in frame.fields] == [2**64 - 1, 9007199254740993]
        document = retrieved.messages[1].payload
        assert isinstance(document, sy.icd.JSONPayload)
        field = document.fields[0]
        assert isinstance(field, sy.icd.JSONJSONField)
        assert field.default == text

    def test_create_text(self, client: sy.Synnax) -> None:
        """Should create a message with a text payload."""
        ic = client.icds.create(
            name=f"Sensor {uuid4()}",
            messages=[
                sy.icd.Message(
                    name="Line",
                    payload=sy.icd.TextPayload(
                        prefix="$",
                        fields=[
                            sy.icd.TaggedTextField(name="temp", tag="T="),
                            sy.icd.DelimitedTextField(
                                name="rh", position=2, default=Float(0.5)
                            ),
                        ],
                    ),
                )
            ],
        )
        payload = ic.messages[0].payload
        assert isinstance(payload, sy.icd.TextPayload)
        assert (payload.delimiter, payload.prefix) == (",", "$")
        temp, rh = payload.fields
        assert isinstance(temp, sy.icd.TaggedTextField)
        assert (temp.name, temp.tag) == ("temp", "T=")
        assert isinstance(rh, sy.icd.DelimitedTextField)
        assert (rh.name, rh.position, rh.default) == ("rh", 2, 0.5)

    def test_parse_sync_framing(self) -> None:
        """Should decode a base64 sync sequence and fill in the sync defaults."""
        ic = sy.icd.ICD.model_validate(
            {"name": "Rig", "framing": {"type": "sync", "sync": "qlU="}}
        )
        assert ic.framing == sy.icd.SyncFraming(
            sync=b"\xaa\x55",
            length_offset=0,
            length_size="one",
            byte_order="little_endian",
            length_adjustment=0,
            checksum=None,
            max_length=65536,
        )

    @pytest.mark.parametrize(
        ("framing", "expected"),
        [
            ({"type": "delimited"}, sy.icd.DelimitedFraming(delimiter="\n")),
            ({"type": "fixed", "length": 12}, sy.icd.FixedFraming(length=12)),
            (
                {"type": "sync", "sync": "fg==", "checksum": {"algorithm": "crc32"}},
                sy.icd.SyncFraming(
                    sync=b"\x7e",
                    checksum=sy.icd.Checksum(
                        algorithm="crc32", byte_order="little_endian"
                    ),
                ),
            ),
            ({"type": "cobs"}, sy.icd.CobsFraming()),
            ({"type": "slip"}, sy.icd.SlipFraming()),
        ],
    )
    def test_parse_framing(
        self, framing: dict[str, object], expected: sy.icd.Framing
    ) -> None:
        """Should parse each kind of framing by its type."""
        ic = sy.icd.ICD.model_validate({"name": "Rig", "framing": framing})
        assert ic.framing == expected

    def test_parse_absent_framing(self) -> None:
        """Should parse a null framing as no framing."""
        ic = sy.icd.ICD.model_validate({"name": "Rig", "framing": None})
        assert ic.framing is None

    def test_reject_unknown_framing(self) -> None:
        """Should not parse a framing of an unknown type."""
        with pytest.raises(
            ValidationError, match="Input tag 'stream' found using 'type'"
        ):
            sy.icd.ICD.model_validate({"name": "Rig", "framing": {"type": "stream"}})

    @pytest.mark.parametrize(
        ("framing", "loc", "msg"),
        [
            (
                {"type": "sync", "sync": ""},
                ("sync", "sync"),
                "Data should have at least 1 byte",
            ),
            (
                {"type": "sync", "sync": "qg==", "length_size": "three"},
                ("sync", "length_size"),
                "Input should be 'one', 'two' or 'four'",
            ),
            (
                {"type": "sync", "sync": "qg==", "max_length": 0},
                ("sync", "max_length"),
                "Input should be greater than or equal to 1",
            ),
            (
                {"type": "sync", "sync": "qg==", "max_length": 65537},
                ("sync", "max_length"),
                "Input should be less than or equal to 65536",
            ),
            (
                {"type": "sync", "sync": "qg==", "byte_order": "middle_endian"},
                ("sync", "byte_order"),
                "Input should be 'little_endian' or 'big_endian'",
            ),
            (
                {
                    "type": "sync",
                    "sync": "qg==",
                    "checksum": {"algorithm": "crc32", "byte_order": "middle_endian"},
                },
                ("sync", "checksum", "byte_order"),
                "Input should be 'little_endian' or 'big_endian'",
            ),
            (
                {"type": "sync", "sync": "qg==", "checksum": {}},
                ("sync", "checksum", "algorithm"),
                "Field required",
            ),
            (
                {"type": "sync", "sync": "qg==", "checksum": {"algorithm": "crc8"}},
                ("sync", "checksum", "algorithm"),
                "Input should be 'crc16_ccitt_false', 'crc16_modbus' or 'crc32'",
            ),
            (
                {"type": "fixed", "length": 0},
                ("fixed", "length"),
                "Input should be greater than or equal to 1",
            ),
            (
                {"type": "fixed", "length": 65537},
                ("fixed", "length"),
                "Input should be less than or equal to 65536",
            ),
            (
                {"type": "delimited", "delimiter": ""},
                ("delimited", "delimiter"),
                "String should have at least 1 character",
            ),
        ],
    )
    def test_reject_invalid_framing(
        self, framing: dict[str, object], loc: tuple[str, ...], msg: str
    ) -> None:
        """Should not parse an invalid framing, and name the path of its field."""
        with pytest.raises(ValidationError) as exc:
            sy.icd.ICD.model_validate({"name": "Rig", "framing": framing})
        assert [(e["loc"], e["msg"]) for e in exc.value.errors()] == [
            (("framing", *loc), msg)
        ]

    @pytest.mark.parametrize("name", ["scale", "offset", "min", "max"])
    @pytest.mark.parametrize("value", [float("inf"), float("-inf"), float("nan")])
    def test_reject_value_not_finite(self, name: str, value: float) -> None:
        """Should not parse a scale, offset, min, or max that is not finite."""
        with pytest.raises(ValidationError) as exc:
            sy.icd.FloatJSONField.model_validate(
                {"name": "v", "pointer": "/v", name: value}
            )
        assert [(e["loc"], e["type"]) for e in exc.value.errors()] == [
            ((name,), "finite_number")
        ]

    def test_create_from_kwargs(self, client: sy.Synnax) -> None:
        """Should create an ICD from keyword arguments."""
        name = f"Kwargs {uuid4()}"
        ic = client.icds.create(
            name=name,
            messages=[sy.icd.Message(name="Mode", payload=sy.icd.BinaryPayload())],
        )
        assert ic.name == name
        assert [m.name for m in ic.messages] == ["Mode"]

    def test_create_multiple(self, client: sy.Synnax) -> None:
        """Should create multiple ICDs."""
        a = f"A {uuid4()}"
        b = f"B {uuid4()}"
        icds = client.icds.create([create_icd(a), create_icd(b)])
        assert [ic.name for ic in icds] == [a, b]
        assert icds[0].key != icds[1].key

    def test_create_existing_key(self, client: sy.Synnax) -> None:
        """Should refuse an ICD whose key exists and keep the stored ICD."""
        ic = client.icds.create(create_icd())
        with pytest.raises(sy.ValidationError, match=f"icd {ic.key} already exists"):
            client.icds.create(ic.model_copy(update={"name": "Replaced"}))
        assert client.icds.retrieve(key=ic.key).name == ic.name

    def test_create_with_problems(self, client: sy.Synnax) -> None:
        """Should store an ICD with problems that a check finds."""
        ic = client.icds.create(
            sy.ICD(
                name=f"Duplicates {uuid4()}",
                messages=[
                    sy.icd.Message(name="Mode", payload=sy.icd.BinaryPayload()),
                    sy.icd.Message(name="Mode", payload=sy.icd.BinaryPayload()),
                ],
            )
        )
        retrieved = client.icds.retrieve(key=ic.key)
        assert [m.name for m in retrieved.messages] == ["Mode", "Mode"]
        assert problems_of(client.icds.check(retrieved)) == [
            ("messages.1.name", 'duplicate message name "Mode"'),
        ]

    def test_check_valid(self, client: sy.Synnax) -> None:
        """Should find no problems in a valid ICD."""
        assert client.icds.check(create_icd()) == []

    def test_check_invalid(self, client: sy.Synnax) -> None:
        """Should return a problem at the path of every bad value."""
        ic = sy.ICD(
            name="Invalid",
            messages=[
                sy.icd.Message(name="Mode", payload=sy.icd.BinaryPayload()),
                sy.icd.Message(
                    name="Mode",
                    payload=sy.icd.BinaryPayload(
                        identifier=sy.icd.CANIdentifier(id=0x101),
                        length=8,
                        fields=[
                            sy.icd.UnsignedBinaryField(
                                name="rpm", start_bit=0, bit_length=16, scale=0
                            )
                        ],
                    ),
                ),
            ],
        )
        problems = client.icds.check(ic)
        assert problems_of(problems) == [
            ("messages.1.name", 'duplicate message name "Mode"'),
            ("messages.1.payload.fields.0.scale", "scale must be non-zero"),
        ]
        assert all(isinstance(p.error, sy.ValidationError) for p in problems)

    def test_check_does_not_save(self, client: sy.Synnax) -> None:
        """Should not store the ICD it checks."""
        ic = create_icd()
        client.icds.check(ic)
        with pytest.raises(sy.NotFoundError):
            client.icds.retrieve(key=ic.key)

    def test_retrieve_by_key(self, client: sy.Synnax) -> None:
        """Should retrieve an ICD by key."""
        ic = client.icds.create(create_icd())
        assert client.icds.retrieve(key=ic.key) == ic

    def test_retrieve_by_keys(self, client: sy.Synnax) -> None:
        """Should retrieve multiple ICDs by key."""
        a = f"A {uuid4()}"
        b = f"B {uuid4()}"
        icds = client.icds.create([create_icd(a), create_icd(b)])
        retrieved = client.icds.retrieve(keys=[ic.key for ic in icds])
        assert sorted(ic.name for ic in retrieved) == [a, b]

    def test_retrieve_order(self, client: sy.Synnax) -> None:
        """Should page through ICDs by name without regard to case."""
        token = uuid4().hex
        names = [f"{token}b", f"{token}A", f"{token}c"]
        keys = [ic.key for ic in client.icds.create([create_icd(n) for n in names])]
        order = sy.icd.Order(field="name", descending=True)
        pages: list[list[sy.ICD]] = []
        after: sy.icd.Cursor | None = None
        while page := client.icds.retrieve(
            keys=keys, order=order, after=after, limit=2
        ):
            pages.append(page)
            after = sy.icd.Cursor(key=page[-1].key, name=page[-1].name)
        assert [len(p) for p in pages] == [2, 1]
        assert [ic.name for p in pages for ic in p] == sorted(
            names, key=str.lower, reverse=True
        )

    def test_retrieve_with_search_term(self, client: sy.Synnax) -> None:
        """Should search for ICDs by name."""
        name = f"{uuid4()} ICD"
        ic = client.icds.create(create_icd(name))

        def check() -> None:
            results = client.icds.retrieve(search_term=name)
            assert ic.key in [r.key for r in results]

        assert_eventually(check)

    def test_retrieve_unused(self, client: sy.Synnax) -> None:
        """Should retrieve empty uses for an ICD that no task uses."""
        ic = client.icds.create(create_icd())
        assert client.icds.retrieve(key=ic.key, include_uses=True).uses == []
        assert client.icds.retrieve(key=ic.key).uses is None

    def test_retrieve_uses(self, client: sy.Synnax, task_targets: TaskTargets) -> None:
        """Should retrieve the tasks that use an ICD."""
        target = create_write_target(client)
        task = sy.tcp.WriteTask(
            name=f"Write {uuid4()}",
            device=task_targets.tcp_server(),
            targets=[target],
        )
        task_targets.attach(task.config)
        client.tasks.configure(task)
        res = client.icds.retrieve(keys=[target.icd], include_uses=True)
        assert [ic.uses for ic in res] == [[sy.task.resource_id(task.key)]]

    def test_rename(self, client: sy.Synnax) -> None:
        """Should rename an ICD."""
        name = f"Renamed {uuid4()}"
        ic = client.icds.create(create_icd())
        client.icds.rename(ic.key, name)
        retrieved = client.icds.retrieve(key=ic.key)
        assert retrieved.name == name
        assert retrieved.messages == ic.messages

    def test_dispatch(self, client: sy.Synnax) -> None:
        """Should rename an ICD and remove a message in one dispatch."""
        ic = client.icds.create(create_icd())
        client.icds.dispatch(
            ic.key,
            [
                sy.icd.set(sy.icd.SetPayload(path=["name"], value="Edited")),
                sy.icd.remove(
                    sy.icd.RemovePayload(path=["messages"], key=str(ic.messages[0].key))
                ),
            ],
        )
        retrieved = client.icds.retrieve(key=ic.key)
        assert retrieved.name == "Edited"
        assert retrieved.messages == ic.messages[1:]

    def test_delete(self, client: sy.Synnax) -> None:
        """Should delete an ICD."""
        ic = client.icds.create(create_icd())
        client.icds.delete(ic.key)
        with pytest.raises(sy.NotFoundError):
            client.icds.retrieve(key=ic.key)

    def test_delete_multiple(self, client: sy.Synnax) -> None:
        """Should delete multiple ICDs."""
        icds = client.icds.create(
            [create_icd(f"A {uuid4()}"), create_icd(f"B {uuid4()}")]
        )
        keys = [ic.key for ic in icds]
        client.icds.delete(keys)
        assert client.icds.retrieve(keys=keys) == []

    def test_import_dbc(self, client: sy.Synnax) -> None:
        """Should import the messages of a DBC file."""
        ic = client.icds.create(name=f"Vehicle {uuid4()}")
        imported = client.icds.import_file(DBC, "dbc", key=ic.key)
        assert imported.key == ic.key
        msg = next(m for m in imported.messages if m.name == "EngineStatus")
        assert isinstance(msg.payload, sy.icd.BinaryPayload)
        assert msg.payload.identifier == sy.icd.CANIdentifier(id=0x100)
        rpm = msg.payload.fields[0]
        assert isinstance(rpm, sy.icd.UnsignedBinaryField)
        assert (rpm.name, rpm.bit_length, rpm.scale, rpm.units) == (
            "rpm",
            16,
            0.25,
            "rpm",
        )

    def test_import_base64_symbols(self, client: sy.Synnax) -> None:
        """Should import a file whose base64 encoding holds a slash."""
        # Four '?' bytes encode to a '/' in every alignment.
        data = DBC + b' SG_ flags : 24|8@1+ (1,0) [0|255] "????" Vector__XXX\n'
        assert "/" in base64.b64encode(data).decode()
        ic = client.icds.create(name=f"Vehicle {uuid4()}")
        imported = client.icds.import_file(data, "dbc", key=ic.key)
        msg = next(m for m in imported.messages if m.name == "EngineStatus")
        assert [f.name for f in msg.payload.fields] == ["rpm", "temp", "flags"]

    def test_import_keeps_keys(self, client: sy.Synnax) -> None:
        """Should keep message keys when the same file is imported again."""
        ic = client.icds.create(name=f"Vehicle {uuid4()}")
        first = client.icds.import_file(DBC, "dbc", key=ic.key)
        second = client.icds.import_file(DBC, "dbc", key=ic.key)
        assert [m.key for m in first.messages] == [m.key for m in second.messages]

    def test_import_invalid(self, client: sy.Synnax) -> None:
        """Should reject a file that does not parse."""
        ic = client.icds.create(name=f"Broken {uuid4()}")
        with pytest.raises(sy.ValidationError, match="line 1, column 5: expected int"):
            client.icds.import_file(b"BO_ not a message", "dbc", key=ic.key)

    def test_import_new(self, client: sy.Synnax) -> None:
        """Should create an ICD with the name that holds the imported messages."""
        name = f"Imported {uuid4()}"
        imported = client.icds.import_file(DBC, "dbc", name=name)
        assert imported.name == name
        assert "EngineStatus" in [m.name for m in imported.messages]
        assert client.icds.retrieve(key=imported.key) == imported

    def test_import_new_invalid(self, client: sy.Synnax) -> None:
        """Should create no ICD when the file of a new ICD does not parse."""
        name = f"Broken {uuid4()}"
        with pytest.raises(sy.ValidationError, match="line 1, column 5: expected int"):
            client.icds.import_file(b"BO_ not a message", "dbc", name=name)
        assert [ic for ic in client.icds.retrieve() if ic.name == name] == []

    def test_import_empty_name(self, client: sy.Synnax) -> None:
        """Should reject an empty name for a new ICD."""
        with pytest.raises(ValueError, match="a name that is not empty"):
            client.icds.import_file(DBC, "dbc", name="")

    @pytest.mark.parametrize(
        "target",
        [{}, {"key": uuid4(), "name": "Both"}],
        ids=["neither", "both"],
    )
    def test_import_target(self, client: sy.Synnax, target: dict[str, Any]) -> None:
        """Should take exactly one of key and name."""
        with pytest.raises(ValueError, match="exactly one of key and name"):
            client.icds.import_file(DBC, "dbc", **target)
