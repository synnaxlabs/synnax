// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/app/linked/ProjectSelector.css";

import type { project } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Dialog } from "@synnaxlabs/lyra/dialog";
import { Header } from "@synnaxlabs/lyra/header";
import type { List } from "@synnaxlabs/lyra/list";
import { Menu } from "@synnaxlabs/lyra/menu";
import { Select } from "@synnaxlabs/lyra/select";
import { Text } from "@synnaxlabs/lyra/text";
import { Flux } from "@synnaxlabs/pluto";
import { Fragment, type ReactElement, useEffect, useState } from "react";

import { Ready } from "@/app/linked/Scope";
import { Project } from "@/feature/project";
import { CSS } from "@/platform/css";
import { Linked } from "@/platform/linked";
import { Session } from "@/session";

const SEPARATOR = "|";
const keyOf = (core: string, key: project.Key): string => `${core}${SEPARATOR}${key}`;
const split = (key: string): [string, project.Key] => {
  const at = key.indexOf(SEPARATOR);
  return [key.slice(0, at), key.slice(at + 1)];
};

const CORES = Session.Linked.CORES.map(({ key }) => key);

interface Projects extends Flux.UseListReturn<project.Key, project.Project> {
  /** Selects a project in the session of its Core. */
  select: (key: project.Key) => void;
}

interface SourceProps {
  core: string;
  term: string;
  onChange: (core: string, projects: Projects) => void;
}

// Lists the projects of one Core inside the scope of that Core.
const Source = ({ core, term, onChange }: SourceProps): null => {
  const dispatch = Session.useDispatch();
  const list = Flux.useList((client) => client.projects, {
    name: "projects",
    pageSize: 20,
  });
  const { search, data, getItem } = list;
  useEffect(() => search?.(term), [term]);
  useEffect(() => {
    const select = (key: project.Key) => dispatch(Session.Project.select(key));
    onChange(core, { ...list, select });
  }, [core, data, getItem]);
  return null;
};

interface HeadingProps {
  core: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}

/** Names the Core of the projects under it, and says when its link is down. */
const Heading = ({ core, open, onOpenChange }: HeadingProps): ReactElement => {
  const link = Session.Linked.useLink(core);
  let state: string | null = null;
  if (link.lostAt != null) state = "Link lost";
  else if (!Session.Linked.isLinked(link))
    state = link.variant === "error" ? "No link" : "Connecting";
  return (
    <Header.Group
      open={open}
      onOpenChange={onOpenChange}
      className={CSS.B("project-heading")}
    >
      <Linked.LinkIndicator core={core} />
      {Session.Linked.nameOf(core)}
      {state != null && (
        <Text.Text level="small" color={9}>
          {state}
        </Text.Text>
      )}
    </Header.Group>
  );
};

interface ItemProps extends List.ItemProps<string> {
  core: string;
}

const Item = ({ core, ...rest }: ItemProps): ReactElement => {
  const linked = Session.Linked.isLinked(Session.Linked.useLink(core));
  return (
    <Linked.InCore core={core}>
      {Project.listItem({ ...rest, key: rest.itemKey, index: 0, disabled: !linked })}
    </Linked.InCore>
  );
};

const CreateButton = ({ onClick }: { onClick: () => void }): ReactElement => {
  const openCreate = Project.useCreateModal();
  const onCore = Session.Linked.useOnCore();
  const handleClick = () => {
    onClick();
    openCreate();
  };
  return (
    <Button.CreateListItem size="small" onClick={handleClick}>
      {`New project${onCore}`}
    </Button.CreateListItem>
  );
};

const menu: Menu.ContextMenuProps["menu"] = ({ keys, ...rest }) => {
  if (keys.length === 0) return null;
  const [core, key] = split(keys[0]);
  return (
    <Linked.InCore core={core}>
      {Project.listContextMenu({ ...rest, keys: [key] })}
    </Linked.InCore>
  );
};

/** The project picker of a window with links: one group of projects for each Core. */
export const ProjectSelector = (): ReactElement => {
  const own = Session.Linked.useKey();
  const selected = Session.Project.useSelectOptionalSelected();
  const [visible, setVisible] = useState(false);
  const [term, setTerm] = useState("");
  const [closed, setClosed] = useState<string[]>([]);
  const [lists, setLists] = useState<Record<string, Projects>>({});
  const menuProps = Menu.useContextMenu();
  const linked = Session.Linked.useLinked();
  const handleLists = (core: string, projects: Projects): void =>
    setLists((prev) => ({ ...prev, [core]: projects }));
  // A search looks in every group, so a closed one hides no match.
  const isOpen = (core: string): boolean => term !== "" || !closed.includes(core);
  const groups = CORES.map((core) => ({
    core,
    keys: isOpen(core) ? (lists[core]?.data ?? []).map((k) => keyOf(core, k)) : [],
  }));
  const data = groups.flatMap(({ keys }) => keys);
  const getOne = (key: string): project.Project | undefined => {
    const [core, item] = split(key);
    return lists[core]?.getItem?.(item);
  };
  const getItem = ((key: string | string[]) =>
    Array.isArray(key)
      ? key.map(getOne).filter((item) => item != null)
      : getOne(key)) as unknown as List.GetItem<string, project.Project>;
  const subscribe = (listener: () => void, key: string): (() => void) => {
    const [core, item] = split(key);
    return lists[core]?.subscribe?.(listener, item) ?? (() => {});
  };
  const close = (): void => setVisible(false);
  const handleChange = (key: string | null): void => {
    if (key == null) return;
    const [core, item] = split(key);
    lists[core]?.select(item);
    Session.Linked.activate(core);
    close();
  };
  const heading = (core: string): ReactElement => (
    <Heading
      key={core}
      core={core}
      open={isOpen(core)}
      onOpenChange={(open) =>
        setClosed((prev) => (open ? prev.filter((k) => k !== core) : [...prev, core]))
      }
    />
  );
  // A group with no project to show still has its heading, before the next project or
  // after the last one. In a search it goes, unless the search could not ask its Core.
  const before = new Map<string, string[]>();
  let waiting: string[] = [];
  for (const { core, keys } of groups) {
    if (keys.length > 0 || term === "" || !linked[core]) waiting.push(core);
    if (keys.length === 0) continue;
    before.set(keys[0], waiting);
    waiting = [];
  }
  const last = data.at(-1);
  const listItem = ({ key, ...props }: List.ItemRenderProps<string>) => (
    <Fragment key={key}>
      {before.get(key)?.map(heading)}
      <Item {...props} core={split(key)[0]} />
      {key === last && waiting.map(heading)}
    </Fragment>
  );
  return (
    <>
      {CORES.map((core) => (
        <Linked.InCore key={core} core={core}>
          <Source core={core} term={term} onChange={handleLists} />
        </Linked.InCore>
      ))}
      <Menu.ContextMenu menu={menu} {...menuProps}>
        <Dialog.Frame visible={visible} onVisibleChange={setVisible}>
          <Select.Frame<string, project.Project>
            data={data}
            value={selected == null ? undefined : keyOf(own, selected)}
            onChange={handleChange}
            getItem={getItem}
            subscribe={subscribe}
            onFetchMore={() => CORES.forEach((core) => lists[core]?.more?.())}
          >
            <Dialog.Trigger
              size="large"
              variant="text"
              className={CSS.BE("project-selector", "trigger")}
              hideCaret
            >
              {selected != null && (
                <Project.TriggerAvatar itemKey={keyOf(own, selected)} />
              )}
            </Dialog.Trigger>
            <Select.Dialog
              className={CSS.B("project-selector-dialog")}
              onContextMenu={menuProps.open}
            >
              <Select.Body<string>
                resourceName="project"
                onSearch={setTerm}
                emptyContent={waiting.length > 0 ? waiting.map(heading) : undefined}
                footer={
                  <Ready fallback={null}>
                    <CreateButton onClick={close} />
                  </Ready>
                }
              >
                {listItem}
              </Select.Body>
            </Select.Dialog>
          </Select.Frame>
        </Dialog.Frame>
      </Menu.ContextMenu>
    </>
  );
};
