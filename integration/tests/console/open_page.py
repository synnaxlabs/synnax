#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.


from console.page import ConsolePage


def assert_opened(page: ConsolePage, link: str) -> None:
    """Assert that page shows its pane and copies link, then close page."""
    assert page.is_pane_visible, f"'{page.page_name}' pane should be visible"
    opened = page.copy_link()
    assert opened == link, f"Opened link should match: expected {link}, got {opened}"
    page.close()
    assert not page.is_open, f"'{page.page_name}' should be closed after close()"
