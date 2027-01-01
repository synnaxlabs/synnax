// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/core-link/UpdateCores.css";

import { link as clientLink } from "@synnaxlabs/client";
import { link } from "@synnaxlabs/client/link/internal";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Modal } from "@synnaxlabs/lyra/modal";
import { Nav } from "@synnaxlabs/lyra/nav";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { Synnax } from "@synnaxlabs/pluto";
import { errors } from "@synnaxlabs/x";
import { type ReactElement, useState } from "react";

import {
  canUpdate,
  describePlanned,
  describeProgress,
  describeReload,
  describeUnreadDrivers,
  needsLine,
} from "@/feature/core-link/update";
import { Core } from "@/platform/core";
import { CSS } from "@/platform/css";
import { Modals } from "@/platform/modals";
import { Version } from "@/platform/version";
import { Session } from "@/session";

interface PlanProps {
  cores: link.PlannedCore[];
  version: string;
  /** The keys of the Cores that are to update. */
  updated: string[];
  /** The keys of the Cores that the person leaves out. */
  left: string[];
  onLeave: (left: string[]) => void;
}

/** Lists each Core with what the update does to it, in the order of the update. */
const Plan = ({ cores, version, updated, left, onLeave }: PlanProps): ReactElement => {
  const shown = cores.filter((core) => needsLine(core, version));
  if (shown.length === 0)
    return (
      <Status.Summary
        variant="success"
        message="Every Core and Driver has this release"
      />
    );
  return (
    <Flex.Box y gap="large" role="group" aria-label="Cores to update">
      {shown.map((core) => {
        const plan = { cores, updated, to: version };
        const { message, description } = describePlanned(core, plan);
        const can = canUpdate(core, version);
        return (
          <Modals.ConfirmCheckbox
            key={core.key}
            label={message}
            description={description}
            disabled={!can}
            value={can && !left.includes(core.key)}
            onChange={(update) =>
              onLeave(
                update ? left.filter((key) => key !== core.key) : [...left, core.key],
              )
            }
          />
        );
      })}
    </Flex.Box>
  );
};

interface ProgressProps {
  progress: link.CoreProgress[];
  version: string;
}

/** Lists where each Core is in the update. */
const Progress = ({ progress, version }: ProgressProps): ReactElement => (
  <Flex.Box
    el="ul"
    y
    gap="large"
    aria-label="Progress"
    className={CSS.BE("update-cores", "progress")}
  >
    {progress.map((core) => (
      <Flex.Box el="li" y gap="tiny" key={core.core.key}>
        <Text.Text weight={450}>{core.core.name}</Text.Text>
        <Status.Summary
          level="small"
          center={false}
          {...describeProgress(core, version)}
        />
      </Flex.Box>
    ))}
  </Flex.Box>
);

/** Says how the order ended. */
const describeEnd = (progress: link.CoreProgress[], version: string): string => {
  const at = progress.find(({ stage }) => stage !== "done");
  if (at == null) return `Every Core in this update has ${Version.format(version)}`;
  const { name } = at.core;
  return `The update stopped ${at.stage === "waiting" ? "before" : "at"} ${name}`;
};

export interface UpdateModalParams {
  /** The release to update to. */
  version: string;
}

type Phase = "plan" | "update" | "end";

/** The height with a plan for six Cores, in pixels. */
const FULL_HEIGHT = 790;

const Update = ({
  close,
  version,
}: Modals.ContentProps<UpdateModalParams, void>): ReactElement => {
  const client = Synnax.use();
  const [attempt, setAttempt] = useState(0);
  const [cores, setCores] = useState<link.PlannedCore[] | null>(null);
  const [left, setLeft] = useState<string[]>([]);
  const [error, setError] = useState<Error | null>(null);
  const [phase, setPhase] = useState<Phase>("plan");
  const [progress, setProgress] = useState<link.CoreProgress[]>([]);
  const [controller, setController] = useState<AbortController | null>(null);
  const [isStopped, setIsStopped] = useState(false);
  Modals.useBusy(phase === "update");
  Modals.usePending(cores == null && error == null);
  // Until this Core has the release too, each link to an updated Core says that it
  // needs an update.
  const shown =
    phase === "plan" ? [] : progress.filter(({ core }) => core.path.length === 1);
  Modals.useShown(shown.map(({ core }) => clientLink.resourceID(core.path[0])));

  useAsyncEffect(
    async (signal) => {
      if (client == null || signal.aborted) return;
      try {
        const planned = await link.planUpdate(client, version);
        if (signal.aborted) return;
        setCores(planned);
        setError(null);
      } catch (e) {
        if (!signal.aborted) setError(errors.fromUnknown(e));
      }
    },
    // The client changes when this Core comes back, and that must not plan again.
    [client == null, version, attempt],
  );

  const included = (cores ?? []).filter(
    (core) => canUpdate(core, version) && !left.includes(core.key),
  );

  const update = async (): Promise<void> => {
    if (client == null) return;
    const stop = new AbortController();
    setController(stop);
    setIsStopped(false);
    setError(null);
    setPhase("update");
    try {
      const ended = await link.updateInOrder({
        client,
        cores: included,
        version,
        onChange: setProgress,
        signal: stop.signal,
      });
      setProgress(ended);
    } catch (e) {
      setError(errors.fromUnknown(e));
    }
    setPhase("end");
  };

  // The last Core has none after it that a stop could spare.
  const isLast =
    progress.length > 0 && !progress.some(({ stage }) => stage === "waiting");
  const release = Version.format(version);
  const selected = Session.Core.useSelectSelected();
  const isServed =
    selected != null && Core.servesPage(selected, window.location.origin);
  const reload = isServed
    ? describeReload({
        cores: cores ?? [],
        updated: included.map(({ key }) => key),
        to: version,
      })
    : null;
  const unreadDrivers = describeUnreadDrivers(cores ?? []);
  const checkAgain = (): void => {
    setCores(null);
    setError(null);
    setProgress([]);
    setPhase("plan");
    setAttempt((prev) => prev + 1);
  };

  let message: string;
  let description: string;
  if (phase === "plan") {
    message = `Update your Cores to ${release}?`;
    description =
      "They update one at a time, from the top. If a Core has a problem after its update, the ones after it do not start. Each Core backs up its settings, users, and channels first. If its update fails, its earlier release comes back by itself.";
  } else if (phase === "update") {
    message = `Updating to ${release}`;
    const inWork = progress.find(
      ({ stage }) => stage === "updating" || stage === "drivers",
    );
    description =
      isStopped && inWork != null
        ? `It stops once ${inWork.core.name} is done. Keep this window open until then.`
        : "Keep this window open. Without it, no other Core starts.";
  } else {
    message = describeEnd(progress, version);
    const waiting = progress.filter(({ stage }) => stage === "waiting").length;
    description =
      waiting === 0
        ? ""
        : "The Cores that wait keep their release. Check again to go on from here.";
  }

  return (
    <Modal.Frame className={CSS.B("update-cores")} fullHeight={FULL_HEIGHT}>
      <Modal.Header icon={<Icon.Download />}>Update Cores</Modal.Header>
      <Modal.Body gap="medium">
        <Text.Text level="h3" weight={450}>
          {message}
        </Text.Text>
        {description.length > 0 && <Text.Text weight={450}>{description}</Text.Text>}
        {error != null && (
          <Status.Summary
            variant="error"
            center={false}
            message={phase === "plan" ? "Failed to read the Cores" : "The update ended"}
            description={error.message}
          />
        )}
        {phase === "plan" && cores == null && error == null && (
          <Status.Summary variant="loading" message="Reading each Core" />
        )}
        {phase === "plan" && cores != null && (
          <Plan
            cores={cores}
            version={version}
            updated={included.map(({ key }) => key)}
            left={left}
            onLeave={setLeft}
          />
        )}
        {phase === "plan" && unreadDrivers != null && (
          <Text.Text level="small" color={10}>
            {unreadDrivers}
          </Text.Text>
        )}
        {phase === "plan" && reload != null && (
          <Text.Text weight={450}>{reload}</Text.Text>
        )}
        {phase !== "plan" && <Progress progress={progress} version={version} />}
      </Modal.Body>
      <Modal.Footer>
        <Nav.Bar.End x align="center">
          {phase === "update" ? (
            <Button.Button
              variant="outlined"
              disabled={isStopped || isLast}
              onClick={() => {
                setIsStopped(true);
                controller?.abort();
              }}
            >
              Stop after this Core
            </Button.Button>
          ) : (
            <Button.Button
              variant="outlined"
              shortcut={Shortcut.CANCEL_COMMAND}
              onClick={() => close()}
            >
              {phase === "plan" ? "Cancel" : "Close"}
            </Button.Button>
          )}
          {phase === "plan" && error == null && (
            <Button.Button
              variant="filled"
              status={
                included.some(({ activities }) => activities.length > 0)
                  ? "error"
                  : "success"
              }
              command={Shortcut.SUBMIT_COMMAND}
              shortcut
              disabled={client == null || included.length === 0}
              onClick={() => void update()}
            >
              {included.length === 1
                ? `Update ${included[0].name}`
                : `Update ${included.length} Cores`}
            </Button.Button>
          )}
          {((phase === "plan" && error != null) ||
            (phase === "end" && progress.some(({ stage }) => stage !== "done"))) && (
            <Button.Button variant="filled" onClick={checkAgain}>
              Check again
            </Button.Button>
          )}
        </Nav.Bar.End>
      </Modal.Footer>
    </Modal.Frame>
  );
};

/**
 * Opens the update of this Core and every Core behind it to one release. It shows what
 * the update interrupts and which Cores cannot update from here, and then updates them
 * one at a time, this Core last.
 */
export const useUpdateModal = Modals.create<UpdateModalParams>(Update);
