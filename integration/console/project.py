#  Copyright 2026 Synnax Labs, Inc.
#
#  Use of this software is governed by the Business Source License included in the file
#  licenses/BSL.txt.
#
#  As of the Change Date specified in that file, in accordance with the Business Source
#  License, use of this software will be governed by the Apache License, Version 2.0,
#  included in the file licenses/APL.txt.

import glob
import json
import os
import random
import re
import shutil
import zipfile

from playwright.sync_api import Locator, TimeoutError as PlaywrightTimeoutError, expect

from console.base import ResourceClient
from console.layout import LayoutClient

# The file of the project in the directory of an export.
_PROJECT_FILE = os.path.join("projects", "*", "project.json")


class ProjectClient(ResourceClient):
    """Project entity management: creation, selection, rename, delete, and
    import/export of whole projects, through the project switcher."""

    def __init__(self, layout: LayoutClient):
        super().__init__(layout)
        self._active_project: str | None = None

    @property
    def active(self) -> str | None:
        """Name of the project activated through this client, if any."""
        return self._active_project

    def _dialog(self) -> Locator:
        return self.layout.page.locator(".console-project-selector-dialog")

    def _open_switcher(self, search: str) -> Locator:
        """Open the project switcher and search it for ``search``.

        :returns: The switcher dialog.
        """
        dialog = self._dialog()
        if not dialog.is_visible():
            self._selector_trigger().click(timeout=5000)
            dialog.wait_for(state="visible", timeout=5000)
        dialog.get_by_placeholder("Search projects...").fill(search)
        return dialog

    def _close_switcher(self) -> None:
        dialog = self._dialog()
        if dialog.is_visible():
            self.layout.press_escape()
            dialog.wait_for(state="hidden", timeout=5000)

    def get_item(self, name: str) -> Locator:
        """Get the switcher entry of a project, opening the switcher first.

        :param name: Name of the project.
        :returns: Locator for the project's entry in the switcher.
        """
        pattern = re.compile(rf"^\s*{re.escape(name)}\s*$")
        # An option's text starts with the avatar's initials, so match the name element.
        # `has` runs inside each option, so the inner locator starts from the page.
        name_el = self.layout.page.locator(".console-project__name", has_text=pattern)
        return self._open_switcher(name).get_by_role("option").filter(has=name_el).first

    def exists(self, name: str) -> bool:
        """Check if a project exists in the project switcher.

        :param name: Name of the project to check.
        :returns: True if the project exists, False otherwise.
        """
        item = self.get_item(name)
        try:
            item.wait_for(state="visible", timeout=5000)
        except PlaywrightTimeoutError:
            self._close_switcher()
            return False
        self._close_switcher()
        return True

    def wait_for_removed(self, name: str) -> None:
        """Wait for a project to leave the project switcher.

        :param name: Name of the project to wait for removal.
        """
        if self.on_splash():
            return
        try:
            item = self.get_item(name)
        except PlaywrightTimeoutError:
            # Deleting the active project drops the Console to the Splash screen, and
            # that transition can land after the check above, taking the switcher
            # with it.
            if self.on_splash():
                return
            raise
        item.wait_for(state="hidden", timeout=5000)
        self._close_switcher()

    def import_from_directory(self, directory_path: str) -> None:
        """Import a project via the real "Import project" command flow.

        The command opens the import modal; its "Select folder" button opens a
        directory chooser fulfilled with ``directory_path`` (Playwright walks it
        and uploads each file with its webkitRelativePath set). The file of the
        project names it; a directory of an older Console has none, and names it after
        the folder. Waits for the project selector to display the imported project's
        name.
        """
        expected_name = os.path.basename(directory_path.rstrip(os.sep))
        for path in glob.glob(os.path.join(directory_path, _PROJECT_FILE)):
            with open(path, encoding="utf-8") as f:
                expected_name = json.load(f)["name"]
        self.layout.command_palette("Import project")
        with self.layout.page.expect_file_chooser() as fc_info:
            self.layout.page.get_by_role("button", name="Select folder").click(
                timeout=5000
            )
        fc_info.value.set_files(directory_path)
        self.wait_for_active(expected_name)
        self._active_project = expected_name

    def export(self, name: str) -> str:
        """Export a project via the real Export context menu action.

        The browser runs without the File System Access pickers (see the case launch
        args), so the export falls back to a plain download, which Playwright captures.
        Saves the bundle zip under the results dir and extracts it into a real directory
        the import test can consume.
        """
        project_item = self.get_item(name)
        project_item.wait_for(state="visible", timeout=5000)
        zip_path = self.layout.download(
            lambda: self.ctx_menu.action(project_item, "Export"),
            f"{name}_export.zip",
            timeout=10000,
        )

        if not self.notifications.wait_for("Downloaded file", name=name):
            raise AssertionError(
                f"Export of project {name!r} did not emit a success notification"
            )
        export_dir = str(self.layout.results_dir / f"{name}_export")
        if os.path.isdir(export_dir):
            shutil.rmtree(export_dir)
        os.makedirs(export_dir)
        with zipfile.ZipFile(zip_path) as zf:
            zf.extractall(export_dir)

        self._close_switcher()
        self.notifications.close_all()
        return export_dir

    def rename_export(self, export_dir: str, name: str) -> str:
        """Rename the project of an extracted export and its directory.

        :returns: the new path of the directory.
        """
        [path] = glob.glob(os.path.join(export_dir, _PROJECT_FILE))
        with open(path, encoding="utf-8") as f:
            content = json.load(f)
        content["name"] = name
        with open(path, "w", encoding="utf-8") as f:
            json.dump(content, f)
        renamed = os.path.join(os.path.dirname(export_dir), name)
        if os.path.isdir(renamed):
            shutil.rmtree(renamed)
        os.rename(export_dir, renamed)
        return renamed

    def create(self, name: str) -> bool:
        """Create a project via command palette.

        :param name: Name of the project to create.
        :returns: True if the project was created, False if it already exists.
        """
        if self.on_splash():
            self._create_from_splash(name)
            self._wait_for_app()
            return True

        if self.exists(name):
            return False

        if random.choice([True, False]):
            self.layout.command_palette("Create project")
        else:
            self._selector_trigger().click(timeout=5000)
            self.layout.page.locator("button.lyra-create-list-item").filter(
                has_text="Create project"
            ).click(timeout=5000)

        self._submit_create_modal(name)
        self.get_item(name).wait_for(state="visible", timeout=5000)
        self._close_switcher()
        return True

    def select(self, name: str) -> None:
        """Select a project from the project switcher.

        :param name: Name of the project to select.
        """
        if self.on_splash():
            if self._select_from_splash(name):
                self._wait_for_app()
            return

        if self._active_project == name:
            return
        self.get_item(name).click(timeout=5000)
        self._dialog().wait_for(state="hidden", timeout=5000)
        self.wait_for_active(name)
        self._active_project = name

    def _selector_trigger(self) -> Locator:
        return self.layout.page.locator("button.console-project-selector__trigger")

    def wait_for_active(self, name: str) -> None:
        """Wait for the project selector to mark ``name`` as the active project.

        The selector trigger shows only the project's avatar, so the dialog is
        opened and the entry for ``name`` is checked for selection styling. An
        in-flight project switch (e.g. a just-finished import) remounts the
        layout and closes the dialog mid-check, so the sequence retries.
        """
        dialog = self.layout.page.locator(".console-project-selector-dialog")
        last_err: PlaywrightTimeoutError | None = None
        for _ in range(3):
            try:
                self._selector_trigger().click(timeout=5000)
                dialog.wait_for(state="visible", timeout=5000)
                dialog.get_by_placeholder("Search projects...").fill(name)
                item = (
                    dialog.get_by_role("option", selected=True)
                    .filter(has_text=name)
                    .first
                )
                item.wait_for(state="visible", timeout=5000)
                self._selector_trigger().click(timeout=5000)
                dialog.wait_for(state="hidden", timeout=5000)
                return
            except PlaywrightTimeoutError as e:
                last_err = e
                if dialog.is_visible():
                    self.layout.press_escape()
                    dialog.wait_for(state="hidden", timeout=5000)
        assert last_err is not None
        raise last_err

    def rename(self, *, old_name: str, new_name: str) -> None:
        """Rename a project via context menu.

        :param old_name: Current name of the project.
        :param new_name: New name for the project.
        """
        project = self.get_item(old_name)
        project.wait_for(state="visible", timeout=5000)
        self.ctx_menu.action(project, "Rename")
        self.layout.select_all_and_type(new_name)
        self.layout.press_enter()
        if self._active_project == old_name:
            self._active_project = new_name
        self._close_switcher()

    def delete(self, name: str) -> None:
        """Delete a project via context menu.

        :param name: Name of the project to delete.
        """
        if self.on_splash():
            # The switcher only exists inside the Console. Select the project to delete
            # so it becomes active and the Console loads; the delete then drops back to
            # the Splash screen.
            if not self._select_from_splash(name):
                return
            self._wait_for_app()

        project = self.get_item(name)
        project.wait_for(state="visible", timeout=5000)
        self.layout.delete_with_confirmation(project)
        self.wait_for_removed(name)
        if self._active_project == name:
            self._active_project = None

    def select_bootstrap(self, name: str) -> None:
        """Select the per-test project ``name`` from the Splash screen after login.

        The project is provisioned server-side before the browser reaches the
        Splash screen, so this waits for it to appear in the Splash list,
        selects it, and returns once the main app palette is visible.

        :param name: Name of the project to select.
        """
        self.on_splash()
        self._search_splash(name)
        item = (
            self.layout.page.locator(".console-project-splash__list")
            .get_by_text(name, exact=True)
            .first
        )
        item.wait_for(state="visible", timeout=10000)
        item.click(timeout=5000)
        self._wait_for_app()
        self._active_project = name

    def _search_splash(self, name: str) -> None:
        """Filter the Splash list to ``name``: a shared core can hold enough
        projects to push it below the list's fold, where it never reports
        visible."""
        search = self.layout.page.get_by_placeholder("Search projects...")
        try:
            search.wait_for(state="visible", timeout=2000)
        except PlaywrightTimeoutError:
            return
        search.fill(name)
        # The Core filters the list. A click before the result lands can miss the row.
        others = (
            self.layout.page.locator(".console-project-splash__list")
            .get_by_role("option")
            .filter(has_not_text=name)
        )
        expect(others).to_have_count(0, timeout=5000)

    def on_splash(self) -> bool:
        """Report whether the project Splash screen is showing.

        Deleting or clearing the active project drops the console to the Splash
        screen (an active project is required to use the app), so any helper
        that mutates project state may be entered from either screen. Waits for
        whichever of the Splash screen or the main app palette mounts first,
        then reports which one is visible.
        """
        self.layout.page.wait_for_selector(
            ".console-project-splash, .console-palette button",
            state="visible",
            timeout=15000,
        )
        return self.layout.page.locator(".console-project-splash").is_visible()

    def _wait_for_app(self) -> None:
        """Wait for the main app palette, the signal that a project is active."""
        self.layout.page.wait_for_selector(
            ".console-palette button", state="visible", timeout=15000
        )

    def _select_from_splash(self, name: str) -> bool:
        """Select ``name`` from the Splash project list.

        Returns False if the list is absent (no projects exist) or ``name`` is
        not in it, leaving the caller to create the project instead.
        """
        list_container = self.layout.page.locator(".console-project-splash__list")
        try:
            list_container.wait_for(state="visible", timeout=2000)
        except PlaywrightTimeoutError:
            return False
        self._search_splash(name)
        item = list_container.get_by_text(name, exact=True)
        try:
            item.first.wait_for(state="visible", timeout=3000)
        except PlaywrightTimeoutError:
            return False
        item.first.click(timeout=5000)
        self._active_project = name
        return True

    def _submit_create_modal(self, name: str) -> None:
        """Enter name in the open create project modal, submit it, and wait for the
        modal to close and select the new project."""
        name_input = self.layout.page.locator(
            ".lyra-modal input[placeholder='Project name']"
        )
        name_input.wait_for(state="visible", timeout=5000)
        name_input.fill(name)
        self.layout.page.get_by_role("button", name="Create", exact=True).click(
            timeout=5000
        )
        name_input.wait_for(state="hidden", timeout=5000)
        self._active_project = name

    def _create_from_splash(self, name: str) -> None:
        """Create ``name`` via the Create project button of the splash."""
        self.layout.page.locator(
            ".console-project-splash button.lyra-create-list-item"
        ).click(timeout=5000)
        self._submit_create_modal(name)
