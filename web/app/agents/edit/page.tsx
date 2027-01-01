"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { Suspense, useEffect, useMemo, useState } from "react";
import { AgentAvatar, NewTaskModal, ROLE_LABEL } from "@/components/agents";
import { useDialog } from "@/components/dialog";
import { useOrgFollow } from "@/components/org";
import { useMeta, useToast } from "@/components/providers";
import {
  Button,
  Card,
  CardHeader,
  Checkbox,
  ErrorBox,
  Field,
  Icon,
  Input,
  Loading,
  PageHeader,
  Select,
  Textarea,
  Toggle,
  cx,
  tap,
} from "@/components/ui";
import { api } from "@/lib/api";
import { fmtRelative } from "@/lib/format";
import { useAsync } from "@/lib/hooks";
import type { AgentInput, AgentRole, AgentToken, Connector, NewAgentToken } from "@/lib/types";

const AVATARS = [
  "🧭",
  "🔎",
  "✍️",
  "🧐",
  "📅",
  "📈",
  "🎨",
  "🤖",
  "🦉",
  "🚀",
  "💡",
  "🗞️",
];
const LANGUAGES = ["en", "zh-TW", "zh-CN", "ja", "ko"];
const FALLBACK_ROLES: AgentRole[] = [
  "manager",
  "researcher",
  "writer",
  "editor",
  "custom",
];

const blank = (): AgentInput => ({
  name: "",
  slug: "",
  avatar: "🤖",
  role: "custom",
  description: "",
  instructions: "",
  capabilities: ["research", "memory"],
  llm_connector_id: null,
  runtime_connector_id: null,
  search_connector_id: null,
  source_connector_ids: [],
  tool_connector_ids: [],
  action_connector_ids: [],
  language: "en",
  platforms: ["threads"],
  max_turns: 12,
  auto_handoff: false,
  auto_recover: 0,
  effort: "",
  is_active: true,
});

// Suggested effort levels; a provider or agent CLI may define others (Codex's minimal, ...).
const EFFORTS = ["low", "medium", "high", "xhigh", "max"];

function slugify(name: string): string {
  return name
    .toLowerCase()
    .normalize("NFKD")
    .replace(/[^a-z0-9]+/g, "-")
    .replace(/^-+|-+$/g, "")
    .slice(0, 32);
}

function AgentEditor() {
  const params = useSearchParams();
  const id = params.get("id");
  const router = useRouter();
  const toast = useToast();
  const dialog = useDialog();
  const { meta } = useMeta();
  const [form, setForm] = useState<AgentInput>(blank);
  const [slugTouched, setSlugTouched] = useState(false);
  const [saving, setSaving] = useState(false);
  const [assignOpen, setAssignOpen] = useState(false);

  const existing = useAsync(
    () => (id ? api.getAgent(id) : Promise.resolve(null)),
    [id],
  );
  const connectors = useAsync(() => api.listConnectors(), []);
  useOrgFollow(existing.data?.org_id);

  useEffect(() => {
    const a = existing.data;
    if (!a) return;
    setForm({
      name: a.name,
      slug: a.slug,
      avatar: a.avatar,
      role: a.role,
      description: a.description,
      instructions: a.instructions,
      capabilities: a.capabilities ?? [],
      llm_connector_id: a.llm_connector_id,
      runtime_connector_id: a.runtime_connector_id ?? null,
      search_connector_id: a.search_connector_id,
      source_connector_ids: a.source_connector_ids ?? [],
      tool_connector_ids: a.tool_connector_ids ?? [],
      action_connector_ids: a.action_connector_ids ?? [],
      language: a.language,
      platforms: a.platforms ?? [],
      max_turns: a.max_turns,
      auto_handoff: a.auto_handoff ?? false,
      auto_recover: a.auto_recover ?? 0,
      effort: a.effort ?? "",
      is_active: a.is_active,
    });
    setSlugTouched(true);
  }, [existing.data]);

  const set = <K extends keyof AgentInput>(k: K, v: AgentInput[K]) =>
    setForm((f) => ({ ...f, [k]: v }));
  const byKind = (kind: string): Connector[] =>
    (connectors.data ?? []).filter((c) => c.kind === kind);
  const toggleIn = (list: string[], v: string, on: boolean) =>
    on ? [...new Set([...list, v])] : list.filter((x) => x !== v);

  const selectedRuntimeType = byKind("runtime").find(
    (c) => c.id === form.runtime_connector_id,
  )?.type;
  const roles = meta?.agent_roles ?? FALLBACK_ROLES;
  const caps = meta?.agent_capabilities ?? [];
  const valid = form.name.trim() !== "" && form.max_turns > 0;

  const save = async () => {
    if (!valid) return;
    setSaving(true);
    const body: Partial<AgentInput> = {
      ...form,
      name: form.name.trim(),
      slug: form.slug.trim() || undefined,
      // The field is hidden for external agents, which never auto-recover; don't send a stale value.
      auto_recover: selectedRuntimeType === "external" ? 0 : form.auto_recover,
      // A deleted connector has no checkbox to clear; drop it rather than have the save refused.
      action_connector_ids: connectors.data
        ? form.action_connector_ids.filter((x) =>
            byKind("action").some((c) => c.id === x),
          )
        : form.action_connector_ids,
    };
    try {
      if (id) {
        await api.updateAgent(id, body);
        toast.success("Agent saved");
        void existing.reload();
      } else {
        const a = await api.createAgent(body);
        toast.success(`${a.name} joined the team`);
        router.replace(`/agents/edit/?id=${a.id}`);
      }
    } catch (e) {
      toast.error(e);
    } finally {
      setSaving(false);
    }
  };

  const remove = async () => {
    if (
      !id ||
      !(await dialog.confirm({
        title: `Delete ${form.name}?`,
        message: "Its tasks become unassigned and its memories are deleted.",
        confirmLabel: "Delete agent",
        tone: "danger",
      }))
    )
      return;
    try {
      await api.deleteAgent(id);
      toast.success("Agent deleted");
      router.push("/agents/");
    } catch (e) {
      toast.error(e);
    }
  };

  if (id && existing.loading && !existing.data) return <Loading />;
  if (id && existing.error)
    return <ErrorBox onRetry={existing.reload}>{existing.error}</ErrorBox>;

  return (
    <div>
      <PageHeader
        title={
          <span className="flex items-center gap-3">
            <AgentAvatar
              agent={{ avatar: form.avatar, name: form.name || "?" }}
              size="md"
            />
            {id ? form.name || "Agent" : "New agent"}
          </span>
        }
        subtitle={
          <Link href="/agents/" className="hover:underline">
            ← All agents
          </Link>
        }
        actions={
          <>
            {id && (
              <Button
                variant="secondary"
                onClick={() => setAssignOpen(true)}
                disabled={!form.is_active}
              >
                Assign a task
              </Button>
            )}
            <Button
              variant="primary"
              loading={saving}
              disabled={!valid}
              onClick={save}
            >
              {id ? "Save" : "Create agent"}
            </Button>
          </>
        }
      />

      <div className="grid gap-5 lg:grid-cols-[minmax(0,1fr)_340px]">
        <div className="space-y-5">
          <Card>
            <CardHeader title="Identity" />
            <div className="grid gap-4 p-4 sm:grid-cols-2">
              <Field label="Name" required>
                <Input
                  value={form.name}
                  onChange={(e) => {
                    const name = e.target.value;
                    setForm((f) => ({
                      ...f,
                      name,
                      slug: slugTouched ? f.slug : slugify(name),
                    }));
                  }}
                  placeholder="e.g. Researcher"
                />
              </Field>
              <Field
                label="Slug"
                help="Used for @mentions; lowercase letters, digits and dashes."
              >
                <Input
                  value={form.slug}
                  onChange={(e) => {
                    setSlugTouched(true);
                    set(
                      "slug",
                      e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, ""),
                    );
                  }}
                  placeholder="researcher"
                  className="font-mono"
                />
              </Field>
              <Field label="Avatar">
                <div className="flex flex-wrap items-center gap-1.5">
                  <Input
                    value={form.avatar}
                    onChange={(e) =>
                      set(
                        "avatar",
                        Array.from(e.target.value).slice(0, 2).join(""),
                      )
                    }
                    className="w-16 text-center text-lg"
                  />
                  {AVATARS.map((em) => (
                    <button
                      key={em}
                      type="button"
                      onClick={() => set("avatar", em)}
                      className={cx(
                        "flex h-8 w-8 items-center justify-center rounded-md text-lg hover:bg-subtle",
                        tap,
                        form.avatar === em &&
                          "bg-accent-soft ring-1 ring-accent-line",
                      )}
                    >
                      {em}
                    </button>
                  ))}
                </div>
              </Field>
              <Field label="Role">
                <Select
                  value={form.role}
                  onChange={(e) => set("role", e.target.value as AgentRole)}
                >
                  {roles.map((r) => (
                    <option key={r} value={r}>
                      {ROLE_LABEL[r] ?? r}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field
                label="Description"
                className="sm:col-span-2"
                help="One or two lines. Other agents read this to decide whether to delegate to this one."
              >
                <Input
                  value={form.description}
                  onChange={(e) => set("description", e.target.value)}
                  placeholder="Finds and verifies facts with sources"
                />
              </Field>
              <Field
                label="Instructions"
                className="sm:col-span-2"
                help="Persona and standing orders: voice, audience, what to do and avoid. Added to CueFlow's built-in agent rules."
              >
                <Textarea
                  rows={10}
                  value={form.instructions}
                  onChange={(e) => set("instructions", e.target.value)}
                  placeholder={
                    "You are the team's researcher…\n- Link a source for every conclusion\n- Say so when something is unconfirmed"
                  }
                  className="font-mono text-[13px]"
                />
              </Field>
            </div>
          </Card>

          <Card>
            <CardHeader
              title="Capabilities"
              subtitle="Tools this agent may use. Every agent can comment, ask you questions and complete tasks. No capability can publish."
            />
            <div className="grid gap-3 p-4 sm:grid-cols-2">
              {caps.length === 0 && (
                <p className="text-sm text-fg-3">
                  Capabilities load from the server…
                </p>
              )}
              {caps.map((c) => {
                const on = form.capabilities.includes(c.id);
                return (
                  <label
                    key={c.id}
                    className={cx(
                      "flex cursor-pointer gap-3 rounded-md border p-3 transition-colors",
                      on
                        ? "border-accent-line bg-accent-soft"
                        : "border-line hover:bg-subtle",
                    )}
                  >
                    <input
                      type="checkbox"
                      checked={on}
                      onChange={(e) =>
                        set(
                          "capabilities",
                          toggleIn(form.capabilities, c.id, e.target.checked),
                        )
                      }
                      className="mt-0.5 h-4 w-4 accent-accent-solid"
                    />
                    <span className="min-w-0">
                      <span className="block text-sm font-medium text-fg">
                        {c.name}
                      </span>
                      <span className="block text-xs text-fg-3">
                        {c.description}
                      </span>
                      <span className="mt-1 flex flex-wrap gap-1">
                        {c.tools.map((tl) => (
                          <code
                            key={tl}
                            className="rounded bg-subtle px-1 py-0.5 text-[10px] text-fg-2"
                          >
                            {tl}
                          </code>
                        ))}
                      </span>
                    </span>
                  </label>
                );
              })}
            </div>
          </Card>
        </div>

        <div className="space-y-5">
          <Card>
            <CardHeader title="Settings" />
            <div className="space-y-4 p-4">
              <Toggle
                checked={form.is_active}
                onChange={(v) => set("is_active", v)}
                label="Active (picks up assigned tasks)"
              />
              <Field
                label="Runtime"
                help={
                  form.runtime_connector_id
                    ? "Tasks run in this external agent over ACP. It uses CueFlow's tools for the capabilities below; its drafts still go to Review."
                    : "Built-in: CueFlow runs the agent loop with the LLM below."
                }
              >
                <Select
                  value={form.runtime_connector_id ?? ""}
                  onChange={(e) =>
                    set("runtime_connector_id", e.target.value || null)
                  }
                >
                  <option value="">Built-in (LLM connector)</option>
                  {byKind("runtime").map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name}
                      {!c.is_active ? " (inactive)" : ""}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field
                label="LLM"
                help={
                  form.runtime_connector_id
                    ? "Not used while an external runtime is selected."
                    : undefined
                }
              >
                <Select
                  disabled={!!form.runtime_connector_id}
                  value={form.llm_connector_id ?? ""}
                  onChange={(e) =>
                    set("llm_connector_id", e.target.value || null)
                  }
                >
                  <option value="">Default (first active)</option>
                  {byKind("llm").map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name}
                      {!c.is_active ? " (inactive)" : ""}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field
                label="Search engine"
                help="Used by web_search (Research capability)."
              >
                <Select
                  value={form.search_connector_id ?? ""}
                  onChange={(e) =>
                    set("search_connector_id", e.target.value || null)
                  }
                >
                  <option value="">Default (first active)</option>
                  {byKind("search").map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.name}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field
                label="Sources"
                help="Feeds and mailboxes this agent may read and fetch."
              >
                <div className="flex flex-col items-start gap-1.5">
                  {byKind("source").length === 0 && (
                    <p className="text-xs text-fg-3">
                      No source connectors yet.
                    </p>
                  )}
                  {byKind("source").map((c) => (
                    <Checkbox
                      key={c.id}
                      checked={form.source_connector_ids.includes(c.id)}
                      onChange={(v) =>
                        set(
                          "source_connector_ids",
                          toggleIn(form.source_connector_ids, c.id, v),
                        )
                      }
                      label={c.name}
                    />
                  ))}
                </div>
              </Field>
              <Field
                label="MCP tool servers"
                help="External tools this agent may use. Set what each tool may do on the server's connector page (allow, ask you first, or deny)."
              >
                <div className="flex flex-col items-start gap-1.5">
                  {byKind("tools").length === 0 && (
                    <p className="text-xs text-fg-3">
                      No MCP servers yet. Add one under Connectors.
                    </p>
                  )}
                  {byKind("tools").map((c) => (
                    <Checkbox
                      key={c.id}
                      checked={form.tool_connector_ids.includes(c.id)}
                      onChange={(v) =>
                        set(
                          "tool_connector_ids",
                          toggleIn(form.tool_connector_ids, c.id, v),
                        )
                      }
                      label={`${c.name}${!c.is_active ? " (inactive)" : ""}`}
                    />
                  ))}
                </div>
              </Field>
              <Field
                label="Action connectors"
                help="Where this agent's deliverables may go once approved. With one, it is preset; with several, the agent picks or the reviewer does."
              >
                <div className="flex flex-col items-start gap-1.5">
                  {byKind("action").length === 0 && (
                    <p className="text-xs text-fg-3">
                      No action connectors yet. Add one under Connectors.
                    </p>
                  )}
                  {byKind("action").map((c) => (
                    <Checkbox
                      key={c.id}
                      checked={form.action_connector_ids.includes(c.id)}
                      onChange={(v) =>
                        set(
                          "action_connector_ids",
                          toggleIn(form.action_connector_ids, c.id, v),
                        )
                      }
                      label={`${c.name}${!c.is_active ? " (inactive)" : ""}`}
                    />
                  ))}
                </div>
              </Field>
              <Field label="Language">
                <Select
                  value={form.language}
                  onChange={(e) => set("language", e.target.value)}
                >
                  {[...new Set([...LANGUAGES, form.language])].map((l) => (
                    <option key={l} value={l}>
                      {l}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field
                label="Default platforms"
                help="Used when drafting posts and the task doesn't say."
              >
                <div className="flex flex-wrap gap-3">
                  {(meta?.platforms ?? []).map((p) => (
                    <Checkbox
                      key={p.id}
                      checked={form.platforms.includes(p.id)}
                      onChange={(v) =>
                        set("platforms", toggleIn(form.platforms, p.id, v))
                      }
                      label={p.name}
                    />
                  ))}
                </div>
              </Field>
              <Field
                label="Max turns per run"
                help="Upper bound on LLM round-trips each time the agent works a task."
              >
                <Input
                  type="number"
                  inputMode="numeric"
                  min={1}
                  max={50}
                  value={form.max_turns}
                  onChange={(e) =>
                    set("max_turns", Number(e.target.value) || 0)
                  }
                />
              </Field>
              {selectedRuntimeType !== "external" && (
                <Field
                  label="Effort"
                  help="How hard the agent thinks: low, medium, high, xhigh, max, or a level the provider or agent CLI defines. Blank: the connector's setting, else the provider's or CLI's default. A level the model doesn't offer fails the run."
                >
                  <Input
                    list="effort-levels"
                    value={form.effort}
                    placeholder="Connector / default"
                    maxLength={32}
                    onChange={(e) => set("effort", e.target.value)}
                  />
                  <datalist id="effort-levels">
                    {EFFORTS.map((l) => (
                      <option key={l} value={l} />
                    ))}
                  </datalist>
                </Field>
              )}
              {selectedRuntimeType !== "external" && (
                <Field
                  label="Auto-recover"
                  help="When a run fails for a transient reason (a connection or provider error, a lost runner, a server restart), start a fresh run on its own after 30s, doubling up to 10 minutes, up to this many times in a row. 0 = off. Each failure still sends you an alert."
                >
                  <Input
                    type="number"
                    inputMode="numeric"
                    min={0}
                    max={10}
                    value={form.auto_recover}
                    onChange={(e) =>
                      set(
                        "auto_recover",
                        Math.min(
                          10,
                          Math.max(0, Math.trunc(Number(e.target.value) || 0)),
                        ),
                      )
                    }
                  />
                </Field>
              )}
              {!form.runtime_connector_id && (
                <Field
                  label="Hand-offs"
                  help="When a run's context fills up it writes a hand-off note. With this on, a fresh run continues from the note without waiting for you, up to 3 times in a row; the next one waits. Built-in runtime only."
                >
                  <Toggle
                    checked={form.auto_handoff}
                    onChange={(v) => set("auto_handoff", v)}
                    label="Continue without waiting for review"
                  />
                </Field>
              )}
            </div>
          </Card>

          {id && selectedRuntimeType === "external" && <TokenPanel agentId={id} />}

          {id && <MemoryPanel agentId={id} />}

          {id && (
            <div className="flex justify-end">
              <Button
                variant="ghost"
                size="sm"
                onClick={remove}
                className="text-red-600 dark:text-red-400"
              >
                <Icon name="trash" className="h-3.5 w-3.5" /> Delete agent
              </Button>
            </div>
          )}
        </div>
      </div>

      {id && (
        <NewTaskModal
          open={assignOpen}
          onClose={() => setAssignOpen(false)}
          agents={existing.data ? [existing.data] : []}
          defaultAgentId={id}
          onCreated={(t) => router.push(`/tasks/view/?id=${t.id}`)}
        />
      )}
    </div>
  );
}

// TokenPanel manages the credentials a self-driven (External runtime) agent connects with.
function TokenPanel({ agentId }: { agentId: string }) {
  const toast = useToast();
  const dialog = useDialog();
  const tokens = useAsync(() => api.agentTokens(agentId), [agentId]);
  const [name, setName] = useState("");
  const [busy, setBusy] = useState(false);
  const [fresh, setFresh] = useState<NewAgentToken | null>(null);

  const create = async () => {
    setBusy(true);
    try {
      setFresh(await api.createAgentToken(agentId, name.trim()));
      setName("");
      void tokens.reload();
    } catch (e) {
      toast.error(e);
    } finally {
      setBusy(false);
    }
  };
  const revoke = async (t: AgentToken) => {
    const ok = await dialog.confirm({
      title: `Revoke ${t.name}?`,
      message: "Anything using this token loses access immediately.",
      confirmLabel: "Revoke",
      tone: "danger",
    });
    if (!ok) return;
    try {
      await api.revokeAgentToken(agentId, t.id);
      void tokens.reload();
    } catch (e) {
      toast.error(e);
    }
  };
  const snippet = fresh
    ? `claude mcp add --transport http cueflow ${fresh.mcp_url} --header "Authorization: Bearer ${fresh.token}"`
    : "";

  return (
    <Card>
      <CardHeader
        title="Agent tokens"
        subtitle="Connect an outside agent (Claude Code, Codex, a script) to CueFlow's MCP endpoint as this agent. It claims its own tasks with claim_task."
      />
      <div className="space-y-3 p-4">
        <form
          className="flex gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            void create();
          }}
        >
          <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="Token name, e.g. laptop" />
          <Button type="submit" variant="secondary" loading={busy} disabled={!name.trim()}>
            Create token
          </Button>
        </form>
        {fresh && (
          <div className="space-y-2 rounded-md border border-amber-300 bg-amber-50 p-3 text-xs dark:border-amber-500/40 dark:bg-amber-500/10">
            <p className="font-medium">Copy it now: this token is not shown again.</p>
            <pre className="overflow-x-auto break-all whitespace-pre-wrap">{snippet}</pre>
            <Button
              size="sm"
              onClick={() => {
                void navigator.clipboard?.writeText(snippet);
                toast.success("Copied");
              }}
            >
              Copy command
            </Button>
          </div>
        )}
        {tokens.error && <ErrorBox onRetry={tokens.reload}>{tokens.error}</ErrorBox>}
        {tokens.loading && !tokens.data ? (
          <Loading />
        ) : (tokens.data ?? []).length === 0 ? (
          <p className="text-xs text-fg-3">No tokens yet.</p>
        ) : (
          <ul className="divide-y divide-line">
            {(tokens.data ?? []).map((t) => (
              <li key={t.id} className="flex items-center gap-2 py-2 text-sm">
                <span className="min-w-0 flex-1 truncate">{t.name}</span>
                <span className="shrink-0 text-[11px] text-fg-4">
                  {t.last_used_at ? `used ${fmtRelative(t.last_used_at)}` : "never used"}
                </span>
                <button
                  onClick={() => void revoke(t)}
                  className="shrink-0 rounded p-0.5 text-fg-4 hover:bg-subtle hover:text-red-600"
                  aria-label="Revoke token"
                >
                  <Icon name="x" className="h-3.5 w-3.5" />
                </button>
              </li>
            ))}
          </ul>
        )}
      </div>
    </Card>
  );
}

function MemoryPanel({ agentId }: { agentId: string }) {
  const toast = useToast();
  const memories = useAsync(() => api.agentMemories(agentId), [agentId]);
  const [draft, setDraft] = useState("");
  const [busy, setBusy] = useState(false);
  const list = useMemo(() => memories.data ?? [], [memories.data]);

  const add = async () => {
    if (!draft.trim()) return;
    setBusy(true);
    try {
      await api.addAgentMemory(agentId, draft.trim());
      setDraft("");
      void memories.reload();
    } catch (e) {
      toast.error(e);
    } finally {
      setBusy(false);
    }
  };
  const remove = async (mid: string) => {
    try {
      await api.deleteAgentMemory(agentId, mid);
      void memories.reload();
    } catch (e) {
      toast.error(e);
    }
  };

  return (
    <Card>
      <CardHeader
        title="Memory"
        subtitle="Notes the agent always sees. Agents with the Memory capability add their own."
      />
      <div className="space-y-2 p-4">
        <form
          className="flex gap-2"
          onSubmit={(e) => {
            e.preventDefault();
            void add();
          }}
        >
          <Input
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            placeholder="e.g. Most readers are engineers in Taiwan"
          />
          <Button
            type="submit"
            variant="secondary"
            loading={busy}
            disabled={!draft.trim()}
          >
            Add
          </Button>
        </form>
        {memories.error && (
          <ErrorBox onRetry={memories.reload}>{memories.error}</ErrorBox>
        )}
        {memories.loading && !memories.data ? (
          <Loading />
        ) : list.length === 0 ? (
          <p className="text-xs text-fg-3">No memories yet.</p>
        ) : (
          <ul className="divide-y divide-line">
            {list.map((m) => (
              <li key={m.id} className="group flex items-start gap-2 py-2">
                <p className="min-w-0 flex-1 text-sm whitespace-pre-wrap text-fg-2">
                  {m.content}
                </p>
                <span className="shrink-0 text-[11px] text-fg-4">
                  {fmtRelative(m.created_at)}
                </span>
                <button
                  onClick={() => void remove(m.id)}
                  className="shrink-0 rounded p-0.5 text-fg-4 hover:bg-subtle hover:text-red-600"
                  aria-label="Delete memory"
                >
                  <Icon name="x" className="h-3.5 w-3.5" />
                </button>
              </li>
            ))}
          </ul>
        )}
      </div>
    </Card>
  );
}

export default function Page() {
  return (
    <Suspense fallback={<Loading />}>
      <AgentEditor />
    </Suspense>
  );
}
