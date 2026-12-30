#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

from console.case import ConsoleCase
from x import random_name


class TextStyleLifecycle(ConsoleCase):
    """Test creating, editing, renaming, and deleting a text style in the Library."""

    name: str

    def setup(self) -> None:
        super().setup()
        self.name = random_name()

    def teardown(self) -> None:
        with self._try_to("delete the text style"):
            stale = self.client.text_styles.retrieve(names=[self.name])
            if stale:
                self.client.text_styles.delete([s.key for s in stale])
        super().teardown()

    def run(self) -> None:
        self.test_create()
        self.test_edit()
        self.test_rename()
        self.test_delete()

    def test_create(self) -> None:
        """Test that a new style holds the size of the create item."""
        self.log("Testing: Create text style")
        created = self.console.text_styles.create(self.name, size=32)
        assert created.size == 32
        assert created.weight == 400

    def test_edit(self) -> None:
        """Test that an edit in place reaches the Core and leaves the weight."""
        self.log("Testing: Edit a text style in place")
        styles = self.console.text_styles
        styles.search(self.name)
        styles.set_size(self.name, 24)
        assert self.client.text_styles.retrieve(name=self.name).weight == 400

    def test_rename(self) -> None:
        """Test renaming a text style from its menu."""
        self.log("Testing: Rename text style")
        new_name = random_name()
        styles = self.console.text_styles
        styles.search("")
        styles.rename(old_name=self.name, new_name=new_name)
        self.name = new_name

    def test_delete(self) -> None:
        """Test deleting a text style from its menu."""
        self.log("Testing: Delete text style")
        self.console.text_styles.delete(self.name)
