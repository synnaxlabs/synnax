// SCRATCH: the options for the entries of Source and Output, behind a switch. Never merge.

import type { channel, resource } from "@synnaxlabs/client";
import { resource as clientResource, task } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { Resource, Task } from "@synnaxlabs/pluto";
import { type ReactElement, type ReactNode, useSyncExternalStore } from "react";

import type { Source } from "@/feature/channel/overview/sources";
import { CSS } from "@/platform/css";
import { Search } from "@/platform/search";
import { Task as PlatformTask } from "@/platform/task";
import { Tree } from "@/platform/tree";

const KEY = "synnax-source-option";
const NAMES = ["Today", "1", "2", "3"];
const TIPS = [
  "Today: a form",
  "1. By place, one line",
  "2. By task, two lines",
  "3. Grouped under the place",
];
const read = (): number => Number(localStorage.getItem(KEY) ?? "2");
const listeners = new Set<() => void>();
const subscribe = (cb: () => void): (() => void) => {
  listeners.add(cb);
  return () => listeners.delete(cb);
};
export const useOption = (): number => useSyncExternalStore(subscribe, read);

export const Switch = (): ReactElement => {
  const option = useOption();
  return (
    <Flex.Box x gap="tiny" align="center">
      {NAMES.map((name, i) => (
        <Button.Button
          key={name}
          size="small"
          variant={option === i ? "filled" : "text"}
          textColor={option === i ? undefined : 9}
          tooltip={TIPS[i]}
          onClick={() => {
            localStorage.setItem(KEY, String(i));
            listeners.forEach((l) => l());
          }}
        >
          {name}
        </Button.Button>
      ))}
    </Flex.Box>
  );
};

const cls = (name: string): string => CSS.BE("channel-source", name);

interface ResolvedProps {
  id: resource.ID;
  children: (props: {
    name: string;
    icon: ReactNode;
    type?: ReactNode;
    open?: () => void;
  }) => ReactElement;
}

const Resolved = ({ id, children }: ResolvedProps): ReactElement | null => {
  const r = Resource.useResultMultiple({ ids: [id] }).data?.[0];
  const Item = Tree.useItems()[id.type] ?? Tree.DefaultItem;
  if (r == null) return null;
  const base = { name: r.name, icon: Item.icon(r), type: Item.typeName };
  if (!Item.selectable) return children(base);
  return (
    <Item.OnSelect>
      {(open) => children({ ...base, open: () => open(r) })}
    </Item.OnSelect>
  );
};

interface LineProps {
  open?: () => void;
  tooltip?: string;
  className?: string;
  children: ReactNode;
}

const Line = ({ open, className, children }: LineProps): ReactElement =>
  open == null ? (
    <div className={CSS.cls(cls("item"), className)}>{children}</div>
  ) : (
    <Button.Button
      el="div"
      variant="text"
      full="x"
      justify="start"
      className={CSS.cls(cls("item"), cls("item-open"), className)}
      onClick={open}
    >
      {children}
    </Button.Button>
  );

const State = ({ taskKey }: { taskKey: task.Key }): ReactElement | null => {
  const tsk = Task.useResult({ key: taskKey }).data;
  if (tsk?.status == null) return null;
  return (
    <span className={cls("state")}>
      <Search.TaskState status={tsk.status} running={tsk.status.details.running} />
    </span>
  );
};

/** The mark of a task whose changes are not deployed, as in the Tasks toolbar. */
const Drift = ({ taskKey }: { taskKey: task.Key }): ReactElement | null => {
  const tsk = Task.useResult({ key: taskKey }).data;
  if (tsk == null || !task.drifted(tsk.payload)) return null;
  return (
    <Tooltip.Dialog>
      <Text.Text level="small">Configuration changed since deploy</Text.Text>
      <Text.Text el="span" level="small" status="warning">
        <Icon.Refresh />
      </Text.Text>
    </Tooltip.Dialog>
  );
};

/** The icon of the make, as on the tab of the task. */
const Make = ({ taskKey }: { taskKey: task.Key }): ReactElement => {
  const { getIcon } = PlatformTask.useRegistry();
  const tsk = Task.useResult({ key: taskKey }).data;
  return <span className={cls("icon")}>{getIcon(tsk?.type ?? "")}</span>;
};

const Name = ({ children, quiet }: { children: string; quiet?: boolean }) => (
  <Text.Text
    el="span"
    overflow="fade"
    color={quiet ? 9 : 10}
    weight={quiet ? 400 : 500}
    className={cls("name")}
  >
    {children}
  </Text.Text>
);

const Address = ({ children }: { children: string }) =>
  children === "" ? null : (
    <Text.Text el="span" color={9} overflow="fade" className={cls("address")}>
      {children}
    </Text.Text>
  );

const Type = ({ children }: { children: ReactNode }) => (
  <Text.Text el="span" color={9} className={cls("type")}>
    {children}
  </Text.Text>
);

/** One place that one record reads or writes. */
interface Pair {
  id: resource.ID;
  point?: channel.Point;
}

const toPairs = (records: Source[]): Pair[] =>
  records.flatMap(({ id, points }): Pair[] =>
    points.length === 0 ? [{ id }] : points.map((point) => ({ id, point })),
  );

const Plain = ({ id }: { id: resource.ID }): ReactElement => (
  <Resolved id={id}>
    {({ name, icon, type, open }) => (
      <Line open={open}>
        {id.type === "task" ? (
          <Make taskKey={id.key} />
        ) : (
          <span className={cls("icon")}>{icon}</span>
        )}
        <Name>{name}</Name>
        {id.type === "task" && <Drift taskKey={id.key} />}
        <span className={cls("end")}>
          {id.type === "task" ? <State taskKey={id.key} /> : <Type>{type}</Type>}
        </span>
      </Line>
    )}
  </Resolved>
);

/** The device and its port. Opens the device when it stands inside an item. */
const Place = ({ point, inside }: { point: channel.Point; inside?: boolean }) => {
  if (point.device == null) return <Name>{point.address}</Name>;
  return (
    <Resolved id={point.device}>
      {({ name, icon, open }) => {
        const content = (
          <>
            <span className={cls("icon")}>{icon}</span>
            <Name>{name}</Name>
            <Address>{point.address}</Address>
          </>
        );
        if (open == null || !inside)
          return <span className={cls("place")}>{content}</span>;
        return (
          <Button.Button
            variant="text"
            size="small"
            level="p"
            className={CSS.cls(cls("place"), cls("place-open"))}
            tooltip={`Open ${name}`}
            onClick={(e) => {
              e.stopPropagation();
              open();
            }}
          >
            {content}
          </Button.Button>
        );
      }}
    </Resolved>
  );
};

const Disabled = ({ point }: { point: channel.Point }) =>
  point.disabled ? <Type>Disabled</Type> : null;

/** 1. The place is the subject. The task and its state follow in fixed columns. */
const ByPlace = ({ records }: { records: Source[] }): ReactElement => (
  <div className={cls("list")}>
    {toPairs(records).map(({ id, point }, i) =>
      point == null ? (
        <Plain key={i} id={id} />
      ) : (
        <Resolved key={i} id={id}>
          {({ name, open }) => (
            <Line open={open} className={cls("by-place")}>
              <Place point={point} inside />
              <span className={cls("end")}>
                <Disabled point={point} />
                <span className={cls("task")}>
                  <Drift taskKey={id.key} />
                  <Name quiet>{name}</Name>
                </span>
                <State taskKey={id.key} />
              </span>
            </Line>
          )}
        </Resolved>
      ),
    )}
  </div>
);

/** 2. The task is the subject. Its place is the second line. */
const ByTask = ({ records }: { records: Source[] }): ReactElement => (
  <div className={cls("list")}>
    {records.map(({ id, points }) =>
      points.length === 0 ? (
        <Plain key={clientResource.idToString(id)} id={id} />
      ) : (
        <Resolved key={clientResource.idToString(id)} id={id}>
          {({ name, open }) => (
            <Line open={open} className={cls("by-task")}>
              <Make taskKey={id.key} />
              <span className={cls("stack")}>
                <span className={cls("title")}>
                  <Name>{name}</Name>
                  <Drift taskKey={id.key} />
                </span>
                {points.map((point, i) => (
                  <span key={i} className={cls("sub")}>
                    <Place point={point} />
                    <Disabled point={point} />
                  </span>
                ))}
              </span>
              <span className={cls("end")}>
                <State taskKey={id.key} />
              </span>
            </Line>
          )}
        </Resolved>
      ),
    )}
  </div>
);

/** 3. Each place shows once, with the tasks that use it beneath. */
const Grouped = ({ records }: { records: Source[] }): ReactElement => {
  const groups = new Map<string, { point: channel.Point; pairs: Pair[] }>();
  const plain: Pair[] = [];
  toPairs(records).forEach((pair) => {
    const { point } = pair;
    if (point == null) {
      plain.push(pair);
      return;
    }
    const device = point.device == null ? "" : clientResource.idToString(point.device);
    const key = `${device} ${point.address}`;
    const group = groups.get(key);
    if (group == null) groups.set(key, { point, pairs: [pair] });
    else group.pairs.push(pair);
  });
  return (
    <div className={cls("list")}>
      {[...groups].map(([key, { point, pairs }]) => (
        <div key={key} className={cls("group")}>
          {point.device == null ? (
            <Line>
              <Name>{point.address}</Name>
            </Line>
          ) : (
            <Resolved id={point.device}>
              {({ name, icon, open }) => (
                <Line open={open}>
                  <span className={cls("icon")}>{icon}</span>
                  <Name>{name}</Name>
                  <Address>{point.address}</Address>
                </Line>
              )}
            </Resolved>
          )}
          {pairs.map(({ id, point }) => (
            <Resolved key={id.key} id={id}>
              {({ name, icon, open }) => (
                <Line open={open} className={cls("child")}>
                  <span className={cls("icon")}>{icon}</span>
                  <Name>{name}</Name>
                  <Drift taskKey={id.key} />
                  <span className={cls("end")}>
                    {point != null && <Disabled point={point} />}
                    <State taskKey={id.key} />
                  </span>
                </Line>
              )}
            </Resolved>
          ))}
        </div>
      ))}
      {plain.map(({ id }) => (
        <Plain key={clientResource.idToString(id)} id={id} />
      ))}
    </div>
  );
};

export const Option = ({ records }: { records: Source[] }): ReactElement => {
  const option = useOption();
  if (option === 1) return <ByPlace records={records} />;
  if (option === 2) return <ByTask records={records} />;
  return <Grouped records={records} />;
};
