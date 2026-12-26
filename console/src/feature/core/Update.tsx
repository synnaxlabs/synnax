// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  DisconnectedError,
  installation,
  type Synnax as Client,
} from "@synnaxlabs/client";
import { lost } from "@synnaxlabs/freighter";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Progress } from "@synnaxlabs/lyra/progress";
import { Status } from "@synnaxlabs/lyra/status";
import { Telem } from "@synnaxlabs/lyra/telem";
import { Text } from "@synnaxlabs/lyra/text";
import { Synnax } from "@synnaxlabs/pluto";
import { errors, strings } from "@synnaxlabs/x";
import { type ReactElement, type ReactNode, useState } from "react";

import { useConnected } from "@/feature/core/poll";
import { useConfirmUpdate } from "@/feature/core/useConfirmUpdate";
import { CSS } from "@/platform/css";
import { Settings } from "@/platform/settings";
import { Version } from "@/platform/version";

const UPGRADE_URL = "https://docs.synnaxlabs.com/reference/enterprise/upgrade";

const NO_SERVICE = "no_service" satisfies installation.UpdateBlock;

// Each text also fits a person at the computer of the Core, where a plain connection is
// normal but does not count.
const BLOCKS: Record<installation.UpdateBlock, string> = {
  no_service:
    "The Console can update only a Core that runs as a service on Windows or macOS. Follow the upgrade guide to update this one.",
  setting_off:
    "Updates from the Console are off. On the computer of the Core, open the Synnax Core tool. Update there, or turn on Allow updates from the Console.",
  not_encrypted:
    "The connection of this Console is not encrypted. Connect with TLS, or update in the Synnax Core tool on the computer of the Core.",
};

const describeUndone = (hasTool: boolean): string =>
  `The Core went back from this version, and does not install it again until an administrator of its computer allows it. Fix the cause, then ${
    hasTool
      ? "allow the version again in the Synnax Core tool"
      : "run `synnax update retry`"
  } on the computer of the Core.`;

/** @returns the update with its versions as the Console shows them. */
const withFormat = (update: installation.Update): installation.Update => ({
  ...update,
  from: Version.format(update.from),
  to: update.to == null ? undefined : Version.format(update.to),
});

interface NoteProps {
  children: ReactNode;
}

const Note = ({ children }: NoteProps): ReactElement => (
  <Text.Text level="small" color={9}>
    {children}
  </Text.Text>
);

const UpgradeGuide = (): ReactElement => (
  <Button.Button variant="outlined" href={UPGRADE_URL} target="_blank">
    <Icon.OpenExternal />
    Upgrade guide
  </Button.Button>
);

interface BlocksProps {
  blocks: installation.UpdateBlock[];
}

/** Says each reason why the Console cannot update the Core, and what to do. */
const Blocks = ({ blocks }: BlocksProps): ReactElement => (
  <Flex.Box y gap="small">
    {blocks.map((block) => (
      <Note key={block}>{BLOCKS[block]}</Note>
    ))}
  </Flex.Box>
);

interface GoingOnProps {
  update: installation.Update;
}

const describeGoingOn = ({
  undo,
  to,
  whenIdle,
  phase,
  step,
}: installation.Update): string => {
  if (undo) return to == null ? "Going back" : `Going back to ${to}`;
  if (to == null) return "Updating the Core";
  // An update that waited has its download, also when the last read still says so.
  const downloads = whenIdle && phase === "running" && step === "download";
  return downloads ? `Getting ${to}` : `Updating to ${to}`;
};

const GoingOn = ({ update }: GoingOnProps): ReactElement => {
  const connected = useConnected();
  const { value, label } = installation.measureUpdate(update);
  return (
    <Settings.Entry
      label={describeGoingOn(update)}
      description={
        connected
          ? label
          : "The Core stops while it updates, and this page connects again by itself. If that takes more than a few minutes, open the Synnax Core tool on the computer of the Core."
      }
    >
      <Progress.Progress
        // The Console cannot read the step from a Core that is stopped.
        value={connected ? value : undefined}
        aria-label={describeGoingOn(update)}
        className={CSS.BE("core-service", "progress")}
      />
    </Settings.Entry>
  );
};

interface FailedProps {
  update: installation.Update;
}

const Failed = ({ update }: FailedProps): ReactElement => (
  <Settings.Entry
    label={
      <Text.Text status="error">{installation.describeUpdateFailure(update)}</Text.Text>
    }
    description={
      <Status.Description level="small" color={9}>
        {strings.completeSentence(update.error ?? "")}
      </Status.Description>
    }
  >
    <Telem.Text.TimeStamp color={9}>{update.updated}</Telem.Text.TimeStamp>
  </Settings.Entry>
);

interface WaitingProps {
  info: installation.Info;
  update: installation.Update;
  disabled: boolean;
  onUpdate: () => void;
  onCancel: () => void;
}

const Waiting = ({
  info: { state, updateBlocks },
  update,
  disabled,
  onUpdate,
  onCancel,
}: WaitingProps): ReactElement => (
  <Settings.Entry
    label={`${update.to} installs when nothing records`}
    description={
      <Flex.Box y gap="small">
        <Note>{installation.describeWait(state.activities)}.</Note>
        {updateBlocks.length > 0 && <Blocks blocks={updateBlocks} />}
      </Flex.Box>
    }
  >
    {updateBlocks.length === 0 && (
      <Flex.Box x gap="small">
        <Button.Button variant="outlined" disabled={disabled} onClick={onCancel}>
          Cancel
        </Button.Button>
        <Button.Button variant="outlined" disabled={disabled} onClick={onUpdate}>
          <Icon.Download />
          Update now
        </Button.Button>
      </Flex.Box>
    )}
  </Settings.Entry>
);

interface NoCheckProps {
  blocks: installation.UpdateBlock[];
  onCheck: () => void;
}

/** Says that the Console cannot tell whether a newer version exists. */
const NoCheck = ({ blocks, onCheck }: NoCheckProps): ReactElement => {
  const guide = blocks.includes(NO_SERVICE);
  return (
    <Settings.Entry
      label="Can't check for a new version"
      description={`This Console can't reach docs.synnaxlabs.com. ${
        guide
          ? "Without internet access, follow the upgrade guide."
          : "Without internet access, open the Synnax Core tool on the computer of the Core, and select Update from a file."
      }`}
    >
      <Flex.Box x gap="small">
        {guide && <UpgradeGuide />}
        <Button.Button variant="outlined" onClick={onCheck}>
          <Icon.Refresh />
          Check again
        </Button.Button>
      </Flex.Box>
    </Settings.Entry>
  );
};

interface AvailableProps {
  version: string;
  /** Whether the Core undid an update to the version, so it refuses the version. */
  undone: boolean;
  blocks: installation.UpdateBlock[];
  disabled: boolean;
  onUpdate: () => void;
}

const Available = ({
  version,
  undone,
  blocks,
  disabled,
  onUpdate,
}: AvailableProps): ReactElement => {
  let description: ReactNode = "Recording stops while the Core updates.";
  // The other ways to update that a block names refuse the version too.
  if (undone)
    description = (
      <Status.Description level="small" color={9}>
        {describeUndone(!blocks.includes(NO_SERVICE))}
      </Status.Description>
    );
  else if (blocks.length > 0) description = <Blocks blocks={blocks} />;
  return (
    <Settings.Entry
      label={`Version ${Version.format(version)} available`}
      description={description}
    >
      {!undone && blocks.length === 0 && (
        <Button.Button variant="filled" disabled={disabled} onClick={onUpdate}>
          <Icon.Download />
          Update the Core
        </Button.Button>
      )}
      {blocks.includes(NO_SERVICE) && <UpgradeGuide />}
    </Settings.Entry>
  );
};

const resumeUpdate = async (client: Client): Promise<void> => {
  try {
    await client.installation.resumeUpdate();
  } catch (error) {
    const failure = errors.fromUnknown(error);
    // This update stops the Core at once, so the answer can be lost.
    if (!lost(failure)) throw failure;
  }
};

export interface UpdateProps {
  info: installation.Info;
  /** Reads the info again. */
  refresh: () => void;
}

/**
 * The update of the Core: whether there is a newer version, and why the Console cannot
 * install it, the update that waits or goes on, and how it ended. Shows nothing for a
 * Core that has the newest version.
 */
export const Update = ({ info, refresh }: UpdateProps): ReactElement | null => {
  const { state, updateBlocks } = info;
  const update = info.update == null ? undefined : withFormat(info.update);
  const client = Synnax.use();
  const connected = useConnected();
  const confirm = useConfirmUpdate();
  const handleError = Status.useErrorHandler();
  const newer = Version.useNewerCore(state.version);
  const [pending, setPending] = useState(false);
  // When the update that waited was last written, once a person installs it now.
  const [resumed, setResumed] = useState<bigint | null>(null);
  // The version of an update that this page saw going on.
  const [installing, setInstalling] = useState<string | null>(null);

  const change = async (request: (client: Client) => Promise<void>): Promise<void> => {
    if (client == null) throw new DisconnectedError();
    setPending(true);
    let failure: Error | null = null;
    try {
      await request(client);
    } catch (error) {
      failure = errors.fromUnknown(error);
    }
    setPending(false);
    refresh();
    if (failure != null) throw failure;
  };

  const handleUpdate = (to: string, waiting?: installation.Update): void =>
    handleError(async () => {
      if (client == null) throw new DisconnectedError();
      // The recordings can be other ones than those of the last read.
      const now = await client.installation.retrieve();
      const { activities, diskFull } = now?.state ?? state;
      const when = await confirm({
        activities,
        diskFull,
        from: state.version,
        to,
        waiting: waiting != null,
      });
      if (when == null) return;
      if (waiting == null) {
        await change((c) => c.installation.update(to, { whenIdle: when === "idle" }));
        return;
      }
      await change(resumeUpdate);
      setResumed(waiting.updated.valueOf());
    }, "Failed to update the Core");

  const handleCancel = (): void =>
    handleError(
      async () => await change((c) => c.installation.cancelUpdate()),
      "Failed to cancel the update",
    );

  const goingOn =
    update?.phase === "running" ||
    (!connected && update != null && update.updated.valueOf() === resumed);
  if (update != null && goingOn) {
    const to = info.update?.to ?? null;
    if (!update.undo && installing !== to) setInstalling(to);
    return <GoingOn update={update} />;
  }
  const disabled = !connected || pending;
  if (update?.phase === "waiting") {
    const to = info.update?.to ?? "";
    return (
      <Waiting
        info={info}
        update={update}
        disabled={disabled}
        onUpdate={() => handleUpdate(to, update)}
        onCancel={handleCancel}
      />
    );
  }
  const { version } = newer;
  return (
    <>
      {update?.phase === "failed" && <Failed update={update} />}
      {update == null && installing === state.version && (
        <Settings.Entry
          label={
            <Text.Text status="success">
              Updated to {Version.format(state.version)}
            </Text.Text>
          }
        />
      )}
      {newer.failed && <NoCheck blocks={updateBlocks} onCheck={newer.check} />}
      {version != null && (
        <Available
          version={version}
          undone={version === info.undoneVersion}
          blocks={updateBlocks}
          disabled={disabled}
          onUpdate={() => handleUpdate(version)}
        />
      )}
    </>
  );
};
