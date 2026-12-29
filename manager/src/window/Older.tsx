// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/window/Older.css";

import type { installation } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Logo } from "@synnaxlabs/lyra/logo";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Text } from "@synnaxlabs/lyra/text";
import { errors, strings, TimeStamp } from "@synnaxlabs/x";
import { type PropsWithChildren, type ReactElement, useEffect, useState } from "react";

import { Change } from "@/change";
import { Core } from "@/core";
import { CSS } from "@/css";
import { Native } from "@/native";
import { Card, Cards } from "@/window/Card";
import { Hero } from "@/window/Hero";
import { Moved } from "@/window/Move";
import { Notice, type NoticeProps } from "@/window/Notice";
import { Prompt } from "@/window/Prompt";

interface Found {
  folders: installation.OlderData[];
  /** The home folder of the person, or null when the system does not tell. */
  home: string | null;
  /** When the search ended. */
  time: TimeStamp;
  /** Why the search failed. */
  error?: string;
}

const describeError = (error: unknown): string =>
  // The native side rejects with text.
  strings.completeSentence(
    typeof error === "string" ? error : errors.fromUnknown(error).message,
  );

const search = async (bridge: Native.Bridge): Promise<Found> => {
  let home: string | null = null;
  try {
    home = await bridge.readHome();
  } catch (error) {
    console.error("failed to read the home folder", error);
  }
  try {
    const folders = await bridge.findData();
    return { folders, home, time: TimeStamp.now() };
  } catch (error) {
    console.error("failed to look for the data of an older Core", error);
    return { folders: [], home, time: TimeStamp.now(), error: describeError(error) };
  }
};

/**
 * Looks for older data now, and each time that the person comes back to the window.
 * When the first search finds nothing, the hook calls `onNone` and returns null.
 */
const useFound = (onNone?: () => void): Found | null => {
  const bridge = Native.useBridge();
  const [found, setFound] = useState<Found | null>(null);
  useEffect(() => {
    let ended = false;
    let shown = false;
    const handleFocus = (): void => {
      search(bridge)
        .then((next) => {
          // A later search that fails leaves what the person looks at.
          if (ended || (shown && next.error != null)) return;
          if (!shown && next.folders.length === 0 && onNone != null) return onNone();
          shown = true;
          setFound(next);
        })
        .catch(console.error);
    };
    handleFocus();
    window.addEventListener("focus", handleFocus);
    return () => {
      ended = true;
      window.removeEventListener("focus", handleFocus);
    };
  }, [bridge, onNone]);
  return found;
};

interface HeadProps extends PropsWithChildren {
  title: string;
}

const Head = ({ title, children }: HeadProps): ReactElement => (
  <Hero>
    <Logo.Mark className={CSS.BE("window", "mark")} />
    <Flex.Box y align="center" gap="medium">
      <Text.Text level="h5" weight={500} color={11}>
        {title}
      </Text.Text>
      {children}
    </Flex.Box>
  </Hero>
);

const Detail = (props: Status.DescriptionProps): ReactElement => (
  <Status.Description
    level="small"
    color={9}
    overflow="wrap"
    className={CSS.BE("window", "detail")}
    {...props}
  />
);

interface FolderProps extends Pick<Found, "home" | "time"> {
  data: installation.OlderData;
}

const Folder = ({ data, home, time }: FolderProps): ReactElement => (
  <Select.Item
    itemKey={data.path}
    textValue={data.path}
    y
    align="stretch"
    gap="tiny"
    className={CSS.BE("older", "folder")}
  >
    <Text.Text color={11} overflow="wrap" className={CSS.BE("older", "path")}>
      {Core.shortenPath(data.path, home)}
    </Text.Text>
    <Flex.Box x align="center" justify="between" gap="medium">
      <Text.Text level="small" color={9}>
        {Core.describeUse(data, time)}
      </Text.Text>
      {data.running && (
        <Status.Summary level="small" variant="success" message="Running now" />
      )}
    </Flex.Box>
  </Select.Item>
);

const Problem = (props: Pick<NoticeProps, "title" | "detail">): ReactElement => (
  <Notice icon={<Status.Indicator variant="error" />} status="error" {...props} />
);

interface ShortageProps {
  data: installation.OlderData;
}

/** Says that the disk has no room for a copy, and offers another one. */
const Shortage = ({ data }: ShortageProps): ReactElement | null => {
  const { chooseFolder } = Native.useBridge();
  const core = Native.useCore();
  const needed = Core.findShortage(data, core);
  if (needed == null) return null;
  const free = core.state?.disk?.free.toString("semantic");
  return (
    <Notice
      icon={<Icon.Warning />}
      status="warning"
      title="Not enough room for a copy"
      detail={`It needs ${needed.toString("semantic")}, and the disk of this Core has ${free} free.`}
    >
      <Button.Button
        size="small"
        disabled={!Core.isSettled(core)}
        onClick={chooseFolder}
      >
        Use another disk…
      </Button.Button>
    </Notice>
  );
};

export interface OlderProps {
  /** Whether the page is the start of the first setup. */
  first: boolean;
  /** Called when the person goes on without the data. */
  close: () => void;
}

/** Lets the person pick the data of an older Core that this Core goes on with. */
export const Older = ({ first, close }: OlderProps): ReactElement => {
  const { chooseData } = Native.useBridge();
  const core = Native.useCore();
  // The setup goes on when there is nothing to choose from.
  const found = useFound(first ? close : undefined);
  const [chosen, setChosen] = useState<installation.OlderData | null>(null);
  const [path, setPath] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [confirming, setConfirming] = useState(false);

  const leave = (
    <Button.Button disabled={Core.isWaiting(core)} onClick={close}>
      {first ? "Start empty" : "Cancel"}
    </Button.Button>
  );
  if (found == null)
    return (
      <div className={CSS.B("older")}>
        <Head title={Core.formatName(core.state)}>
          <Status.Summary
            variant="loading"
            message="Looking for the data of an older Core"
          />
          {!first && <div className={CSS.BE("older", "answers")}>{leave}</div>}
        </Head>
      </div>
    );

  const choose = (): void => {
    setError(null);
    chooseData()
      .then((next) => {
        if (next == null) return;
        setChosen(next);
        setPath(next.path);
      })
      .catch((err: unknown) => setError(describeError(err)));
  };

  const { home, time } = found;
  const folders = [...found.folders];
  if (chosen != null && !folders.some((folder) => folder.path === chosen.path))
    folders.push(chosen);
  const selected = folders.find((folder) => folder.path === path) ?? folders.at(0);
  // The selection stays when a later search finds another order.
  if (path == null && selected != null) setPath(selected.path);
  const failed = error != null && (
    <Problem title="Can't use the folder" detail={error} />
  );
  if (selected == null)
    return (
      <div className={CSS.B("older")}>
        <Head
          title={
            found.error == null
              ? "No data of an older Core found"
              : "Can't look for older data"
          }
        >
          <Detail>
            {`${found.error ?? "A Core up to version 0.62 names its folder `synnax-data`, unless someone chose another name."} If you know where the data is, choose its folder.`}
          </Detail>
          <Flex.Box x gap="small" className={CSS.BE("older", "answers")}>
            {leave}
            <Button.Button variant="filled" onClick={choose}>
              Choose a folder…
            </Button.Button>
          </Flex.Box>
        </Head>
        <Cards>{failed}</Cards>
      </div>
    );

  const empty = first || Core.isNew(core);
  // The person agreed to a stop only when the question names one.
  const change = {
    type: "use_data",
    path: selected.path,
    stop: selected.running,
  } as const;
  const question = Core.describeOlderQuestion(selected, core, empty);
  if (confirming && question == null) setConfirming(false);
  if (confirming && question != null) {
    const stop = (): void => setConfirming(false);
    return (
      <Prompt
        icon={<Icon.Folder />}
        activities={empty ? [] : Core.listInterrupted(core)}
        markStaysStopped={false}
        onCancel={stop}
        {...question}
      >
        <Button.Button onClick={stop} autoFocus>
          Cancel
        </Button.Button>
        <Change.Button change={change} variant="filled" status="error" onAsk={stop}>
          Use this data
        </Change.Button>
      </Prompt>
    );
  }

  const short = Core.findShortage(selected, core) != null;
  const { request } = core;
  // A move to another disk starts on this page too.
  const mine = request?.change.type === "use_data" || request?.change.type === "move";
  const refused = mine && request.error != null && (
    <Problem
      title={Core.describeFailure(request.change)}
      detail={strings.completeSentence(request.error)}
    />
  );
  return (
    <div className={CSS.B("older")}>
      <Head title="We found the data of an older Core">
        <Detail>
          {`${Core.formatName(core.state)} can use a copy of it, with its channels, recordings, and users. The older folder stays as it is.`}
        </Detail>
      </Head>
      <Cards>
        <Moved />
        <Card scrolls>
          <Select.Frame value={selected.path} onChange={setPath} allowNone={false}>
            <Select.List
              aria-label="Data of an older Core"
              animateHeight={false}
              className={CSS.BE("older", "folders")}
            >
              {folders.map((data) => (
                <Folder key={data.path} data={data} home={home} time={time} />
              ))}
            </Select.List>
          </Select.Frame>
          <Button.Button
            variant="text"
            size="small"
            textColor={9}
            className={CSS.BE("older", "choose")}
            onClick={choose}
          >
            <Icon.Folder />
            Choose another folder…
          </Button.Button>
        </Card>
        <Shortage data={selected} />
        {Core.staysLocal(selected, core) && (
          <Text.Text
            level="small"
            color={9}
            overflow="wrap"
            className={CSS.BE("older", "note")}
          >
            Afterwards only this computer can connect, until you change that in
            Settings.
          </Text.Text>
        )}
        {failed}
        {refused}
      </Cards>
      <div className={CSS.BE("older", "foot")}>
        {leave}
        {question != null ? (
          <Button.Button
            variant="filled"
            disabled={short || Core.isWaiting(core)}
            onClick={() => setConfirming(true)}
          >
            Use this data
          </Button.Button>
        ) : (
          <Change.Button change={change} variant="filled" disabled={short}>
            Use this data
          </Change.Button>
        )}
      </div>
    </div>
  );
};
