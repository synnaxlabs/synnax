#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from typing import Any
from uuid import uuid4

import pytest

import synnax as sy
from synnax import color, text


def _create(client: sy.Synnax) -> text.Style:
    return client.text_styles.create(name=str(uuid4()), size=33, weight=600)


@pytest.mark.text
class TestTextStyleClient:
    """Tests for the text style client."""

    def test_create_from_kwargs(self, client: sy.Synnax) -> None:
        """Should create a text style from its look."""
        name = str(uuid4())
        created = client.text_styles.create(
            name=name, size=33, weight=600, color="#FF0000"
        )
        stored = client.text_styles.retrieve(key=created.key)
        assert stored == created
        assert (stored.name, stored.size, stored.weight) == (name, 33, 600)
        assert stored.color == color.FixedRef(value=color.Color("#FF0000"))

    def test_create_with_named_color(self, client: sy.Synnax) -> None:
        """Should keep a reference to a named color."""
        named = client.colors.create(name=str(uuid4()), light="#FF0000")
        ref = color.NamedRef(key=named.key)
        created = client.text_styles.create(
            name=str(uuid4()), size=33, weight=600, color=ref
        )
        assert client.text_styles.retrieve(key=created.key).color == ref

    @pytest.mark.parametrize(
        "kwargs",
        [
            {"size": 14, "weight": 400},
            {"name": "Banner", "weight": 400},
            {"name": "Banner", "size": 14},
        ],
        ids=["no name", "no size", "no weight"],
    )
    def test_create_requires_name_size_and_weight(
        self, client: sy.Synnax, kwargs: dict[str, Any]
    ) -> None:
        """Should reject a keyword create that leaves out a required field."""
        with pytest.raises(sy.ValidationError, match="a name, a size, and a weight"):
            client.text_styles.create(**kwargs)

    def test_create_one(self, client: sy.Synnax) -> None:
        """Should create a single text style and return it with a handle from its
        name."""
        style = text.Style(name=f"Banner {uuid4()}", size=14, weight=400)
        handle = style.name.lower().replace(" ", "_").replace("-", "_")
        created = client.text_styles.create(style)
        assert created == style.model_copy(update={"handle": handle})

    def test_retrieve_by_handle(self, client: sy.Synnax) -> None:
        """Should retrieve the text style that has the handle."""
        style = client.text_styles.create(name=f"Banner {uuid4()}", size=14, weight=400)
        assert client.text_styles.retrieve(handle=style.handle) == style
        assert client.text_styles.retrieve(handle=[style.handle]) == [style]

    def test_create_many(self, client: sy.Synnax) -> None:
        """Should create a list of text styles and return a list."""
        styles = [text.Style(name=str(uuid4()), size=14, weight=400) for _ in range(2)]
        created = client.text_styles.create(styles)
        assert [s.key for s in created] == [s.key for s in styles]

    def test_retrieve_by_name(self, client: sy.Synnax) -> None:
        """Should retrieve a text style by its name."""
        created = _create(client)
        assert client.text_styles.retrieve(name=created.name) == created

    def test_retrieve_by_names(self, client: sy.Synnax) -> None:
        """Should retrieve several text styles by their names."""
        a, b = _create(client), _create(client)
        res = client.text_styles.retrieve(names=[a.handle, b.handle])
        assert {s.key for s in res} == {a.key, b.key}

    def test_retrieve_by_project(self, client: sy.Synnax) -> None:
        """Should create a text style in a project and retrieve it by that project."""
        project = client.projects.create(name=str(uuid4()))
        created = client.text_styles.create(
            name=str(uuid4()), size=14, weight=400, project=project.key
        )
        assert created.project == project.key
        assert client.text_styles.retrieve(projects=project.key) == [created]

    def test_retrieve_key_not_found(self, client: sy.Synnax) -> None:
        """Should raise NotFoundError when no text style has the key."""
        with pytest.raises(sy.NotFoundError):
            client.text_styles.retrieve(key=uuid4())

    def test_retrieve_builtins(self, client: sy.Synnax) -> None:
        """Should retrieve the shipped values of the built-in text styles."""
        builtins = client.text_styles.retrieve_builtins()
        assert [(s.handle, s.size, s.weight) for s in builtins] == [
            ("Title", 27, 600),
            ("Heading", 16, 600),
            ("Label", 14, 400),
            ("Readout", 16, 500),
            ("Note", 12, 400),
        ]

    def test_dispatch(self, client: sy.Synnax) -> None:
        """Should apply actions to a text style."""
        created = _create(client)
        client.text_styles.dispatch(
            created.key,
            [
                text.set(text.SetPayload(path=["size"], value=40)),
                text.set(text.SetPayload(path=["weight"], value=250)),
            ],
        )
        stored = client.text_styles.retrieve(key=created.key)
        assert (stored.size, stored.weight) == (40, 250)

    def test_dispatch_bad_size(self, client: sy.Synnax) -> None:
        """Should reject a size above the largest, and keep the old size."""
        created = _create(client)
        with pytest.raises(sy.ValidationError, match="size"):
            client.text_styles.dispatch(
                created.key, text.set(text.SetPayload(path=["size"], value=121))
            )
        assert client.text_styles.retrieve(key=created.key) == created

    def test_delete(self, client: sy.Synnax) -> None:
        """Should delete a text style."""
        created = _create(client)
        client.text_styles.delete(created.key)
        with pytest.raises(sy.NotFoundError):
            client.text_styles.retrieve(key=created.key)

    def test_delete_builtin(self, client: sy.Synnax) -> None:
        """Should refuse to delete a built-in text style, and keep it."""
        title = client.text_styles.retrieve_builtins()[0]
        with pytest.raises(sy.ValidationError, match="cannot delete built-in"):
            client.text_styles.delete(title.key)
        assert client.text_styles.retrieve(key=title.key).key == title.key

    def test_delete_missing(self, client: sy.Synnax) -> None:
        """Should not fail on a key with no text style."""
        client.text_styles.delete(uuid4())
