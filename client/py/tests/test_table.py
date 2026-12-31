#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from uuid import UUID, uuid4

import pytest
from pydantic import ValidationError

import synnax as sy
from synnax import table, text


@pytest.fixture
def project(client: sy.Synnax) -> sy.Project:
    return client.projects.create(name=f"Table Project {uuid4()}")


class TestTable:
    def test_round_trip(self) -> None:
        """Should parse rows, columns, and cells and dump them back unchanged."""
        t = table.Table.model_validate(
            {
                "name": "Readings",
                "rows": [
                    {
                        "key": "r",
                        "cells": [
                            {
                                "key": "a",
                                "config": {"variant": "text", "value": "Pressure"},
                            },
                            {
                                "key": "b",
                                "config": {
                                    "variant": "readout",
                                    "channel": 1,
                                    "units": "psi",
                                },
                            },
                        ],
                    }
                ],
                "columns": [{"key": "c1"}, {"key": "c2", "size": 100}],
            }
        )
        a, b = t.rows[0].cells
        assert isinstance(a.config, table.TextCellConfig)
        assert isinstance(b.config, table.ReadoutCellConfig)
        assert t.rows[0].size == 36
        assert t.columns[0].size == 72
        assert table.Table.model_validate_json(t.model_dump_json()) == t

    def test_cell(self) -> None:
        """Should select the cell config variant of a keyed cell."""
        cell = table.Cell.model_validate({"key": "a", "config": {"variant": "readout"}})
        assert isinstance(cell.config, table.ReadoutCellConfig)
        assert cell.config.redline.bands == []

    def test_default_text_styles(self) -> None:
        """Should start a text on the Label style and a readout on Readout."""
        assert table.TextCellConfig().text_style == text.NamedRef(
            key=UUID("53b88f4a-efdf-4134-8473-fe70bbf77182")
        )
        assert table.ReadoutCellConfig().text_style == text.NamedRef(
            key=UUID("6872c917-96da-4ec1-9353-f997de10c101")
        )

    def test_row_size(self) -> None:
        """Should reject a row smaller than one pixel."""
        with pytest.raises(ValidationError):
            table.Row(size=0)

    def test_resource_id(self) -> None:
        """Should build the resource ID of a table."""
        key = uuid4()
        assert table.resource_id(key).type == table.TYPE_RESOURCE_ID.type
        assert table.resource_id(key).key == str(key)
        t = table.Table(name="Readings")
        assert hash(t) == hash(t.key)


@pytest.mark.table
class TestClient:
    def test_create(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should create an empty table from a name."""
        t = client.tables.create(name="Test Table", project=project.key)
        assert t.name == "Test Table"
        assert t.project == project.key
        assert t.rows == []

    def test_create_from_object(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should persist the rows, columns, and cells of a table."""
        row = table.Row(
            cells=[
                table.Cell(key="a", config=table.TextCellConfig(value="Pressure")),
                table.Cell(key="b", config=table.ReadoutCellConfig(units="psi")),
            ]
        )
        t = client.tables.create(
            table.Table(
                name="Full Table",
                rows=[row],
                columns=[table.Column(), table.Column(size=120)],
                project=project.key,
            ),
        )
        retrieved = client.tables.retrieve(key=t.key)
        assert retrieved.rows == [row]
        assert retrieved.columns[1].size == 120

    def test_text_styles(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should keep the look of a cell when its text style is deleted."""
        style = client.text_styles.create(name=str(uuid4()), size=24, weight=600)
        config = table.TextCellConfig(text_style=text.NamedRef(key=style.key))
        t = client.tables.create(
            table.Table(
                name="Styled",
                project=project.key,
                rows=[table.Row(cells=[table.Cell(key="a", config=config)])],
                columns=[table.Column()],
            )
        )
        assert client.tables.retrieve(key=t.key).rows[0].cells[0].config == config
        client.text_styles.delete(style.key)
        kept = client.tables.retrieve(key=t.key).rows[0].cells[0].config
        assert isinstance(kept, table.TextCellConfig)
        assert kept.text_style == text.FixedRef(size=24, weight=600)

    def test_create_multiple(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should create multiple tables."""
        tables = client.tables.create(
            [
                table.Table(name="Multi 1", project=project.key),
                table.Table(name="Multi 2", project=project.key),
            ],
        )
        assert [t.name for t in tables] == ["Multi 1", "Multi 2"]

    def test_dispatch(self, client: sy.Synnax, project: sy.Project) -> None:
        """Should add a row to a table, then replace the config of a cell."""
        t = client.tables.create(
            table.Table(
                name="Edit",
                project=project.key,
                columns=[table.Column(key="c", size=80)],
            )
        )
        cell = table.Cell(key="a", config=table.TextCellConfig(value="Before"))
        replaced = table.Cell(key="a", config=table.TextCellConfig(value="After"))
        client.tables.dispatch(
            t.key,
            [
                table.add_row(
                    table.AddRowPayload(
                        index=0,
                        key="r",
                        size=40,
                        cells={"c": cell},
                        cell_template=table.Cell(
                            key="t", config=table.TextCellConfig()
                        ),
                    )
                ),
                table.set_cell(table.SetCellPayload(cell=replaced)),
            ],
        )
        [row] = client.tables.retrieve(key=t.key).rows
        assert row.key == "r"
        assert row.size == 40
        assert row.cells == [replaced]
