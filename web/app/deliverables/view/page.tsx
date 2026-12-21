"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { Suspense, useEffect, useMemo, useState } from "react";
import { StatusBadge } from "@/components/badges";
import { useDialog } from "@/components/dialog";
import { JsonInput } from "@/components/inputs";
import { type PostDraft, PostEditor, PostPreviews, accountMode, effectivePublisher } from "@/components/post-editor";
import { useOrgFollow } from "@/components/org";
import { AuditTimeline, RejectDialog } from "@/components/post";
import { useMeta, useServerEvent, useToast } from "@/components/providers";
import {
  Button,
  Card,
  CardHeader,
  ErrorBox,
  Field,
  Icon,
  Input,
  Loading,
  PageHeader,
  Pill,
  Select,
  Textarea,
} from "@/components/ui";
import { ApiError, api } from "@/lib/api";
import { fmtTime, shortId } from "@/lib/format";
import { useAsync } from "@/lib/hooks";
import type { Connector, ConnectorSpec, Deliverable, DeliverableKind, Platform } from "@/lib/types";

const EDITABLE = new Set(["DRAFT", "PENDING_REVIEW"]);

interface Draft {
  title: string;
  payload: Record<string, unknown>;
  action_connector_id: string | null;
}

function toDraft(d: Deliverable): Draft {
  return {
    title: d.title ?? "",
    payload: d.payload ?? {},
    action_connector_id: d.action_connector_id,
  };
}

function same(a: unknown, b: unknown): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

// A post deliverable's payload has the fields of a post; the post editor edits it as one.
export function postDraftOf(title: string, payload: Record<string, unknown>): PostDraft {
  const str = (k: string) => (typeof payload[k] === "string" ? (payload[k] as string) : "");
  const list = (k: string) => (Array.isArray(payload[k]) ? (payload[k] as string[]) : []);
  return {
    title,
    content: str("content"),
    thread_parts: list("thread_parts"),
    hashtags: list("hashtags"),
    media_urls: list("media_urls"),
    image_prompt: str("image_prompt"),
    platforms: list("platforms"),
    accounts: list("accounts"),
    topic: str("topic"),
    link_url: str("link_url"),
    scheduled_at: typeof payload.scheduled_at === "string" ? (payload.scheduled_at as string) : null,
    publisher_connector_id:
      typeof payload.publisher_connector_id === "string" ? (payload.publisher_connector_id as string) : null,
  };
}

function payloadOf(d: PostDraft, previous: Record<string, unknown>): Record<string, unknown> {
  const { title: _title, ...rest } = d;
  return { ...previous, ...rest };
}

// PayloadEditor edits a post with the post editor, a document as text and any other kind as JSON.
function PayloadEditor({
  kind,
  title,
  onTitle,
  value,
  onChange,
  readOnly,
  platforms,
  publishers,
  connectorTypes,
}: {
  kind: string;
  title: string;
  onTitle: (t: string) => void;
  value: Record<string, unknown>;
  onChange: (v: Record<string, unknown>) => void;
  readOnly: boolean;
  platforms: Platform[];
  publishers: Connector[];
  connectorTypes: ConnectorSpec[];
}) {
  if (kind === "post") {
    const draft = postDraftOf(title, value);
    return (
      <PostEditor
        draft={draft}
        onChange={(d) => {
          if (d.title !== title) onTitle(d.title);
          onChange(payloadOf(d, value));
        }}
        platforms={platforms}
        publishers={publishers}
        connectorTypes={connectorTypes}
        readOnly={readOnly}
      />
    );
  }
  if (kind === "document") {
    const content = typeof value.content === "string" ? value.content : "";
    const summary = typeof value.summary === "string" ? value.summary : "";
    return (
      <div className="space-y-3 p-4">
        <Field label="Summary" help="One or two sentences for the reviewer (optional)">
          <Input
            value={summary}
            readOnly={readOnly}
            onChange={(e) => onChange({ ...value, summary: e.target.value })}
          />
        </Field>
        <Field label="Content" help="Markdown">
          <Textarea
            value={content}
            readOnly={readOnly}
            rows={22}
            className="font-mono text-sm"
            onChange={(e) => onChange({ ...value, content: e.target.value })}
          />
        </Field>
      </div>
    );
  }
  return (
    <div className="p-4">
      <Field label="Payload" help="JSON, as the kind expects it">
        <JsonInput value={value} disabled={readOnly} onChange={(v) => onChange((v as Record<string, unknown>) ?? {})} />
      </Field>
    </div>
  );
}

function ActionPicker({
  value,
  onChange,
  actions,
  readOnly,
  preset = null,
}: {
  value: string | null;
  onChange: (v: string | null) => void;
  actions: Connector[];
  readOnly: boolean;
  /** The action the agent chose when it created the item, if any. */
  preset?: string | null;
}) {
  const active = actions.filter((c) => c.is_active);
  // A preset the agent chose stays listed even if its connector was deactivated since.
  const chosen = actions.find((c) => c.id === value && !c.is_active);
  return (
    <Field
      label="Action after approval"
      help={
        active.length === 0 && !chosen
          ? "No action connector is configured: approving marks the item done with nothing run."
          : preset && value === preset
            ? "Preset by the agent; change it before approving."
            : "Which action connector runs after approval; None runs nothing."
      }
    >
      <Select
        aria-label="Action connector"
        value={value ?? ""}
        disabled={readOnly || (active.length === 0 && !chosen)}
        onChange={(e) => onChange(e.target.value || null)}
      >
        <option value="">None (do nothing)</option>
        {active.map((c) => (
          <option key={c.id} value={c.id}>
            {c.name}
          </option>
        ))}
        {chosen && <option value={chosen.id}>{chosen.name} (inactive)</option>}
      </Select>
    </Field>
  );
}

// The loaded publishers don't include the post's publisher: it was deleted, or it isn't a publisher
// (the page only lists publishers, so it can't tell which). Approval can't publish then.
const UNKNOWN_PUBLISHER = "Not a publisher connector, or it no longer exists";

// PublishTarget shows where approving a post sends it: the post's publisher, else the first active one
// (as the server resolves it), and the accounts picked for it. `publishers` is undefined until the list
// loads, so nothing is claimed about the publisher before then.
function PublishTarget({
  draft,
  publishers,
  error,
  types,
}: {
  draft: PostDraft;
  publishers: Connector[] | undefined;
  error: string | null;
  types: ConnectorSpec[];
}) {
  const publisher = publishers && effectivePublisher(draft, publishers);
  // Why the server's approvablePost would refuse this post, in its order; null when approval publishes.
  const blocked = !publisher
    ? draft.publisher_connector_id
      ? "Choose another publisher before approving."
      : "Add an active publisher connector before approving."
    : !publisher.is_active
      ? "This publisher is disabled: enable it or choose another before approving."
      : !types.some((t) => t.type === publisher.type)
        ? "This server does not know this publisher's type: choose another before approving."
        : accountMode(publisher, types) === "required" && draft.accounts.length === 0
          ? "Pick at least one account before approving."
          : null;
  const accounts = useAsync(
    () => (publisher && draft.accounts.length ? api.connectorAccounts(publisher.id) : Promise.resolve([])),
    [publisher?.id, draft.accounts.length > 0],
  );
  const accountName = (id: string) => {
    const a = accounts.data?.find((x) => x.id === id);
    return a ? (a.tag ? `${a.name} · ${a.tag}` : a.name) : id;
  };
  return (
    <div className="space-y-3 text-sm">
      <div>
        <div className="mb-1 text-xs font-medium text-fg-3">Publisher</div>
        {!publishers ? (
          error ? (
            <span className="text-red-600 dark:text-red-400">Couldn&apos;t load the publishers: {error}</span>
          ) : (
            <span className="text-fg-3">Loading…</span>
          )
        ) : publisher ? (
          <>
            {publisher.name}
            {!publisher.is_active && <span className="text-red-600 dark:text-red-400"> (inactive)</span>}
            {!draft.publisher_connector_id && <span className="text-xs text-fg-3"> (first active publisher)</span>}
          </>
        ) : draft.publisher_connector_id ? (
          <span className="text-red-600 dark:text-red-400">{UNKNOWN_PUBLISHER}</span>
        ) : (
          <span className="text-fg-3">None</span>
        )}
      </div>
      <div>
        <div className="mb-1 text-xs font-medium text-fg-3">Accounts</div>
        {draft.accounts.length ? (
          draft.accounts.map(accountName).join(", ")
        ) : (
          <span className="text-fg-3">None chosen</span>
        )}
      </div>
      {publishers &&
        (blocked ? (
          <p className="text-xs text-red-600 dark:text-red-400">{blocked}</p>
        ) : (
          <p className="text-xs text-fg-3">Approving publishes through this publisher; no action connector is used.</p>
        ))}
    </div>
  );
}

// NewDeliverable is the page without an id: write a document and submit it.
function NewDeliverable({ kinds, actions }: { kinds: DeliverableKind[]; actions: Connector[] }) {
  const router = useRouter();
  const toast = useToast();
  const { meta } = useMeta();
  const publishers = useAsync(() => api.listConnectors("publisher"), []);
  const [kind, setKind] = useState(kinds[0]?.id ?? "document");
  const [draft, setDraft] = useState<Draft>({
    title: "",
    payload: {},
    action_connector_id: null,
  });
  const [busy, setBusy] = useState<"draft" | "submit" | null>(null);
  const chosen = kinds.find((k) => k.id === kind);
  const create = async (submit: boolean) => {
    setBusy(submit ? "submit" : "draft");
    try {
      const d = await api.createDeliverable({
        kind,
        title: draft.title,
        payload: draft.payload,
        action_connector_id: chosen?.built_in ? undefined : draft.action_connector_id,
        submit,
      });
      toast.success(submit ? "Submitted for review" : "Saved as a draft");
      router.push(`/deliverables/view/?id=${d.id}`);
    } catch (e) {
      toast.error(e);
      setBusy(null);
    }
  };
  return (
    <div>
      <div className="mb-2">
        <Link href="/deliverables/" className="text-xs text-fg-3 hover:text-fg">
          ← Deliverables
        </Link>
      </div>
      <PageHeader
        title="New deliverable"
        subtitle="Written by you; it goes through the same review as what agents produce."
        actions={
          <>
            <Button onClick={() => void create(false)} loading={busy === "draft"} disabled={!!busy}>
              Save draft
            </Button>
            <Button variant="primary" onClick={() => void create(true)} loading={busy === "submit"} disabled={!!busy}>
              Submit for review
            </Button>
          </>
        }
      />
      <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_380px]">
        <Card>
          <div className="space-y-3 p-4 pb-0">
            {kind !== "post" && (
              <Field label="Title">
                <Input value={draft.title} onChange={(e) => setDraft({ ...draft, title: e.target.value })} />
              </Field>
            )}
            {kinds.length > 1 && (
              <Field label="Kind">
                <Select
                  aria-label="Kind"
                  value={kind}
                  onChange={(e) => {
                    setKind(e.target.value);
                    setDraft({ ...draft, payload: {} });
                  }}
                >
                  {kinds.map((k) => (
                    <option key={k.id} value={k.id}>
                      {k.name}
                    </option>
                  ))}
                </Select>
              </Field>
            )}
          </div>
          <PayloadEditor
            kind={kind}
            title={draft.title}
            onTitle={(title) => setDraft((cur) => ({ ...cur, title }))}
            value={draft.payload}
            onChange={(payload) => setDraft((cur) => ({ ...cur, payload }))}
            readOnly={false}
            platforms={meta?.platforms ?? []}
            publishers={publishers.data ?? []}
            connectorTypes={meta?.connector_types ?? []}
          />
        </Card>
        <Card>
          <div className="p-4">
            {!chosen?.built_in && (
              <ActionPicker
                value={draft.action_connector_id}
                onChange={(v) => setDraft({ ...draft, action_connector_id: v })}
                actions={actions}
                readOnly={false}
              />
            )}
            {chosen?.description && (
              <p className="mt-3 text-xs text-fg-3 first:mt-0">{chosen.description}</p>
            )}
          </div>
        </Card>
      </div>
    </div>
  );
}

function DeliverableView() {
  const id = useSearchParams().get("id") ?? "";
  const router = useRouter();
  const toast = useToast();
  const dialog = useDialog();
  const { meta } = useMeta();
  const actions = useAsync(() => api.listConnectors("action"), []);
  const publishers = useAsync(() => api.listConnectors("publisher"), []);

  const item = useAsync(() => (id ? api.getDeliverable(id) : Promise.resolve(null)), [id]);
  const audit = useAsync(() => (id ? api.deliverableAudit(id) : Promise.resolve([])), [id]);
  useOrgFollow(item.data?.org_id);

  const [draft, setDraft] = useState<Draft | null>(null);
  const [stale, setStale] = useState(false);
  const [busy, setBusy] = useState<string | null>(null);
  const [rejectOpen, setRejectOpen] = useState(false);
  // The id of the item whose action was changed by a save on this page, so the hint doesn't come
  // back while the audit reloads or when it fails to load.
  const [actionChangedFor, setActionChangedFor] = useState<string | null>(null);

  const base = useMemo(() => (item.data ? toDraft(item.data) : null), [item.data]);
  useEffect(() => {
    if (base) {
      setDraft(base);
      setStale(false);
    }
  }, [base]);
  const dirty = !!(base && draft && !same(base, draft));

  useServerEvent("deliverable.updated", (d) => {
    if (!d.resync && d.id !== id) return;
    void audit.reload();
    if (dirty) setStale(true);
    else void item.reload();
  });
  useServerEvent("deliverable.deleted", (d) => {
    if (d.id === id) {
      toast.info("This deliverable was removed");
      router.push("/deliverables/");
    }
  });
  useEffect(() => {
    if (!dirty) return;
    const h = (e: BeforeUnloadEvent) => e.preventDefault();
    window.addEventListener("beforeunload", h);
    return () => window.removeEventListener("beforeunload", h);
  }, [dirty]);

  const kinds = meta?.deliverable_kinds ?? [];
  if (!id) return <NewDeliverable kinds={kinds} actions={actions.data ?? []} />;
  if (item.error && !item.data) return <ErrorBox onRetry={item.reload}>{item.error}</ErrorBox>;
  if (!item.data || !draft || !meta) return <Loading />;

  const d = item.data;
  const allowed = new Set(meta.deliverable_transitions?.[d.status] ?? []);
  const editable = EDITABLE.has(d.status);
  const kind = kinds.find((k) => k.id === d.kind);

  const save = async (): Promise<Deliverable | null> => {
    if (!dirty || !base) return d;
    setBusy("save");
    try {
      const body: Parameters<typeof api.updateDeliverable>[1] = {
        version: d.version,
      };
      if (draft.title !== base.title) body.title = draft.title;
      if (!same(draft.payload, base.payload)) body.payload = draft.payload;
      if (draft.action_connector_id !== base.action_connector_id) body.action_connector_id = draft.action_connector_id;
      const updated = await api.updateDeliverable(id, body);
      if ("action_connector_id" in body) setActionChangedFor(id);
      item.setData(updated);
      void audit.reload();
      toast.success("Saved");
      return updated;
    } catch (e) {
      if (e instanceof ApiError && e.code === "version_conflict") {
        setStale(true);
        toast.error("Someone else changed this item. Reload to see the latest version.");
      } else toast.error(e);
      return null;
    } finally {
      setBusy(null);
    }
  };

  const act = async (name: string, fn: () => Promise<Deliverable | void>, msg: string) => {
    setBusy(name);
    try {
      const res = await fn();
      if (res) item.setData(res);
      else await item.reload();
      void audit.reload();
      toast.success(msg);
    } catch (e) {
      if (e instanceof ApiError && e.code === "version_conflict") {
        // Only approve sends a version: the item was revised after the reviewer looked at it.
        void item.reload();
        void audit.reload();
        toast.error("This item changed since you looked at it. Review it again before approving.");
      } else toast.error(e);
    } finally {
      setBusy(null);
    }
  };

  // The agent's pick stays a preset until someone changes the action (a save here, or an audit entry
  // with an action_connector_id diff) or the item leaves review. Unknown while the audit failed to load.
  const agentPreset =
    editable &&
    d.created_by === "system_agent" &&
    actionChangedFor !== id &&
    !!audit.data &&
    !audit.error &&
    !audit.data.some((l) => l.payload_diff?.action_connector_id)
      ? d.action_connector_id
      : null;

  const external = Object.entries(d.external_ids ?? {});
  const resultEntries = Object.entries(d.result ?? {});
  // Only once the publishers have loaded: while loading or after a failed load the server decides.
  const postDraft = d.kind === "post" ? postDraftOf(draft.title, draft.payload) : null;
  const unknownPublisher =
    !!postDraft?.publisher_connector_id && !!publishers.data && !effectivePublisher(postDraft, publishers.data);

  return (
    <div>
      <div className="mb-2">
        <Link href="/deliverables/" className="text-xs text-fg-3 hover:text-fg">
          ← Deliverables
        </Link>
      </div>
      <PageHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            {d.title || <span className="text-fg-4">Untitled</span>}
            <StatusBadge status={d.status} />
          </span>
        }
        subtitle={
          <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
            <Pill>{kind?.name ?? d.kind}</Pill>
            <span className="font-mono text-xs">#{shortId(d.id)}</span>
            <span>Created {fmtTime(d.created_at)}</span>
            <span>{d.created_by === "system_agent" ? "by an agent" : "by a person"}</span>
            {d.task_id && (
              <Link
                className="text-accent hover:underline"
                href={`/tasks/view/?id=${d.task_id}`}
              >
                Task
              </Link>
            )}
            <span>v{d.version}</span>
          </span>
        }
        actions={
          <>
            {editable && (
              <Button onClick={() => void save()} disabled={!dirty} loading={busy === "save"}>
                Save
              </Button>
            )}
            {allowed.has("PENDING_REVIEW") && (
              <Button
                variant="primary"
                loading={busy === "submit"}
                onClick={async () => {
                  if (dirty && !(await save())) return;
                  await act("submit", () => api.submitDeliverable(id), "Submitted for review");
                }}
              >
                Submit for review
              </Button>
            )}
            {allowed.has("REJECTED") && (
              <Button variant="danger-soft" onClick={() => setRejectOpen(true)} disabled={!!busy}>
                Reject
              </Button>
            )}
            {allowed.has("APPROVED") && (
              <Button
                variant="success"
                loading={busy === "approve"}
                disabled={unknownPublisher}
                title={unknownPublisher ? `${UNKNOWN_PUBLISHER}: choose another publisher before approving.` : undefined}
                onClick={async () => {
                  if (d.kind === "post") {
                    const pd = postDraftOf(draft.title, draft.payload);
                    if (
                      accountMode(effectivePublisher(pd, publishers.data ?? []), meta.connector_types) === "required" &&
                      pd.accounts.length === 0
                    ) {
                      toast.error("Choose at least one account to publish to.");
                      return;
                    }
                  }
                  const saved = dirty ? await save() : d;
                  if (!saved) return;
                  await act(
                    "approve",
                    () => api.approveDeliverable(id, { version: saved.version }),
                    d.kind === "post" ? "Approved — handed to the publisher" : "Approved",
                  );
                }}
              >
                <Icon name="check" /> Approve
              </Button>
            )}
            {d.status === "FAILED" && allowed.has("QUEUED") && (
              <Button
                variant="primary"
                loading={busy === "retry"}
                onClick={() => act("retry", () => api.retryDeliverable(id), "Re-queued")}
              >
                <Icon name="refresh" /> Retry
              </Button>
            )}
            {(d.status === "DRAFT" || d.status === "REJECTED") && (
              <Button
                variant="ghost"
                loading={busy === "remove"}
                onClick={async () => {
                  if (
                    !(await dialog.confirm({
                      title: "Remove this deliverable?",
                      message: "The item and its history are removed permanently.",
                      confirmLabel: "Remove",
                      tone: "danger",
                    }))
                  )
                    return;
                  setBusy("remove");
                  try {
                    await api.deleteDeliverable(id);
                    toast.success("Removed");
                    router.push("/deliverables/");
                  } catch (e) {
                    toast.error(e);
                    setBusy(null);
                  }
                }}
              >
                <Icon name="trash" /> Remove
              </Button>
            )}
          </>
        }
      />

      <div className="space-y-3">
        {stale && (
          <ErrorBox onRetry={() => void item.reload()}>
            This item was changed elsewhere. Reload to get the latest version
            {dirty ? " — your unsaved edits will be discarded." : "."}
          </ErrorBox>
        )}
        {d.status === "FAILED" && (
          <div className="rounded-md border border-red-200 bg-red-50 px-4 py-3 dark:border-red-900/60 dark:bg-red-950/40">
            <div className="text-sm font-semibold text-red-800 dark:text-red-300">
              Action failed
              {d.attempts ? ` after ${d.attempts} attempt${d.attempts > 1 ? "s" : ""}` : ""}
            </div>
            <pre className="mt-1 font-mono text-xs break-words whitespace-pre-wrap text-red-700 dark:text-red-300">
              {d.error_message || "No error message returned."}
            </pre>
          </div>
        )}
        {d.status === "REJECTED" && d.review_note && (
          <div className="rounded-md border border-rose-200 bg-rose-50 px-4 py-3 text-sm text-rose-800 dark:border-rose-900/60 dark:bg-rose-950/40 dark:text-rose-300">
            <span className="font-semibold">Rejected:</span> {d.review_note}
          </div>
        )}
        {d.status === "DONE" && (
          <div className="rounded-md border border-emerald-200 bg-emerald-50 px-4 py-3 text-sm text-emerald-800 dark:border-emerald-900/60 dark:bg-emerald-950/40 dark:text-emerald-300">
            Done {fmtTime(d.acted_at)}
            {external.length > 0 ? (
              <span className="ml-2 font-mono text-xs">{external.map(([k, v]) => `${k}: ${v}`).join(" · ")}</span>
            ) : (
              <span className="ml-2 text-xs">(approved; no action was run)</span>
            )}
          </div>
        )}
        {!editable && d.status !== "FAILED" && (
          <p className="text-xs text-fg-3">Content is read-only once an item leaves review.</p>
        )}
      </div>

      <div className="mt-4 grid gap-4 lg:grid-cols-[minmax(0,1fr)_380px]">
        <Card>
          <div className="p-4 pb-0">
            {d.kind !== "post" && (
              <Field label="Title">
                <Input
                  value={draft.title}
                  readOnly={!editable}
                  onChange={(e) => setDraft({ ...draft, title: e.target.value })}
                />
              </Field>
            )}
          </div>
          <PayloadEditor
            kind={d.kind}
            title={draft.title}
            onTitle={(title) => setDraft((cur) => (cur ? { ...cur, title } : cur))}
            value={draft.payload}
            onChange={(payload) => setDraft((cur) => (cur ? { ...cur, payload } : cur))}
            readOnly={!editable}
            platforms={meta.platforms}
            publishers={publishers.data ?? []}
            connectorTypes={meta.connector_types}
          />
        </Card>

        <div className="space-y-4">
          {d.kind === "post" && (
            <Card>
              <CardHeader title="Preview" />
              <PostPreviews draft={postDraftOf(draft.title, draft.payload)} platforms={meta.platforms} />
            </Card>
          )}
          <Card>
            <CardHeader title={d.kind === "post" ? "Publishing" : "Delivery"} />
            <div className="p-4">
              {!kind?.built_in ? (
                <ActionPicker
                  value={draft.action_connector_id}
                  onChange={(v) => setDraft({ ...draft, action_connector_id: v })}
                  actions={actions.data ?? []}
                  readOnly={!editable}
                  preset={agentPreset}
                />
              ) : d.kind === "post" ? (
                <PublishTarget
                  draft={postDraftOf(draft.title, draft.payload)}
                  publishers={publishers.data}
                  error={publishers.error}
                  types={meta.connector_types}
                />
              ) : (
                <p className="text-sm text-fg-3">This kind acts by itself on approval; no action connector is used.</p>
              )}
              {resultEntries.length > 0 && (
                <div className="mt-3">
                  <div className="mb-1 text-xs font-medium text-fg-3">What the action reported</div>
                  <pre className="overflow-x-auto rounded bg-subtle px-2 py-1 font-mono text-xs whitespace-pre-wrap">
                    {JSON.stringify(d.result, null, 2)}
                  </pre>
                </div>
              )}
            </div>
          </Card>
          {kind?.description && (
            <Card>
              <CardHeader title={kind.name} />
              <p className="px-4 pb-4 text-sm text-fg-2">{kind.description}</p>
            </Card>
          )}
          <Card>
            <CardHeader title="Audit trail" />
            {audit.error ? (
              <div className="p-3">
                <ErrorBox onRetry={audit.reload}>{audit.error}</ErrorBox>
              </div>
            ) : audit.data ? (
              <AuditTimeline logs={audit.data} />
            ) : (
              <Loading />
            )}
          </Card>
        </div>
      </div>

      <RejectDialog
        open={rejectOpen}
        title="Reject deliverable"
        onClose={() => setRejectOpen(false)}
        onConfirm={async (reason) => {
          await act("reject", () => api.rejectDeliverable(id, reason), "Rejected");
        }}
      />
    </div>
  );
}

export default function Page() {
  return (
    <Suspense fallback={<Loading />}>
      <DeliverableView />
    </Suspense>
  );
}
