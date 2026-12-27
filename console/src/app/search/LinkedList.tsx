// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/app/search/LinkedList.css";

import type { resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import type { List as Base } from "@synnaxlabs/lyra/list";
import type { Menu } from "@synnaxlabs/lyra/menu";
import { Text } from "@synnaxlabs/lyra/text";
import { type Flux, Resource } from "@synnaxlabs/pluto";
import { record } from "@synnaxlabs/x";
import { type ReactElement, useEffect, useState } from "react";

import { SEARCH_LIST_ITEMS } from "@/app/search/items";
import { Search } from "@/feature/search";
import { CSS } from "@/platform/css";
import { Linked } from "@/platform/linked";
import { Palette } from "@/platform/palette";
import { Session } from "@/session";

type Results = Flux.UseListReturn<string, resource.Resource>;

const SEPARATOR = "|";
const keyOf = (core: string, key: string): string => `${core}${SEPARATOR}${key}`;
const split = (key: string): [string, string] => {
  const at = key.indexOf(SEPARATOR);
  return [key.slice(0, at), key.slice(at + 1)];
};

const TYPES = record.keys(SEARCH_LIST_ITEMS);
const PAGE_SIZE = 20;

interface SourceProps {
  core: string;
  term: string;
  onChange: (core: string, results: Results) => void;
}

// Searches one Core inside the scope of that Core, so no Core waits for another.
const Source = ({ core, term, onChange }: SourceProps): null => {
  const results = Resource.useList({ query: { types: TYPES }, pageSize: PAGE_SIZE });
  const { search, data, answered } = results;
  useEffect(() => search?.(term), [term]);
  useEffect(() => onChange(core, results), [core, data, answered, results.getItem]);
  return null;
};

/** Takes the best result of each Core first, then the second best of each. */
const interleave = (lists: string[][]): string[] => {
  const longest = Math.max(0, ...lists.map((list) => list.length));
  return Array.from({ length: longest }, (_, i) =>
    lists.flatMap((list) => (i < list.length ? [list[i]] : [])),
  ).flat();
};

const EMPTY_CONTENT = (
  <Text.Text status="disabled" center level="h4">
    <Icon.Resources />
    No resources found
  </Text.Text>
);

const Notice = ({ core }: { core: string }): ReactElement | null => {
  const link = Session.Linked.useLink(core);
  if (Session.Linked.isLinked(link)) return null;
  const name = Session.Linked.nameOf(core);
  return (
    <Text.Text level="small" color={9} className={CSS.BE("palette", "notice")}>
      <Linked.LinkIndicator core={core} />
      {link.reached
        ? `The link to ${name} is lost, so its results can be missing.`
        : `${name} does not answer, so its results are missing.`}
    </Text.Text>
  );
};

/** The results of every Core of the window in one list. Each names its Core. */
export const LinkedList = ({
  value,
  ...rest
}: Palette.ListProps<resource.Resource>): ReactElement => {
  const own = Session.Linked.useKey();
  const others = Session.Linked.CORES.map(({ key }) => key).filter((k) => k !== own);
  const cores = [own, ...others];
  const [term, setTerm] = useState(value);
  const [results, setResults] = useState<Record<string, Results>>({});
  const handleChange = (core: string, next: Results): void =>
    setResults((prev) => ({ ...prev, [core]: next }));
  const data = interleave(
    cores.map((core) => (results[core]?.data ?? []).map((key) => keyOf(core, key))),
  );
  const getOne = (key: string): resource.Resource | undefined => {
    const [core, item] = split(key);
    return results[core]?.getItem?.(item);
  };
  const getItem = ((key: string | string[]) =>
    Array.isArray(key)
      ? key.map(getOne).filter((item) => item != null)
      : getOne(key)) as Base.GetItem<string, resource.Resource>;
  const subscribe = (listener: () => void, key: string): (() => void) => {
    const [core, item] = split(key);
    return results[core]?.subscribe?.(listener, item) ?? (() => {});
  };
  const listItem = ({ key, ...props }: Base.ItemProps<string>) => (
    <Linked.Bridge key={key} core={split(props.itemKey)[0]}>
      <Search.ListItem {...props} items={SEARCH_LIST_ITEMS} />
    </Linked.Bridge>
  );
  const pane = ({ itemKey }: Palette.PaneProps) => (
    <Linked.Bridge core={split(itemKey)[0]}>
      <Search.Part items={SEARCH_LIST_ITEMS} itemKey={itemKey} part="Pane" />
    </Linked.Bridge>
  );
  const menu: Menu.ContextMenuProps["menu"] = ({ keys }) =>
    keys.length === 1 ? (
      <Linked.Bridge core={split(keys[0])[0]}>
        <Search.Part
          key={keys[0]}
          items={SEARCH_LIST_ITEMS}
          itemKey={keys[0]}
          part="ContextMenu"
        />
      </Linked.Bridge>
    ) : null;
  return (
    <>
      {cores.map((core) => (
        <Linked.Bridge key={core} core={core}>
          <Source core={core} term={term} onChange={handleChange} />
        </Linked.Bridge>
      ))}
      <Palette.BaseList<resource.Resource>
        data={data}
        getItem={getItem}
        subscribe={subscribe}
        search={setTerm}
        more={() => cores.forEach((core) => results[core]?.more?.())}
        emptyContent={results[own]?.answered && EMPTY_CONTENT}
        notice={cores.map((core) => (
          <Notice key={core} core={core} />
        ))}
        listItem={listItem}
        pane={pane}
        menu={menu}
        value={value}
        {...rest}
      />
    </>
  );
};
