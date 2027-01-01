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
import { Modal } from "@synnaxlabs/lyra/modal";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Text } from "@synnaxlabs/lyra/text";
import {
  type CSSProperties,
  Fragment,
  type ReactElement,
  useEffect,
  useRef,
  useState,
} from "react";

import { pressMatches, Search, useSearch } from "@/app/command/Search";
import {
  collect,
  collectUnavailable,
  type Entry,
  matches,
  type Section,
} from "@/app/command/sections";
import { Settings } from "@/app/settings";
import { Command } from "@/feature/command";
import { CSS } from "@/platform/css";
import { Empty } from "@/platform/empty";
import { Panel } from "@/platform/panel";

const TITLE = "Keyboard shortcuts";

const ICON = <Icon.Keyboard.Command />;

const MAX_COLUMNS = 3;

// The lines of one column, so that three columns fit the window of a laptop.
const COLUMN_LINES = 18;

// A section takes two lines more than its entries: its heading and the space below it.
const countColumns = (sections: Section[]): number => {
  const lines = sections.reduce((sum, { entries }) => sum + entries.length + 2, 0);
  return Math.min(Math.ceil(lines / COLUMN_LINES), MAX_COLUMNS);
};

const Bindings = ({ bindings }: Pick<Entry, "bindings">): ReactElement => (
  <Flex.Box x align="center" gap="small" className={CSS.BE("shortcut-sheet", "keys")}>
    {bindings.map((binding, i) => (
      <Fragment key={i}>
        {i > 0 && (
          <Text.Text level="small" color={8}>
            or
          </Text.Text>
        )}
        <Shortcut.Text binding={binding} level="small" el="span" />
      </Fragment>
    ))}
  </Flex.Box>
);

interface EntryRowProps {
  entry: Entry;
  faded: boolean;
}

const EntryRow = ({ entry, faded }: EntryRowProps): ReactElement => (
  <Flex.Box
    x
    align="center"
    justify="between"
    gap="medium"
    className={CSS.cls(
      CSS.BE("shortcut-sheet", "entry"),
      faded && CSS.BEM("shortcut-sheet", "entry", "faded"),
    )}
    aria-hidden={faded}
    data-command={entry.key}
  >
    <Text.Text level="small" color={10} className={CSS.BE("shortcut-sheet", "name")}>
      {entry.name}
    </Text.Text>
    <Bindings bindings={entry.bindings} />
  </Flex.Box>
);

interface SectionViewProps {
  section: Section;
  isMatch: (entry: Entry) => boolean;
}

const SectionView = ({ section, isMatch }: SectionViewProps): ReactElement => {
  const faded = !section.entries.some(isMatch);
  return (
    <Flex.Box y empty className={CSS.BE("shortcut-sheet", "section")}>
      <Text.Text
        level="small"
        weight={500}
        color={8}
        className={CSS.cls(
          CSS.BE("shortcut-sheet", "heading"),
          faded && CSS.BEM("shortcut-sheet", "heading", "faded"),
        )}
        aria-hidden={faded}
      >
        {section.name}
      </Text.Text>
      {section.entries.map((entry) => (
        <EntryRow key={entry.key} entry={entry} faded={!isMatch(entry)} />
      ))}
    </Flex.Box>
  );
};

const textsOf = ({ bindings }: Entry): string[] =>
  bindings.map((binding) => Shortcut.format(binding));

const MATCH_SELECTOR = `.${CSS.BE("shortcut-sheet", "entry")}:not([aria-hidden=true])`;

interface UnavailableProps {
  sections: Section[];
}

/** The keys that do not work now, each under what a person does first to use it. */
const Unavailable = ({ sections }: UnavailableProps): ReactElement => (
  <div
    className={CSS.cls(
      CSS.BE("shortcut-sheet", "body"),
      CSS.BEM("shortcut-sheet", "body", "unavailable"),
    )}
  >
    <div className={CSS.BE("shortcut-sheet", "columns")}>
      {sections.map(({ name, entries }) => (
        <Flex.Box key={name} y empty className={CSS.BE("shortcut-sheet", "section")}>
          <Text.Text color={11} className={CSS.BE("shortcut-sheet", "requirement")}>
            {name}
          </Text.Text>
          {entries.map((entry) => (
            <EntryRow key={entry.key} entry={entry} faded={false} />
          ))}
        </Flex.Box>
      ))}
    </div>
  </div>
);

interface ListProps {
  sections: Section[];
  /** The keys that do not work now, which show when a search finds only them. */
  unavailable: Section[];
  term: string;
  /** The text of each chord of the pressed keys, which replace the term. */
  keys: string[] | null;
}

/**
 * The sections in columns. A search fades each entry that does not match in its place,
 * so nothing moves while a person types.
 */
const List = ({ sections, unavailable, term, keys }: ListProps): ReactElement => {
  const ref = useRef<HTMLDivElement>(null);
  const isMatch = (entry: Entry): boolean =>
    keys != null
      ? pressMatches(textsOf(entry), keys)
      : matches([entry.name, ...(entry.aliases ?? [])], term);
  const searching = keys != null || term.trim().length > 0;
  const none = !sections.some(({ entries }) => entries.some(isMatch));
  const found = none
    ? unavailable
        .map(({ name, entries }) => ({ name, entries: entries.filter(isMatch) }))
        .filter(({ entries }) => entries.length > 0)
    : [];
  // In a window too short for the whole list, the first match can be out of view.
  useEffect(() => {
    if (!searching) return;
    ref.current?.querySelector(MATCH_SELECTOR)?.scrollIntoView({ block: "nearest" });
  }, [searching, term, keys]);
  return (
    <Flex.Box y empty className={CSS.BE("shortcut-sheet", "list")}>
      <div ref={ref} className={CSS.BE("shortcut-sheet", "body")}>
        <div
          className={CSS.cls(
            CSS.BE("shortcut-sheet", "columns"),
            none && CSS.BEM("shortcut-sheet", "columns", "hidden"),
          )}
        >
          {sections.map((section) => (
            <SectionView key={section.name} section={section} isMatch={isMatch} />
          ))}
        </div>
      </div>
      {found.length > 0 && <Unavailable sections={found} />}
      {none && found.length === 0 && (
        <Empty.Action
          level="small"
          message="No shortcuts match"
          className={CSS.BE("shortcut-sheet", "empty")}
        />
      )}
    </Flex.Box>
  );
};

/**
 * Shows the keys that run a command now, grouped by what the commands are for, and the
 * mouse gestures of the focused tab in its current mode. A search that finds none of
 * them says how to use the keys that match. Mod+/ shows and hides it.
 */
export const Sheet = (): ReactElement => {
  const ctx = Shortcut.useContext();
  const [opening, setOpening] = useState(false);
  const [visible, setVisible] = useState(false);
  const [sections, setSections] = useState<Section[]>([]);
  const [unavailable, setUnavailable] = useState<Section[]>([]);
  const [editable, setEditable] = useState(false);
  const search = useSearch();
  const getGestures = Panel.useGetFocusedGestures();
  const close = () => {
    search.clear();
    setVisible(false);
  };
  const handleEdit = () => {
    close();
    ctx.run(Settings.OPEN_KEYBOARD_COMMAND);
  };
  Shortcut.useCommand(Command.SHEET_COMMAND, () => {
    if (visible) close();
    else setOpening(true);
  });
  // The command palette still holds the focus when it runs the command. By this effect,
  // it has given the focus back, and the sheet has not taken it yet. A layout effect is
  // too early: the keys of the palette still count there.
  useEffect(() => {
    if (!opening) return;
    setOpening(false);
    setEditable(ctx.available(Settings.OPEN_KEYBOARD_COMMAND));
    setSections(collect(ctx, getGestures()));
    setUnavailable(collectUnavailable(ctx));
    setVisible(true);
  }, [opening]);
  const { term, keys } = search.props;
  return (
    <Dialog.Frame
      visible={visible}
      onVisibleChange={(v) => {
        if (!v) close();
      }}
      variant="modal"
      bordered={false}
    >
      <Modal.Frame
        className={CSS.BE("shortcut-sheet", "dialog")}
        style={
          { "--pluto-shortcut-sheet-columns": countColumns(sections) } as CSSProperties
        }
      >
        <Modal.Header icon={ICON}>{TITLE}</Modal.Header>
        <Flex.Box
          x
          align="center"
          justify="between"
          gap="medium"
          className={CSS.BE("shortcut-sheet", "bar")}
        >
          <Flex.Box x className={CSS.BE("shortcut-sheet", "search")}>
            <Search
              {...search.props}
              bindings={[...sections, ...unavailable].flatMap(({ entries }) =>
                entries.flatMap(textsOf),
              )}
              autoFocus
            />
          </Flex.Box>
          {editable && (
            <Button.Button variant="outlined" onClick={handleEdit}>
              Edit shortcuts
            </Button.Button>
          )}
        </Flex.Box>
        <List sections={sections} unavailable={unavailable} term={term} keys={keys} />
      </Modal.Frame>
    </Dialog.Frame>
  );
};
