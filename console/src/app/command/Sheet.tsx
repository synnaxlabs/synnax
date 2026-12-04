// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/app/command/Sheet.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import { Fragment, type ReactElement, useState } from "react";

import { Search, useSearch } from "@/app/command/Search";
import {
  collect,
  type Entry,
  GESTURES,
  matches,
  type Section,
} from "@/app/command/sections";
import { Settings } from "@/app/settings";
import { Command } from "@/feature/command";
import { CSS } from "@/platform/css";

const Bindings = ({ bindings }: Pick<Entry, "bindings">): ReactElement => (
  <Flex.Box x align="center" gap="small" className={CSS.BE("shortcut-sheet", "keys")}>
    {bindings.map((binding, i) => (
      <Fragment key={i}>
        {i > 0 && (
          <Text.Text level="small" color={8} el="span">
            or
          </Text.Text>
        )}
        <Shortcut.Text binding={binding} level="small" el="span" />
      </Fragment>
    ))}
  </Flex.Box>
);

const EntryRow = ({ entry }: { entry: Entry }): ReactElement => (
  <Flex.Box
    x
    align="center"
    justify="between"
    gap="medium"
    className={CSS.BE("shortcut-sheet", "entry")}
    data-command={entry.key}
  >
    <Text.Text level="small" color={10} className={CSS.BE("shortcut-sheet", "name")}>
      {entry.name}
    </Text.Text>
    <Bindings bindings={entry.bindings} />
  </Flex.Box>
);

const SectionView = ({ section }: { section: Section }): ReactElement => (
  <Flex.Box y gap="tiny" className={CSS.BE("shortcut-sheet", "section")}>
    <Text.Text
      level="small"
      weight={500}
      color={8}
      className={CSS.BE("shortcut-sheet", "heading")}
    >
      {section.name}
    </Text.Text>
    {section.entries.map((entry) => (
      <EntryRow key={entry.key} entry={entry} />
    ))}
  </Flex.Box>
);

// The sections the sheet shows: the commands a key runs now, then the gestures of the
// first area that has any.
const withGestures = (sections: Section[]): Section[] => {
  const area = sections.find(({ name }) => GESTURES[name] != null);
  if (area == null) return sections;
  return [...sections, { name: "Mouse", entries: GESTURES[area.name] }];
};

const filter = (sections: Section[], term: string, keys: string | null): Section[] =>
  sections
    .map((section) => ({
      ...section,
      entries: section.entries.filter((entry) =>
        keys != null
          ? entry.bindings.some((b) => Shortcut.format(b) === keys)
          : matches(entry.name, term),
      ),
    }))
    .filter(({ entries }) => entries.length > 0);

const Footer = ({ onClose }: { onClose: () => void }): ReactElement => {
  const openSettings = Settings.useOpen(Settings.KEYBOARD_SECTION);
  return (
    <Flex.Box
      x
      align="center"
      justify="between"
      className={CSS.BE("shortcut-sheet", "footer")}
    >
      <Text.Text level="small" color={8}>
        <Shortcut.Text command={Command.SHEET_COMMAND} level="small" el="span">
          Show or hide
        </Shortcut.Text>
      </Text.Text>
      <Button.Button
        size="small"
        variant="text"
        onClick={() => {
          onClose();
          openSettings();
        }}
      >
        <Icon.Settings />
        Change keys
      </Button.Button>
    </Flex.Box>
  );
};

/**
 * Shows the keys that run a command now: the keys of the focused area first, then the
 * keys of the window, then the mouse gestures. Mod+/ shows and hides it.
 */
export const Sheet = (): ReactElement => {
  const ctx = Shortcut.useContext();
  const [visible, setVisible] = useState(false);
  const [sections, setSections] = useState<Section[]>([]);
  const search = useSearch();
  const close = () => {
    search.clear();
    setVisible(false);
  };
  // The sheet reads the keys at the moment it opens, before it takes the focus.
  Shortcut.useCommand(Command.SHEET_COMMAND, () => {
    if (visible) {
      close();
      return;
    }
    setSections(collect(ctx));
    setVisible(true);
  });
  const shown = filter(withGestures(sections), search.props.term, search.props.keys);
  return (
    <Dialog.Frame
      visible={visible}
      onVisibleChange={(v) => {
        if (!v) close();
      }}
      variant="modal"
      bordered={false}
    >
      <Dialog.Dialog
        className={CSS.BE("shortcut-sheet", "dialog")}
        pack
        rounded="small"
      >
        <Flex.Box y gap={0} full>
          <Flex.Box x align="center" className={CSS.BE("shortcut-sheet", "header")}>
            <Search {...search.props} autoFocus={visible} size="huge" />
          </Flex.Box>
          <div className={CSS.BE("shortcut-sheet", "body")}>
            {shown.map((section) => (
              <SectionView key={section.name} section={section} />
            ))}
            {shown.length === 0 && (
              <Text.Text
                level="small"
                color={8}
                className={CSS.BE("shortcut-sheet", "empty")}
              >
                No shortcut matches
              </Text.Text>
            )}
          </div>
          <Footer onClose={close} />
        </Flex.Box>
      </Dialog.Dialog>
    </Dialog.Frame>
  );
};
