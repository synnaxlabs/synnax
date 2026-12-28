// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/rack/useUpdateModal.css";

import { type rack, type Synnax as Client, task } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Rack, Task } from "@synnaxlabs/pluto";
import { semver } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useState } from "react";

import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { Task as PlatformTask } from "@/platform/task";
import { Version } from "@/platform/version";

export interface UpdateModalParams {
  rackKey: rack.Key;
}

/**
 * @returns whether the Driver release of the Core replaces the one that the Driver has.
 * A Driver with a newer patch than its Core keeps it.
 */
const isOutdated = (driver: string, core: string): boolean =>
  !semver.equal(driver, core, { patchIgnored: true }) || semver.older(driver, core);

const startsAgain = ({ config }: task.Task): boolean =>
  config != null &&
  typeof config === "object" &&
  "autoStart" in config &&
  config.autoStart === true;

interface TasksProps extends PropsWithChildren {
  title: string;
}

const Tasks = ({ title, children }: TasksProps): ReactElement => (
  <Flex.Box y gap="small">
    <Text.Text level="small" color={9}>
      {title}
    </Text.Text>
    <Flex.Box y gap="small" className={CSS.BE("rack-update", "tasks")}>
      {children}
    </Flex.Box>
  </Flex.Box>
);

interface TaskItemProps extends PropsWithChildren {
  task: task.Task;
}

const TaskItem = ({ task: t, children }: TaskItemProps): ReactElement => {
  const { getIcon } = PlatformTask.useRegistry();
  return (
    <Flex.Box x align="center" justify="between" gap="large">
      <Flex.Box x align="center" gap="small" shrink>
        <Text.Text overflow="fade">
          {getIcon(t.type)}
          {t.name}
        </Text.Text>
        {task.drifted(t.payload) && <PlatformTask.Drifted />}
      </Flex.Box>
      {children}
    </Flex.Box>
  );
};

/** What the dialog shows when there is nothing to ask. */
type View = Pick<Status.SummaryProps, "variant" | "message" | "description">;

const CHECKING: View = { variant: "loading", message: "Checking the Driver" };

const CONNECTING: View = {
  variant: "loading",
  message: "Waiting for the Driver",
  description: "The Core started a moment ago, and the Driver may still connect.",
};

const NOT_CHECKING: View = {
  variant: "error",
  message: "Driver does not check for updates",
  description:
    "It is stopped, it logs in with a password, or it runs a release before v0.64. " +
    "Start it, or update it at its computer.",
};

const NOT_UPDATABLE: View = {
  variant: "error",
  message: "Driver cannot update or restart itself",
  description:
    "It does not run as a service, so nothing starts it again. Run " +
    "`synnax-driver install` at its computer.",
};

const progress = (
  { key, version }: rack.update.Request,
  check?: rack.update.Check,
): View => {
  if (check == null)
    return {
      variant: "loading",
      message: "Waiting for the Driver to come back",
      description: "If it does not come back, check its service at its computer.",
    };
  const restarts = check.version === version;
  if (check.stopping)
    return {
      variant: "loading",
      message: restarts
        ? "Restarting the Driver"
        : `Installing ${Version.format(version)} and restarting the Driver`,
    };
  if (check.request === key)
    return restarts
      ? {
          variant: "loading",
          message: "Waiting to restart the Driver",
          description:
            "The Driver started a moment ago. It must run for a minute first, or its " +
            "service can refuse to start it again. Its tasks run on.",
        }
      : {
          variant: "loading",
          message: `Getting ${Version.format(version)} ready`,
          description:
            "The Driver downloads and checks the release. If it started less than a " +
            "minute ago, it then waits before it restarts. Its tasks run on.",
        };
  return { variant: "loading", message: "Waiting for the Driver to start" };
};

const Update = ({
  rackKey,
  close,
}: Modals.ContentProps<UpdateModalParams, void>): ReactElement => {
  const name = Rack.useResult({ key: rackKey }).data?.name ?? "Driver";
  const { data: tasks, status: tasksStatus } = Task.useResultMultiple({
    where: { rack: { eq: rackKey }, internal: { eq: false } },
  });
  const read = async (client: Client): Promise<rack.update.State> =>
    await client.racks.retrieveUpdate(rackKey);
  const { data, error, refresh } = Core.usePoll(read);
  const { updateAsync, variant } = Rack.useRequestUpdate();
  // The request that this dialog saw, so an older one does not show as its result.
  const [seen, setSeen] = useState<string | null>(null);
  const requested = data?.requested;
  if (requested != null && requested.key !== seen) setSeen(requested.key);
  Modals.usePending(
    data == null
      ? error == null
      : requested == null && tasks == null && tasksStatus.variant !== "error",
  );

  const frame = (view: View, children?: ReactElement | false) => (
    <Modal.Frame className={CSS.B("rack-update")}>
      <Modal.Header icon={<Icon.Rack />}>{["Update or restart", name]}</Modal.Header>
      <Modal.Body gap="medium">
        <Status.Summary center {...view} />
        {children}
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End>
          <Button.Button variant="outlined" onClick={() => close()}>
            Close
          </Button.Button>
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );

  if (data == null) {
    if (error == null) return frame(CHECKING);
    return frame({
      variant: "error",
      message: "Failed to check the Driver",
      description: error.message,
    });
  }
  const { check, ended } = data;
  if (requested != null) return frame(progress(requested, check));
  // Without its tasks, the dialog would say that none runs.
  if (tasks == null) {
    if (tasksStatus.variant !== "error") return frame(CHECKING);
    return frame({
      variant: "error",
      message: "Failed to read the tasks of the Driver",
      description: tasksStatus.description ?? tasksStatus.message,
    });
  }
  const running = tasks.filter((t) => t.status?.details.running === true);
  if (ended != null && ended.failure == null && ended.request.key === seen) {
    const stopped = tasks.filter(
      (t) => ended.request.tasks.includes(t.key) && !running.includes(t),
    );
    return frame(
      {
        variant: "success",
        message: `Driver runs ${Version.format(ended.request.version)}`,
      },
      stopped.length > 0 && (
        <Tasks title="Tasks that ran before and do not run now">
          {stopped.map((t) => (
            <TaskItem key={t.key} task={t} />
          ))}
        </Tasks>
      ),
    );
  }
  if (check == null) return frame(data.waiting ? CONNECTING : NOT_CHECKING);
  if (!check.updatable) return frame(NOT_UPDATABLE);

  const release =
    data.version != null && isOutdated(check.version, data.version)
      ? data.version
      : null;
  const request = async (version: string): Promise<void> => {
    await updateAsync({ key: rackKey, version, tasks: running.map((t) => t.key) });
    refresh();
  };
  const has = `It has ${Version.format(check.version)} now.`;
  const props: Modals.ConfirmParams =
    release == null
      ? {
          title: "Restart Driver",
          message: `Restart ${name}`,
          description: `${has} It stops its tasks and starts again.`,
          confirm: { label: "Restart", variant: "warning" },
        }
      : {
          title: "Update Driver",
          message: `Update ${name} to ${Version.format(release)}`,
          description:
            `${has} It downloads and checks the release while its tasks run. Then ` +
            "it stops its tasks and starts again.",
          confirm: { label: "Update and restart", variant: "warning" },
        };
  return (
    <Modals.ConfirmLayout
      {...props}
      confirm={{ ...props.confirm, disabled: variant === "loading" }}
      icon={<Icon.Rack />}
      alternative={
        release == null
          ? undefined
          : { label: "Restart only", onClick: () => void request(check.version) }
      }
      onConfirm={() => void request(release ?? check.version)}
      onCancel={() => close()}
    >
      {ended?.failure != null && <Status.Summary variant="error" {...ended.failure} />}
      {running.length > 0 ? (
        <Tasks title="Tasks that run now">
          {running.map((t) => (
            <TaskItem key={t.key} task={t}>
              <Text.Text color={9} overflow="nowrap" shrink={0}>
                {startsAgain(t) ? "Starts again" : "Stays stopped"}
              </Text.Text>
            </TaskItem>
          ))}
        </Tasks>
      ) : (
        <Text.Text color={9}>No task runs on it now.</Text.Text>
      )}
    </Modals.ConfirmLayout>
  );
};

/** Opens a dialog that updates or restarts a standalone Driver from its Core. */
export const useUpdateModal = Modals.create<UpdateModalParams>(Update);
