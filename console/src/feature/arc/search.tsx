// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { arc, resource } from "@synnaxlabs/client";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Arc } from "@synnaxlabs/pluto";
import type { ReactElement } from "react";

import { Arc as PlatformArc } from "@/platform/arc";
import { Code } from "@/platform/code";
import { Handle } from "@/platform/handle";
import { Palette } from "@/platform/palette";
import { Panel } from "@/platform/panel";
import { Search } from "@/platform/search";

const PREVIEW_LINES = 12;

const TYPE_LABELS: Record<arc.Type, string> = {
  automation: "Automation",
  module: "Module",
};

const useActions = (item: resource.Resource): Palette.Action[] => {
  const open = Panel.useOpenResource();
  const [enter, beside] = Search.useOpenActions(item, open, "Edit");
  const rename = Search.useRenameAction(item, Arc.useRename(), "Arc", String);
  return [enter, beside, rename].filter((a) => a != null);
};

const RowState = ({ arcKey }: { arcKey: arc.Key }): ReactElement => {
  const tsk = Arc.useResultTask({ arcKey }).data;
  return <Search.TaskSummary status={tsk?.status} />;
};

const Content = ({ item, ...rest }: Search.ContentProps): ReactElement => {
  const type = Arc.useResultType({ key: item.id.key }).data;
  const TypeIcon = type == null ? Icon.Arc : PlatformArc.TYPE_ICONS[type];
  return (
    <Search.Row {...rest} name={item.name} icon={<TypeIcon />}>
      {type === "automation" && <RowState arcKey={item.id.key} />}
    </Search.Row>
  );
};

interface AutomationFieldsProps {
  arcKey: arc.Key;
  name: string;
}

const AutomationFields = ({ arcKey, name }: AutomationFieldsProps): ReactElement => {
  const { taskStatus, taskRack, running } = Arc.useTaskControls(arcKey, name);
  const drifted = Arc.useDrifted({ arcKey });
  return (
    <Search.Fields
      fields={[
        { value: <Search.TaskState status={taskStatus} running={running} /> },
        { value: drifted ? <Search.Drifted /> : null },
        { value: taskRack === 0 ? null : <Search.RackName rackKey={taskRack} /> },
      ]}
    />
  );
};

const ModuleFields = ({ arcKey }: { arcKey: arc.Key }): ReactElement => {
  const compiled = Arc.useModuleStatus(arcKey);
  return (
    <Search.Fields
      fields={[
        {
          value:
            compiled.variant === "loading" ? null : <Search.State status={compiled} />,
        },
      ]}
    />
  );
};

const Path = ({ prog: { folder, handle } }: { prog: arc.Arc }): ReactElement => {
  const folders = PlatformArc.useFolders(folder);
  return (
    <Handle.Path
      path={folders && [...folders.map((f) => f.handle), handle].join(".")}
    />
  );
};

const Pane = ({ item }: Search.PartProps): ReactElement => {
  const prog = Arc.useResult({ key: item.id.key }).data;
  const actions = useActions(item);
  const TypeIcon = prog == null ? Icon.Arc : PlatformArc.TYPE_ICONS[prog.type];
  return (
    <>
      <Search.Detail
        icon={<TypeIcon />}
        title={item.name}
        aside={prog == null ? undefined : TYPE_LABELS[prog.type]}
      >
        {prog != null && <Path prog={prog} />}
        {prog != null &&
          (prog.type === "automation" ? (
            <AutomationFields arcKey={prog.key} name={prog.name} />
          ) : (
            <ModuleFields arcKey={prog.key} />
          ))}
        {prog != null &&
          (prog.source.mode === "text" ? (
            <Code.Preview
              code={prog.source.text.raw}
              language={Arc.NAME}
              lines={PREVIEW_LINES}
            />
          ) : (
            <Search.Entry icon={<Icon.Schematic />}>Graph program</Search.Entry>
          ))}
      </Search.Detail>
      <Palette.ActionBar actions={actions} />
    </>
  );
};

const REPLACED_ITEMS: PlatformArc.MenuItemKey[] = ["edit"];

/** Start and Stop live in the menu, never on a quick key. */
const ContextMenu = ({ item }: Search.PartProps): ReactElement => {
  const actions = useActions(item);
  return (
    <PlatformArc.ContextMenu
      keys={[item.id.key]}
      primaryMenuItems={<Palette.ActionItems actions={actions} />}
      replacedItems={REPLACED_ITEMS}
    />
  );
};

const ListItem = Search.createListItem({ Content, Pane, ContextMenu });

export const SEARCH_LIST_ITEMS: Search.ListItems = { arc: ListItem };
