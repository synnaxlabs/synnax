// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/task/Form.css";

import {
  DisconnectedError,
  type project,
  type rack,
  status,
  type Synnax,
  task,
} from "@synnaxlabs/client";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form as PForm } from "@synnaxlabs/lyra/form";
import { Input } from "@synnaxlabs/lyra/input";
import { Status } from "@synnaxlabs/lyra/status";
import { Access, Synnax as PSynnax, Task as PTask } from "@synnaxlabs/pluto";
import { caseconv, deep, narrow, primitive } from "@synnaxlabs/x";
import { createContext, type FC, useContext, useEffect, useRef, useState } from "react";
import type { z } from "zod";

import { Analytics } from "@/platform/analytics";
import { CSS } from "@/platform/css";
import { Errors } from "@/platform/errors";
import { Panel } from "@/platform/panel";
import { Section } from "@/platform/section";
import { Controls } from "@/platform/task/controls";
import { Rack } from "@/platform/task/Rack";
import { bindRawChannels, type ReadInput } from "@/platform/task/rawReadings";
import { ConfigFieldError, fieldErrorsZ, formPath } from "@/platform/task/types";
import { useStatus } from "@/platform/task/useStatus";
import { UtilityButtons } from "@/platform/task/UtilityButtons";
import { Session } from "@/session";

export interface OnConfigure<Config extends z.ZodType = z.ZodType> {
  /**
   * @param openProject - The open project, in which a channel path is read.
   */
  (
    client: Synnax,
    config: z.infer<Config>,
    name: string,
    key: task.Key,
    openProject?: project.Key,
  ): Promise<[z.infer<Config>, rack.Key]>;
}

/** Sends the edits that a form holds. Resolves false when an edit stays unsent. */
type Flush = () => Promise<boolean>;

const FlushesContext = createContext<Set<Flush> | null>(null);
FlushesContext.displayName = "Task.FlushesContext";

/**
 * Sends the edits of a form nested in a task form before each save and deploy of the
 * task, so the Core holds what the task names. An edit that stays unsent stops the
 * deploy.
 */
export const useFlushFirst = (flush: Flush): void => {
  const flushes = useContext(FlushesContext);
  if (flushes == null)
    throw new Error("useFlushFirst must be called inside a task form");
  useEffect(() => {
    flushes.add(flush);
    return () => {
      flushes.delete(flush);
    };
  }, [flushes, flush]);
};

export interface getInitialValuesParams {
  client: Synnax;
  deviceKey?: string;
  /** The devices the task starts on, deviceKey included. */
  deviceKeys: string[];
  config?: unknown;
}

export interface GetInitialValues<S extends task.Schemas = task.Schemas> {
  (
    params: getInitialValuesParams,
  ): PTask.InitialValues<S> | Promise<PTask.InitialValues<S>>;
}

export interface FormTabProps {
  taskKey: task.Key;
}

export interface Forms extends Record<string, Panel.LazyComponent<FormTabProps>> {}

// Puts each class instance of original, such as a DataType, back in copy, where
// structuredClone made it a plain object.
const keepInstances = (original: unknown, copy: unknown): void => {
  const keep = (v: unknown, set: (v: unknown) => void, next: unknown): void => {
    if (narrow.isObject(v) && !narrow.isPlainObject(v)) set(v);
    else keepInstances(v, next);
  };
  if (Array.isArray(original) && Array.isArray(copy))
    original.forEach((v, i) => keep(v, (c) => (copy[i] = c), copy[i]));
  else if (narrow.isPlainObject(original) && narrow.isPlainObject(copy))
    Object.entries(original).forEach(([k, v]) => {
      if (k === "__proto__" || k === "constructor" || k === "prototype") return;
      keep(v, (c) => (copy[k] = c), copy[k]);
    });
};

const copyConfig = <T,>(config: T): T => {
  const copy = deep.copy(config);
  keepInstances(config, copy);
  return copy;
};

const STILL_RUNS = "The task still runs its last deployed config.";

const useDefaultRedeployTooltip = (): undefined => undefined;

const PARTS_FORMAT = new Intl.ListFormat("en", { type: "disjunction" });

/**
 * Returns the tooltip of Redeploy for a task that an edit to one of parts also changes,
 * such as "its device".
 */
export const redeployTooltip = (parts: string[]): string =>
  `${PARTS_FORMAT.format(["This task", ...parts])} changed since deploy. Redeploy to apply.`;

/** Returns the tooltip of Redeploy for a task that an edit to its device changes. */
export const useDeviceRedeployTooltip = (): string => redeployTooltip(["its device"]);

export interface WrapFormParams<S extends task.Schemas = task.Schemas> {
  Properties?: FC<{}>;
  Form: FC<{}>;
  type: z.infer<S["type"]>;
  onConfigure: OnConfigure<S["config"]>;
  /**
   * Returns the inputs of a config, which a deploy gives channels for their raw
   * readings after onConfigure. Undefined for a task whose inputs cannot save them.
   */
  inputs?: (config: z.infer<S["config"]>) => ReadInput[];
  schemas: S;
  /**
   * Checks the config from the first deploy on, as a check the form runs on every edit.
   * A deploy starts only when no field shows an error, so a warning never blocks one.
   * Keep the shape schemas lax: a field whose value fails its shape schema stays
   * unsent.
   */
  deployConfigZ: z.ZodType;
  showHeader?: boolean;
  showControls?: boolean;
  /**
   * Returns the tooltip of Redeploy, such as one that names the records the task uses.
   * Runs under the form. Undefined keeps the default text.
   */
  useRedeployTooltip?: () => string | undefined;
}

const Header = () => (
  <div className={CSS.BE("task-configure", "header")}>
    <PForm.Field
      path={formPath.name}
      showLabel={false}
      padHelpText={false}
      className={CSS.BE("task-configure", "name")}
    >
      {(p) => (
        <Input.Text
          variant="text"
          level="h2"
          onlyChangeOnBlur
          aria-label="Name"
          {...p}
        />
      )}
    </PForm.Field>
    <div className={CSS.BE("task-configure", "rack")}>
      <Rack />
    </div>
    <div className={CSS.BE("task-configure", "actions")}>
      <UtilityButtons />
    </div>
  </div>
);

interface FieldErrors {
  /** Clears the errors that the form shows. */
  clear: () => void;
  /** Shows the message on the field at a camelCase path under the config. */
  show: (path: string, message: string) => void;
}

/**
 * Shows each field error of the task status on its config field. Each new status
 * replaces the errors of the last one, and leaves a status that replaced one alone. The
 * Driver names a field by its snake_case config path, with list indexes.
 */
const useFieldErrors = <Z extends z.ZodType>(
  form: PForm.ContextValue<Z>,
  configZ: z.ZodType,
): FieldErrors => {
  const status = useStatus(form);
  const shown = useRef<{ target: deep.Target<unknown>; message: string }[]>([]);
  const show = (path: string, message: string) => {
    const raw = [String(formPath.config), path].join(deep.SEPARATOR);
    const target = deep.target(deep.resolvePath(raw, form.value()));
    form.setStatus(target, { variant: "error", message });
    shown.current.push({ target, message });
  };
  const clear = () => {
    shown.current.forEach(({ target, message }) => {
      const state = form.get(target, { optional: true });
      if (state == null || state.status.message === message) form.clearStatus(target);
    });
    shown.current = [];
  };
  useEffect(() => {
    clear();
    const data = status?.details.data;
    if (!narrow.isObject(data) || !("errors" in data)) return;
    fieldErrorsZ.parse(data).errors.forEach(({ path, message }) => {
      const converted = caseconv.snakeToCamelPath(path.split(deep.SEPARATOR), {
        schema: configZ,
      });
      show(converted.path.join(deep.SEPARATOR), message);
    });
  }, [status, form, configZ, clear, show]);
  return { clear, show };
};

export const wrapForm = <S extends task.Schemas = task.Schemas>({
  Properties,
  Form,
  schemas,
  type,
  deployConfigZ,
  onConfigure,
  inputs,
  showHeader = true,
  showControls = true,
  useRedeployTooltip = useDefaultRedeployTooltip,
}: WrapFormParams<S>): FC<FormTabProps> => {
  const useForm = PTask.createForm({ schemas });
  const TaskControls = (props: Omit<Controls.ControlsProps, "redeployTooltip">) => {
    const redeployTooltip = useRedeployTooltip();
    return <Controls.Controls {...props} redeployTooltip={redeployTooltip} />;
  };
  const Wrapped: FC<FormTabProps> = ({ taskKey }) => {
    const client = PSynnax.use();
    const openProject = Session.Project.useSelectOptionalSelected();
    const handleError = Status.useErrorHandler();
    const isShown = Panel.useGetIsShown();
    const { capture } = Analytics.use();
    const [nested] = useState(() => new Set<Flush>());
    const { form, flush } = useForm({
      query: { key: taskKey },
      beforeSend: async () => await Promise.all([...nested].map((f) => f())),
    });
    const fieldErrors = useFieldErrors<PTask.FormSchema<S>>(form, schemas.config);

    // The form saves on every edit, so a subject who cannot write the task gets it
    // read-only rather than fields that revert once the save is refused.
    const canEdit = Access.useUpdateGranted(task.resourceID(taskKey));

    const deployChecked = useRef(false);
    const [configuring, setConfiguring] = useState(false);
    const [failure, setFailure] = useState<Controls.DeployFailure>();
    // A Stop while a start configures cancels the start.
    const startCancelled = useRef(false);

    // The footer shows a failed deploy, so it toasts only where no one sees the footer.
    const toastUnlessShown = async (exc: unknown, heading: Status.Heading) => {
      try {
        if (await isShown(task.resourceID(taskKey))) return;
      } catch (check) {
        // The check only filters noise, so a failure whose check fails still toasts.
        console.error(`failed to check if task ${taskKey} shows`, check);
      }
      handleError(exc, heading);
    };

    const handleDeploy = async () => {
      startCancelled.current = false;
      setFailure(undefined);
      setConfiguring(true);
      try {
        await deploy();
      } catch (e) {
        const { name, status: current, configHash } = form.value();
        const running = current?.details.running === true;
        const heading = {
          name,
          message: running ? "Failed to deploy changes" : "Failed to start task",
        };
        if (e instanceof ConfigFieldError) fieldErrors.show(e.path, e.message);
        const failed = status.fromException(e, heading);
        if (running) failed.description = `${STILL_RUNS} ${failed.description}`;
        void toastUnlessShown(e, heading);
        setFailure({ status: failed, taskStatusTime: current?.time, configHash });
      }
      setConfiguring(false);
    };

    const deploy = async () => {
      if (client == null) throw new DisconnectedError();
      // A start replaces the field errors of the last one.
      fieldErrors.clear();
      if (canEdit) {
        const flushed = await Promise.all([flush(), ...[...nested].map((f) => f())]);
        if (!flushed.every(Boolean)) return;
        if (!deployChecked.current) {
          form.addCheck(formPath.config, deployConfigZ);
          deployChecked.current = true;
        }
        await form.validateAsync();
        // A check adds error statuses without failing validateAsync.
        if (form.getStatuses().some(({ variant }) => variant === "error")) {
          PForm.focusFirstError(form);
          return;
        }
        const { config, name, rack } = form.value();
        // The form's values are the cached task, and onConfigure changes its config.
        const [newConfig, newRack] = await onConfigure(
          client,
          copyConfig(config),
          name,
          taskKey,
          openProject,
        );
        if (inputs != null)
          await bindRawChannels(client, taskKey, inputs(config), inputs(newConfig));
        // Another client can edit the task while onConfigure runs, so only the
        // values onConfigure changed are written.
        form.batch(() => {
          PForm.setChanged(form, formPath.config, config, newConfig);
          if (primitive.isNonZero(newRack))
            PForm.setChanged(form, formPath.rack, rack, newRack);
        });
        if (!(await flush())) return;
        await client.tasks.settled(taskKey);
      }
      if (startCancelled.current) return;
      // A pinned start runs only the config this form shows. The Driver refuses it
      // when another client changed the config since.
      await client.tasks.executeCommand({
        task: taskKey,
        type: "start",
        configHash: form.value().configHash,
        pinned: true,
      });
      capture("task_started", { type });
    };

    const handleStop = () => {
      startCancelled.current = true;
      handleError(async () => {
        if (client == null) throw new DisconnectedError();
        await client.tasks.executeCommand({ task: taskKey, type: "stop" });
      }, "Failed to stop task");
    };

    return (
      <Flex.Box
        y
        className={CSS.cls(CSS.B("task-configure"), CSS.BM("task-configure", type))}
        grow
        empty
      >
        <Flex.Box grow>
          <PForm.Form<PTask.FormSchema<S>>
            {...form}
            mode={canEdit ? "normal" : "preview"}
          >
            {showHeader && <Header />}
            {Properties != null && (
              <Flex.Box className={CSS.B("task-properties")} x wrap>
                <Properties />
              </Flex.Box>
            )}
            <Section.Section
              x
              className={CSS.B("task-channel-form-container")}
              grow
              empty
            >
              <Errors.SuspenseBoundary>
                <FlushesContext value={nested}>
                  <Form />
                </FlushesContext>
              </Errors.SuspenseBoundary>
            </Section.Section>
            {showControls && (
              <TaskControls
                configuring={configuring}
                failure={failure}
                onDeploy={() => void handleDeploy()}
                onStop={handleStop}
              />
            )}
          </PForm.Form>
        </Flex.Box>
      </Flex.Box>
    );
  };
  Wrapped.displayName = `Form(${Form.displayName ?? Form.name})`;
  return Wrapped;
};
