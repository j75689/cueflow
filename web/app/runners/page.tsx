"use client";

import { type ReactNode, useRef, useState } from "react";
import { useDialog } from "@/components/dialog";
import { TagInput } from "@/components/inputs";
import { useServerEvent, useToast } from "@/components/providers";
import {
  Button,
  Card,
  CardHeader,
  EmptyState,
  ErrorBox,
  Field,
  Icon,
  Input,
  Loading,
  Modal,
  PageHeader,
  Pill,
  Toggle,
  cx,
} from "@/components/ui";
import { api } from "@/lib/api";
import { fmtRelative, fmtTime } from "@/lib/format";
import { useAsync, useDebouncedCallback } from "@/lib/hooks";
import type { Runner, RunnerRegistration } from "@/lib/types";

export default function RunnersPage() {
  const toast = useToast();
  const dialog = useDialog();
  const runners = useAsync(() => api.listRunners(), []);
  const refresh = useDebouncedCallback(() => void runners.reload(), 300);
  useServerEvent("runner.updated", refresh);
  useServerEvent("task.updated", refresh);
  const [adding, setAdding] = useState(false);

  const patch = async (r: Runner, body: Parameters<typeof api.updateRunner>[1]) => {
    try {
      const u = await api.updateRunner(r.id, body);
      runners.setData((runners.data ?? []).map((x) => (x.id === r.id ? { ...x, ...u } : x)));
    } catch (e) {
      toast.error(e);
    }
  };

  const requestUpdate = async (r: Runner) => {
    try {
      const u = await api.requestRunnerUpdate(r.id);
      runners.setData((runners.data ?? []).map((x) => (x.id === r.id ? { ...x, ...u } : x)));
    } catch (e) {
      toast.error(e);
    }
  };

  const revoke = async (r: Runner) => {
    const ok = await dialog.confirm({
      title: `Revoke ${r.name}?`,
      message: "Its token stops working at once and any job it is running is canceled.",
      confirmLabel: "Revoke",
      tone: "danger",
    });
    if (!ok) return;
    try {
      await api.deleteRunner(r.id);
      void runners.reload();
    } catch (e) {
      toast.error(e);
    }
  };

  return (
    <div>
      <PageHeader
        title="Runners"
        subtitle="Your own machines that work agents' tasks. A runner connects out to CueFlow, runs the agent CLI locally with its own credentials, and reports back."
        actions={
          <Button variant="primary" onClick={() => setAdding(true)}>
            <Icon name="plus" /> Add runner
          </Button>
        }
      />
      {runners.error && <ErrorBox onRetry={runners.reload}>{runners.error}</ErrorBox>}
      {runners.loading && !runners.data && <Loading />}
      {runners.data && (
        <Card>
          <CardHeader
            title="Registered runners"
            subtitle="Point an agent at them with a Runner pool connector; its labels decide which runners may take the work."
          />
          {runners.data.length === 0 ? (
            <EmptyState
              title="No runners yet"
              hint="Add one, then run the command it shows on the machine that should do the work."
            />
          ) : (
            // Below 50.25rem (the fixed columns plus about 108px of labels; md to ~1090px with the sidebar) the list scrolls here, not the page.
            <div className="overflow-x-auto">
              <div
                className={cx(
                  grid,
                  "hidden border-b border-line py-2 text-[11px] font-medium tracking-wider text-fg-4 uppercase md:grid md:min-w-[50.25rem]",
                )}
              >
                <span>Runner</span>
                <span>Labels</span>
                <span>Priority</span>
                <span>Load</span>
                <span className="text-right">Active</span>
              </div>
              <ul className="divide-y divide-line md:min-w-[50.25rem]">
                {runners.data.map((r) => (
                  <li
                    key={r.id}
                    className={cx(grid, "group flex flex-col items-stretch gap-3 py-3.5 hover:bg-subtle/40 md:grid")}
                  >
                    <div className="min-w-0">
                      <div className="flex items-center gap-2.5">
                        <span
                          className={cx(
                            "h-2 w-2 shrink-0 rounded-full",
                            r.online ? "bg-emerald-500 ring-3 ring-emerald-500/15" : "bg-zinc-400 dark:bg-zinc-600",
                          )}
                          title={r.online ? "Online" : "Offline"}
                        />
                        <span className="truncate text-sm font-medium text-fg">{r.name}</span>
                        {!r.online && <Pill className="bg-subtle text-fg-3">Offline</Pill>}
                        {r.outdated && (
                          <span title={`Expected v${r.expected_version}`}>
                            <Pill className="bg-amber-50 text-amber-700 dark:bg-amber-950/40 dark:text-amber-400">
                              Outdated
                            </Pill>
                          </span>
                        )}
                      </div>
                      {/* Wraps between its parts rather than running into the Labels column; a part too long for a line is cut. */}
                      <div className="mt-0.5 ml-[18px] flex flex-wrap text-xs text-fg-4 tabular-nums">
                        <span className="max-w-full truncate">{r.platform || "unknown platform"}</span>
                        {r.version_status === "unknown" ? (
                          <span className="max-w-full truncate" title={r.version || undefined}>
                            <Sep />
                            unknown version
                          </span>
                        ) : (
                          <span className="max-w-full truncate" title={`v${r.version}`}>
                            <Sep />v{r.version}
                          </span>
                        )}
                        <span className="max-w-full truncate" title={fmtTime(r.last_seen_at)}>
                          <Sep />
                          {r.last_seen_at ? `seen ${fmtRelative(r.last_seen_at)}` : "never seen"}
                        </span>
                      </div>
                      <UpdateStatus runner={r} onUpdate={() => void requestUpdate(r)} />
                    </div>
                    <TagInput
                      variant="inline"
                      value={r.labels}
                      onChange={(labels) => void patch(r, { labels })}
                      placeholder="Add label"
                    />
                    <PriorityInput
                      key={`${r.id}:${r.priority}`}
                      runner={r}
                      onSave={(priority) => void patch(r, { priority })}
                    />
                    <div className="flex items-center gap-4 md:contents">
                      <div className="min-w-0 flex-1 text-xs text-fg-3 tabular-nums">
                        <span className="font-medium text-fg">{r.running_jobs}</span> / {r.max_concurrency} running
                        <div className="mt-1.5 h-1 overflow-hidden rounded-full bg-muted">
                          <div
                            className="h-full rounded-full bg-accent-solid"
                            style={{ width: `${Math.min(100, (100 * r.running_jobs) / Math.max(r.max_concurrency, 1))}%` }}
                          />
                        </div>
                      </div>
                      <div className="flex items-center justify-end gap-3">
                        <Toggle checked={r.is_active} onChange={(on) => void patch(r, { is_active: on })} />
                        <button
                          type="button"
                          onClick={() => void revoke(r)}
                          className="h-7 rounded-md border border-transparent px-2.5 pointer-coarse:h-10 text-xs font-medium text-fg-3 transition-colors hover:border-red-500/25 hover:bg-red-500/10 hover:text-red-600 focus-visible:border-red-500/25 focus-visible:bg-red-500/10 focus-visible:text-red-600 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-indigo-500 dark:hover:text-red-300 dark:focus-visible:text-red-300"
                        >
                          Revoke
                        </button>
                      </div>
                    </div>
                  </li>
                ))}
              </ul>
            </div>
          )}
        </Card>
      )}
      <AddRunner open={adding} onClose={() => setAdding(false)} />
    </div>
  );
}

// grid lays out the list's header and rows as Runner | Labels | Priority | Load | Active from md up.
const grid = "px-4 md:grid-cols-[minmax(15rem,1fr)_minmax(0,1.6fr)_5rem_7.5rem_9.5rem] md:items-center md:gap-6";

// Runner priorities, as the server checks them (store.MinRunnerPriority..MaxRunnerPriority).
const MIN_PRIORITY = -100;
const MAX_PRIORITY = 100;

const validPriority = (n: number) => Number.isInteger(n) && n >= MIN_PRIORITY && n <= MAX_PRIORITY;

// PriorityInput saves a runner's priority on blur or Enter, and reverts a value that is invalid or unchanged.
function PriorityInput({ runner, onSave }: { runner: Runner; onSave: (n: number) => void }) {
  const [value, setValue] = useState(runner.priority.toString());
  const save = (input: HTMLInputElement) => {
    const n = Number(value.trim());
    if (input.validity.badInput || value.trim() === "" || !validPriority(n) || n === runner.priority) {
      setValue(runner.priority.toString());
      return;
    }
    onSave(n);
  };
  return (
    <Input
      type="number"
      min={MIN_PRIORITY}
      max={MAX_PRIORITY}
      step={1}
      className="w-20"
      value={value}
      onChange={(e) => setValue(e.target.value)}
      onBlur={(e) => save(e.currentTarget)}
      onKeyDown={(e) => {
        if (e.key === "Enter") e.currentTarget.blur();
      }}
      title="A higher priority is offered a matching job first"
      aria-label={`Priority of ${runner.name}`}
    />
  );
}

// unclaimed reports whether an update request has waited longer than a few claims for the runner to take it:
// runners from before self-update never do, and a runner with every slot busy does not claim.
const unclaimed = (r: Runner) =>
  r.update_state === "pending" && !!r.update_state_at && Date.now() - Date.parse(r.update_state_at) > 2 * 60_000;

// updating reports whether the runner is working on an update request.
const updating = (r: Runner) =>
  ["pending", "downloading", "draining", "restarting"].includes(r.update_state) && !unclaimed(r);

const updateSteps: Partial<Record<Runner["update_state"], string>> = {
  pending: "requested",
  downloading: "downloading and verifying",
  draining: "finishing running jobs",
  restarting: "restarting",
};

// UpdateStatus says where the runner's latest update request stands, with Update now for an outdated runner that
// is online and not updating already.
function UpdateStatus({ runner: r, onUpdate }: { runner: Runner; onUpdate: () => void }) {
  const v = `v${r.update_target}`;
  const canUpdate = r.outdated && r.online && !updating(r);
  let text: ReactNode = null;
  let tone = "text-fg-4";
  switch (r.update_state) {
    case "":
      break;
    case "updated":
      text = `Updated to ${v}`;
      break;
    case "image_update_needed":
      text = (
        <>
          Needs the {v} image: pull <code className="font-mono">{r.update_target}-runner</code>
        </>
      );
      tone = "text-amber-700 dark:text-amber-400";
      break;
    case "refused":
    case "failed":
    case "rolled_back":
      text = `Update to ${v} ${r.update_state.replace("_", " ")}${r.update_error ? `: ${r.update_error}` : ""}`;
      tone = "text-red-600 dark:text-red-400";
      break;
    default:
      text = unclaimed(r)
        ? `Update to ${v} not picked up yet: the runner may predate self-update, or be busy with every slot`
        : `Updating to ${v}: ${updateSteps[r.update_state]}`;
  }
  if (!text && !canUpdate) return null;
  return (
    <div className="mt-1 ml-[18px] text-xs break-words">
      {text && (
        <span className={tone} title={fmtTime(r.update_state_at)}>
          {text}
        </span>
      )}
      {text && canUpdate && <Sep />}
      {canUpdate && (
        <button
          type="button"
          onClick={onUpdate}
          title={`Ask the runner to update itself to v${r.expected_version}`}
          className="font-medium text-accent hover:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-indigo-500"
        >
          Update now
        </button>
      )}
    </div>
  );
}

function Sep() {
  return <span className="mx-1.5 text-line-strong">·</span>;
}

function AddRunner({ open, onClose }: { open: boolean; onClose: () => void }) {
  const toast = useToast();
  const [labels, setLabels] = useState<string[]>(["claude-code"]);
  const [priority, setPriority] = useState("0");
  const priorityRef = useRef<HTMLInputElement>(null);
  const [busy, setBusy] = useState(false);
  const [reg, setReg] = useState<RunnerRegistration | null>(null);

  const close = () => {
    setReg(null);
    setPriority("0");
    onClose();
  };
  const create = async () => {
    // A partly typed number ("-", "1e") reads as "", so badInput tells it apart from an empty field (0).
    const n = Number(priority.trim() || "0");
    if (priorityRef.current?.validity.badInput || !validPriority(n)) {
      toast.error(`Priority must be a whole number from ${MIN_PRIORITY} to ${MAX_PRIORITY}`);
      return;
    }
    setBusy(true);
    try {
      setReg(await api.createRunnerRegistration({ labels, priority: n }));
    } catch (e) {
      toast.error(e);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Modal
      open={open}
      onClose={close}
      title="Add a runner"
      footer={
        reg ? (
          <Button variant="primary" onClick={close}>
            Done
          </Button>
        ) : (
          <>
            <Button variant="ghost" onClick={close}>
              Cancel
            </Button>
            <Button variant="primary" loading={busy} onClick={() => void create()}>
              Create registration
            </Button>
          </>
        )
      }
    >
      {!reg ? (
        <div className="space-y-3">
          <Field
            label="Labels"
            help="A Runner pool connector asks for labels; a runner needs all of them, or one of them when the pool matches any."
          >
            <TagInput value={labels} onChange={setLabels} placeholder="Add label" />
          </Field>
          <Field
            label="Priority"
            help="Optional. Among runners that match a job, a higher priority is offered it first; a lower one takes it when the higher ones are busy, offline or inactive. Default 0."
          >
            <Input
              type="number"
              min={MIN_PRIORITY}
              max={MAX_PRIORITY}
              step={1}
              className="w-28"
              ref={priorityRef}
              value={priority}
              onChange={(e) => setPriority(e.target.value)}
            />
          </Field>
        </div>
      ) : (
        <div className="space-y-3 text-sm">
          <p>
            Run this on the machine that should do the work (it needs the <code>cueflow</code> binary and the agent
            CLI, e.g. Claude Code). The token works once and expires {fmtRelative(reg.expires_at)}.
          </p>
          <pre className="overflow-x-auto rounded-md bg-subtle p-3 text-xs break-all whitespace-pre-wrap">
            {reg.command}
          </pre>
          <p>Then start it with:</p>
          <pre className="rounded-md bg-subtle p-3 text-xs">cueflow runner run</pre>
          <Button
            size="sm"
            onClick={() => {
              void navigator.clipboard?.writeText(reg.command);
              toast.success("Copied");
            }}
          >
            Copy command
          </Button>
        </div>
      )}
    </Modal>
  );
}
