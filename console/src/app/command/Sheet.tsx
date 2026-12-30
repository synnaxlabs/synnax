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

import { pressMatches, Search, useSearch } from "@/app/command/Search";
import { collect, type Entry, matches, type Section } from "@/app/command/sections";
import { Settings } from "@/app/settings";
import { Command } from "@/feature/command";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import { Panel } from "@/platform/panel";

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

const textsOf = ({ bindings }: Entry): string[] =>
  bindings.map((binding) => Shortcut.format(binding));

const filter = (sections: Section[], term: string, keys: string[] | null): Section[] =>
  sections
    .map((section) => ({
      ...section,
      entries: section.entries.filter((entry) =>
        keys != null ? pressMatches(textsOf(entry), keys) : matches(entry.name, term),
      ),
    }))
    .filter(({ entries }) => entries.length > 0);

interface FooterProps {
  /** Leaves out the button that changes the keys when absent. */
  onChangeKeys?: () => void;
}

const Footer = ({ onChangeKeys }: FooterProps): ReactElement => (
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
    {onChangeKeys != null && (
      <Button.Button size="small" variant="text" onClick={onChangeKeys}>
        <Icon.Settings />
        Change keys
      </Button.Button>
    )}
  </Flex.Box>
);

/**
 * Shows the keys that run a command now: the keys of the focused area first, then the
 * keys of the window, then the mouse gestures of the focused tab in its current mode.
 * Mod+/ shows and hides it.
 */
export const Sheet = (): ReactElement => {
  const ctx = Shortcut.useContext();
  const [visible, setVisible] = useState(false);
  const [sections, setSections] = useState<Section[]>([]);
  const [changeKeys, setChangeKeys] = useState(false);
  const search = useSearch();
  const getGestures = Panel.useGetFocusedGestures();
  const close = () => {
    search.clear();
    setVisible(false);
  };
  const handleChangeKeys = () => {
    close();
    ctx.run(Settings.OPEN_KEYBOARD_COMMAND);
  };
  // The sheet reads the keys at the moment it opens, before it takes the focus.
  Shortcut.useCommand(Command.SHEET_COMMAND, () => {
    if (visible) {
      close();
      return;
    }
    const gestures = getGestures();
    const keys = collect(ctx);
    // The window provides it only while it shows the workspace, where a tab can open.
    setChangeKeys(ctx.available(Settings.OPEN_KEYBOARD_COMMAND));
    setSections(
      gestures.length === 0 ? keys : [...keys, { name: "Mouse", entries: gestures }],
    );
    setVisible(true);
  });
  const shown = filter(sections, search.props.term, search.props.keys);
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
        aria-label="Keyboard shortcuts"
        className={CSS.BE("shortcut-sheet", "dialog")}
        pack
        rounded="small"
      >
        <Flex.Box y gap={0} full>
          <Flex.Box x align="center" className={CSS.BE("shortcut-sheet", "header")}>
            <Search
              {...search.props}
              bindings={sections.flatMap(({ entries }) => entries.flatMap(textsOf))}
              autoFocus
              size="huge"
            />
          </Flex.Box>
          <div className={CSS.BE("shortcut-sheet", "body")}>
            {shown.length === 0 ? (
              <Empty.Action level="small" message="No shortcuts match" />
            ) : (
              <div className={CSS.BE("shortcut-sheet", "columns")}>
                {shown.map((section) => (
                  <SectionView key={section.name} section={section} />
                ))}
              </div>
            )}
          </div>
          <Footer onChangeKeys={changeKeys ? handleChangeKeys : undefined} />
        </Flex.Box>
      </Dialog.Dialog>
    </Dialog.Frame>
  );
};
