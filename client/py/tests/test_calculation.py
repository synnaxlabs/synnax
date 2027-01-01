#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import uuid4

import pytest

import synnax as sy
from synnax import calculation
from x.testutil import assert_eventually, untyped


def _calculated(client: sy.Synnax, key: int) -> bool:
    """Returns whether the Core finds the channel among the calculated ones."""
    return len(client.channels.retrieve(key=[key], calculated=True)) == 1


def _virtual(client: sy.Synnax) -> sy.Channel:
    return client.channels.create(
        name=f"calc_{uuid4().hex[:8]}", data_type=sy.DataType.FLOAT32, virtual=True
    )


@pytest.mark.calculation
class TestCalculationClient:
    """Tests for the calculation client."""

    def test_create_from_kwargs(self, client: sy.Synnax) -> None:
        """Should create a calculation from an output and an expression, and count the
        output as calculated and still virtual."""
        src, out = _virtual(client), _virtual(client)
        assert not _calculated(client, out.key)
        created = client.calculations.create(
            output=out.key, expression=f"return {src.handle} * 2"
        )
        assert created.output == out.key
        assert client.calculations.retrieve(key=created.key) == created
        assert _calculated(client, out.key)
        assert client.channels.retrieve(out.key).calculated
        for virtual in (True, False):
            found = client.channels.retrieve(key=[out.key], virtual=virtual)
            assert [ch.key for ch in found] == ([out.key] if virtual else [])

    def test_create_from_record(self, client: sy.Synnax) -> None:
        """Should create a calculation from one record."""
        out = _virtual(client)
        created = client.calculations.create(
            calculation.Calculation(output=out.key, expression="return 2")
        )
        assert created.output == out.key
        assert client.calculations.retrieve(key=created.key) == created

    def test_create_from_list(self, client: sy.Synnax) -> None:
        """Should create a calculation from each record of a list, in order."""
        outs = [_virtual(client), _virtual(client)]
        created = client.calculations.create(
            [calculation.Calculation(output=o.key, expression="return 2") for o in outs]
        )
        assert [c.output for c in created] == [o.key for o in outs]

    def test_create_mixed_outputs(
        self, client: sy.Synnax, stored_channel: sy.Channel
    ) -> None:
        """Should create named and existing outputs together in input order."""
        group = client.groups.create(f"calc_{uuid4().hex[:8]}", scope="channel")
        existing = client.channels.create(
            name=f"calc_{uuid4().hex[:8]}",
            virtual=True,
            data_type=sy.DataType.FLOAT32,
        )
        named = calculation.CreateInput(
            key=uuid4(),
            name=f"calc_{uuid4().hex[:8]}",
            group=group.key,
            handle=f"calc_{uuid4().hex[:8]}",
            description="Mean pressure",
            expression=f"return {stored_channel.handle}",
            operations=[calculation.AvgOperation(duration=sy.TimeSpan.SECOND)],
            primary=stored_channel.key,
        )
        flat = calculation.CreateInput(output=existing.key, expression="return 3")
        record = calculation.Calculation(
            output=_virtual(client).key, expression="return 4"
        )
        created = client.calculations.create([flat, named, record])
        assert [c.key for c in created] == [flat.key, named.key, record.key]
        assert created[0].output == existing.key
        assert created[2].output == record.output
        assert created[1].operations == named.operations
        assert created[1].primary == stored_channel.key
        output = client.channels.retrieve(created[1].output)
        assert output.handle == named.handle
        assert output.group == group.key
        assert output.description == named.description
        assert client.channels.retrieve(existing.key).handle == existing.handle

    def test_create_input(self, client: sy.Synnax) -> None:
        """Should return one calculation for one input and a list for a sequence."""
        first = calculation.CreateInput(
            name=f"calc_{uuid4().hex[:8]}", expression="return 2"
        )
        assert client.calculations.create(first).key == first.key
        second = calculation.CreateInput(
            output=_virtual(client).key, expression="return 3"
        )
        created = client.calculations.create((second,))
        assert isinstance(created, list)
        assert [c.key for c in created] == [second.key]
        assert client.calculations.create(()) == []
        assert client.calculations.create([]) == []

    def test_create_rolls_back_mixed_outputs(self, client: sy.Synnax) -> None:
        """Should leave no output or calculation when the second input fails."""
        first = calculation.CreateInput(
            name=f"calc_{uuid4().hex[:8]}", expression="return 2"
        )
        existing = _virtual(client)
        second = calculation.CreateInput(
            output=existing.key, expression="return 3", handle="invalid"
        )
        with pytest.raises(sy.ValidationError, match=r"calculations\.1\.handle"):
            client.calculations.create([first, second])
        assert client.calculations.retrieve(keys=[first.key, second.key]) == []
        with pytest.raises(sy.NotFoundError):
            client.channels.retrieve(first.name)
        assert client.channels.retrieve(existing.key).handle == existing.handle

    def test_retrieve_with_status(self, client: sy.Synnax) -> None:
        """Should include the status of a calculation only when the retrieve asks."""
        source = _virtual(client)
        created = client.calculations.create(
            output=_virtual(client).key, expression=f"return {source.handle} * 2"
        )
        # The Core writes an error status to the calculation once its input is gone.
        client.channels.delete(source.key)

        def check() -> None:
            got = client.calculations.retrieve(key=created.key, include_status=True)
            assert got.status is not None
            assert got.status.variant == "error"
            assert got.status.message == "Failed to compile calculation"

        assert_eventually(check)
        assert client.calculations.retrieve(key=created.key).status is None

    def test_create_requires_output(self, client: sy.Synnax) -> None:
        """Should reject a keyword create that names neither an output nor a name."""
        with pytest.raises(sy.ValidationError, match="handle: required"):
            untyped(client.calculations.create)(expression="return 2")

    def test_create_with_name(self, client: sy.Synnax) -> None:
        """Should make a virtual output with the given name, typed by the expression."""
        name = f"calc_{uuid4().hex[:8]}"
        created = client.calculations.create(name=name, expression="return 2.5")
        output = client.channels.retrieve(created.output)
        assert output.handle == name
        assert output.virtual
        assert output.data_type == sy.DataType.FLOAT64

    def test_create_with_taken_name(self, client: sy.Synnax) -> None:
        """Should refuse a new output named like a channel, and leave the channel."""
        taken = _virtual(client)
        with pytest.raises(sy.ValidationError, match="already exists"):
            client.calculations.create(name=taken.handle, expression="return 2")
        named = client.channels.retrieve(handle=taken.handle)
        assert named.key == taken.key
        assert named.virtual
        assert not named.calculated
        assert not _calculated(client, taken.key)

    def test_create_with_name_and_group(self, client: sy.Synnax) -> None:
        """Should make the output in the given group."""
        group = client.groups.create(f"calc_{uuid4().hex[:8]}", scope="channel")
        created = client.calculations.create(
            name=f"calc_{uuid4().hex[:8]}", expression="return 2", group=group.key
        )
        assert client.channels.retrieve(created.output).group == group.key

    def test_create_with_name_and_handle(self, client: sy.Synnax) -> None:
        """Should give the output it makes the given name and handle."""
        handle = f"calc_{uuid4().hex[:8]}"
        created = client.calculations.create(
            name="Twice one", handle=handle, expression="return 2"
        )
        output = client.channels.retrieve(created.output)
        assert (output.name, output.handle) == ("Twice one", handle)

    def test_create_with_name_and_description(self, client: sy.Synnax) -> None:
        """Should give the output it makes the given description."""
        created = client.calculations.create(
            name=f"calc_{uuid4().hex[:8]}",
            expression="return 2",
            description="Twice one",
        )
        assert client.channels.retrieve(created.output).description == "Twice one"

    def test_create_rejects_output_and_description(self, client: sy.Synnax) -> None:
        """Should reject a keyword create that names an output and a description."""
        out = _virtual(client)
        with pytest.raises(sy.ValidationError, match="description"):
            untyped(client.calculations.create)(
                output=out.key, expression="return 2", description="Twice one"
            )

    def test_create_rejects_output_and_handle(self, client: sy.Synnax) -> None:
        """Should reject a keyword create that names an output and a handle."""
        out = _virtual(client)
        with pytest.raises(sy.ValidationError, match="handle"):
            untyped(client.calculations.create)(
                output=out.key, expression="return 2", handle="twice_one"
            )

    def test_create_rejects_output_and_project(self, client: sy.Synnax) -> None:
        """Should reject a keyword create that names an output and a project."""
        out = _virtual(client)
        project = client.projects.create(name=f"stand_{uuid4().hex[:8]}")
        with pytest.raises(sy.ValidationError, match="project"):
            untyped(client.calculations.create)(
                output=out.key, expression="return 2", project=project.key
            )

    def test_create_rejects_output_and_name(self, client: sy.Synnax) -> None:
        """Should reject a keyword create that names an output and a name, and make no
        channel."""
        out = _virtual(client)
        name = f"calc_{uuid4().hex[:8]}"
        with pytest.raises(
            sy.ValidationError,
            match="only a calculation that names no output makes one",
        ):
            untyped(client.calculations.create)(
                output=out.key, name=name, expression="return 2"
            )
        assert not _calculated(client, out.key)
        assert client.channels.retrieve(handle=[name]) == []

    def test_create_on_stored_output(self, client: sy.Synnax) -> None:
        """Should refuse an output that stores its samples."""
        stored = client.channels.create(
            name=f"stored_{uuid4().hex[:8]}", data_type=sy.DataType.FLOAT32
        )
        with pytest.raises(
            sy.ValidationError, match="stores its samples, so no calculation writes it"
        ):
            client.calculations.create(output=stored.key, expression="return 2")
        assert not _calculated(client, stored.key)

    def test_create_on_missing_output(self, client: sy.Synnax) -> None:
        """Should raise a not found error for an output that does not exist."""
        with pytest.raises(sy.NotFoundError):
            client.calculations.create(output=1 << 30, expression="return 2")

    def test_create_on_written_output(self, client: sy.Synnax) -> None:
        """Should refuse an output that another calculation writes."""
        out = _virtual(client)
        client.calculations.create(output=out.key, expression="return 2")
        with pytest.raises(sy.ValidationError, match="already writes"):
            client.calculations.create(output=out.key, expression="return 3")

    def test_retrieve_by_output(self, client: sy.Synnax) -> None:
        """Should retrieve the calculation of an output."""
        out = _virtual(client)
        created = client.calculations.create(output=out.key, expression="return 2")
        assert client.calculations.retrieve(output=out.key, one=True) == created

    def test_set_expression(self, client: sy.Synnax) -> None:
        """Should set the expression of a calculation."""
        out = _virtual(client)
        created = client.calculations.create(output=out.key, expression="return 2")
        client.calculations.set_expression(created.key, "return 4")
        assert client.calculations.retrieve(key=created.key).expression == "return 4"

    def test_set_expression_infers_data_type(self, client: sy.Synnax) -> None:
        """Should infer the data type of the output from the new expression."""
        calc = client.calculations.create(
            name=f"calc_{uuid4().hex[:8]}", expression="return 1 + 1"
        )
        assert client.channels.retrieve(calc.output).data_type == sy.DataType.INT64
        client.calculations.set_expression(calc.key, "return 1.5 * 2.0")
        res = client.channels.retrieve(calc.output)
        assert res.data_type == sy.DataType.FLOAT64

    def test_set_expression_last_wins(self, client: sy.Synnax) -> None:
        """Should keep the expression of the last set."""
        out = _virtual(client)
        created = client.calculations.create(output=out.key, expression="return 2")
        client.calculations.set_expression(created.key, "return 4")
        client.calculations.set_expression(created.key, "return 5")
        assert client.calculations.retrieve(key=created.key).expression == "return 5"

    def test_set_expression_through_dispatch(self, client: sy.Synnax) -> None:
        """Should set the expression with a set_expression action in a dispatch."""
        out = _virtual(client)
        created = client.calculations.create(output=out.key, expression="return 2")
        client.calculations.dispatch(
            created.key,
            calculation.set_expression(
                calculation.SetExpressionPayload(expression="return 4")
            ),
        )
        assert client.calculations.retrieve(key=created.key).expression == "return 4"

    def test_set_operations_through_dispatch(self, client: sy.Synnax) -> None:
        """Should set the operations with a set action whose value is JSON."""
        out = _virtual(client)
        created = client.calculations.create(output=out.key, expression="return 2")
        avg = sy.calculation.AvgOperation(duration=5 * sy.TimeSpan.SECOND)
        client.calculations.dispatch(
            created.key,
            sy.calculation.set(
                sy.calculation.SetPayload(
                    path=["operations"], value=[avg.model_dump(mode="json")]
                )
            ),
        )
        assert client.calculations.retrieve(key=created.key).operations == [avg]

    def test_follow_unit(self, client: sy.Synnax) -> None:
        """Should take the numbers of a calculation to be in the new unit."""
        pressure = client.channels.create(
            name=f"p_{uuid4().hex}",
            data_type=sy.DataType.FLOAT32,
            virtual=True,
            unit="psi",
        )
        created = client.calculations.create(
            name=f"calc_{uuid4().hex}", expression=f"return {pressure.name} * 2"
        )
        client.channels.dispatch(
            pressure.key,
            [sy.channel.set_unit(sy.channel.SetUnitPayload(unit="bar"))],
        )
        units = client.calculations.retrieve(key=created.key).units
        assert [use.channel for use in units] == [pressure.key]
        client.calculations.dispatch(
            created.key,
            [
                calculation.follow_unit(
                    calculation.FollowUnitPayload(channel=pressure.key)
                )
            ],
        )
        assert client.calculations.retrieve(key=created.key).units == []

    def test_delete_keeps_output(self, client: sy.Synnax) -> None:
        """Should delete a calculation and keep its output."""
        out = _virtual(client)
        created = client.calculations.create(output=out.key, expression="return 2")
        client.calculations.delete(created.key)
        assert client.calculations.retrieve(keys=[created.key]) == []
        assert client.channels.retrieve(out.key).key == out.key


class TestWindow:
    """Tests the duration rules of a calculation window."""

    def test_no_duration(self) -> None:
        """Should keep no duration when none is given."""
        assert calculation.Window().duration is None

    @pytest.mark.parametrize("duration", [0, -1])
    def test_refuse_duration_of_zero_or_less(self, duration: int) -> None:
        """Should refuse a duration of 0 or less."""
        with pytest.raises(ValueError, match="greater than 0"):
            calculation.Window(duration=sy.TimeSpan(duration))

    def test_positive_duration(self) -> None:
        """Should keep a positive duration."""
        assert calculation.Window(duration=sy.TimeSpan.SECOND).duration == (
            sy.TimeSpan.SECOND
        )
