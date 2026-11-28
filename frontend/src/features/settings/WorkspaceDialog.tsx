import { effortLabels, permissionLabels } from "../../lib/labels";
import { useEffect, useState } from "react";
import { Trash, GitBranch, Upload } from "lucide-react";
import { api } from "../../api/backend";
import { useStore } from "../../stores/app";
import type { AuthProfile, ModelOption, WorkspaceRequest } from "../../api/types";
import { AlertIcon, Badge, Button, Checkbox, Dialog, DialogContent, Field, Input, Select, Spinner, Tabs, TabsContent, TabsList, TabsTrigger, Textarea } from "../../components/ui";
import { closeDialog as close } from "./closeDialog";

export function WorkspaceDialog({ editId }: { editId?: string }) {
  const st = useStore();
  const existing = st.workspaces.find((w) => w.id === editId);
  const [profiles, setProfiles] = useState<AuthProfile[]>([]);
  const [busy, setBusy] = useState(false);
  const [envText, setEnvText] = useState(existing ? Object.entries(existing.env ?? {}).map(([k, v]) => `${k}=${v}`).join("\n") : "");
  const [ports, setPorts] = useState(existing?.network.publishPorts?.join(", ") ?? "");
  const [repo, setRepo] = useState("");
  const [del, setDel] = useState({ files: false, volumes: false });
  const connected = st.envs.filter((e) => e.state === "connected");
  const [r, setR] = useState<WorkspaceRequest>(() => ({
    name: existing?.name ?? "",
    environmentId: existing?.environmentId ?? connected[0]?.id ?? st.envs[0]?.id ?? "",
    template: existing?.template ?? "base",
    agent: "claude-code",
    model: "",
    permissionMode: "default",
    effort: "",
    authProfileId: existing?.authProfileId ?? "auth-shared",
    resources: existing?.resources ?? { cpus: 0, memoryMb: 0, pidsLimit: 0, turnTimeoutSec: 0 },
    network: existing?.network ?? { internet: true, lan: false, hostServices: false },
    allowDocker: existing?.allowDocker ?? true,
    env: existing?.env ?? {},
  }));
  const templates = st.templates[r.environmentId] ?? [];

  useEffect(() => { api.ListAuthProfiles().then(setProfiles).catch(() => {}); }, []);
  useEffect(() => { if (r.environmentId) void st.loadTemplates(r.environmentId); }, [r.environmentId]);
  useEffect(() => {
    if (existing) api.GetWorkspace(existing.id).then((d) => d.agentProfile && setR((x) => ({ ...x, model: d.agentProfile!.model, permissionMode: d.agentProfile!.permissionMode, effort: d.agentProfile!.effort ?? "" }))).catch(() => {});
  }, [existing?.id]);

  const submit = async () => {
    const env: Record<string, string> = {};
    for (const line of envText.split("\n")) {
      const m = line.match(/^\s*([A-Za-z_][A-Za-z0-9_]*)=(.*)$/);
      if (m) env[m[1]] = m[2];
    }
    const publishPorts = ports.split(/[,\s]+/).map(Number).filter((p) => p > 0 && p < 65536);
    const req = { ...r, env, network: { ...r.network, publishPorts } };
    setBusy(true);
    try {
      const w = existing ? await api.UpdateWorkspace(existing.id, req) : await api.CreateWorkspace(req);
      await st.refreshWorkspaces();
      if (!existing) await st.selectWorkspace(w.id);
      st.toast("success", existing ? "Workspace updated" : "Workspace created", existing ? "Changes apply the next time the environment starts." : undefined);
      close();
    } catch (e) {
      st.fail(existing ? "Updating workspace failed" : "Creating workspace failed", e);
    } finally {
      setBusy(false);
    }
  };

  // Model list: what a running Claude Code last reported (with versions and
  // effort levels), preferring this workspace's conversations; before any
  // conversation ran, the adapter's static aliases.
  const caps = st.envs.find((e) => e.id === r.environmentId)?.hello?.agents?.[r.agent];
  const ownSessions = new Set((existing ? st.sessions[existing.id] ?? [] : []).map((s) => s.id));
  const reported = Object.entries(st.transcripts)
    .sort(([a], [b]) => Number(ownSessions.has(b)) - Number(ownSessions.has(a)))
    .find(([, t]) => t.options?.models?.length)?.[1].options!.models;
  const models: ModelOption[] = reported ?? (caps?.models ?? ["default", "opus", "sonnet", "haiku"]).map((m) => ({ value: m, label: m === "default" ? "Default model" : m }));
  const chosenModel = r.model || "default";
  const currentModel = models.find((m) => m.value === chosenModel) ?? models.find((m) => m.resolved === chosenModel);
  const modelOpts = models.map((m) => ({ value: m.value, label: m.label, description: m.description }));
  if (!currentModel) modelOpts.push({ value: chosenModel, label: chosenModel, description: undefined });
  // Effort levels of the chosen model if known, otherwise every level.
  const efforts = currentModel?.effortLevels ?? (reported ? [] : Object.keys(effortLabels));
  const effortOpts = [{ value: "default", label: "Default effort" }, ...efforts.map((e) => ({ value: e, label: effortLabels[e] ?? e }))];
  if (r.effort && !efforts.includes(r.effort)) effortOpts.push({ value: r.effort, label: effortLabels[r.effort] ?? r.effort });

  const num = (v: string) => (v === "" ? 0 : Number(v));
  return (
    <Dialog open onOpenChange={(o) => !o && close()}>
      <DialogContent title={existing ? `Workspace settings — ${existing.name}` : "New workspace"} description="Each workspace gets its own agent container, project directory and Docker network." wide>
        <Tabs defaultValue="general">
          <TabsList className="-mx-1 mb-4">
            <TabsTrigger value="general">General</TabsTrigger>
            <TabsTrigger value="resources">Resources</TabsTrigger>
            <TabsTrigger value="network">Network & Docker</TabsTrigger>
            {existing && <TabsTrigger value="project">Project</TabsTrigger>}
            {existing && <TabsTrigger value="danger">Archive & delete</TabsTrigger>}
          </TabsList>
          <TabsContent value="general" className="grid grid-cols-2 gap-4">
            <Field label="Name"><Input autoFocus value={r.name} onChange={(e) => setR({ ...r, name: e.target.value })} placeholder="my-project" /></Field>
            <Field label="Execution environment">
              <Select className="w-full" value={r.environmentId} disabled={!!existing} placeholder="Choose an environment" onValueChange={(v) => setR({ ...r, environmentId: v })}
                options={st.envs.map((e) => ({ value: e.id, label: `${e.name} (${e.state})` }))} />
            </Field>
            <div className="col-span-2">
              <Field label="Container template" hint="Images are built on the worker with pinned tool versions. Custom templates can be added in Settings → Templates.">
                <div className="grid grid-cols-3 gap-2">
                  {templates.map((t) => (
                    <button key={t.name} onClick={() => setR({ ...r, template: t.name })} className={`rounded-md border p-2.5 text-left text-[12.5px] ${r.template === t.name ? "border-primary bg-primary/5 ring-1 ring-primary" : "hover:bg-accent/50"}`}>
                      <div className="flex items-center gap-1.5 font-medium">{t.title}{t.built ? <Badge variant="success">built</Badge> : <Badge>not built</Badge>}</div>
                      <div className="mt-0.5 line-clamp-2 text-[11px] text-muted-foreground">{t.description}</div>
                    </button>
                  ))}
                  {templates.length === 0 && <div className="col-span-3 text-[12px] text-muted-foreground">{st.envs.find((e) => e.id === r.environmentId)?.state === "connected" ? <Spinner /> : "Connect the environment to list templates."}</div>}
                </div>
              </Field>
            </div>
            <Field label="Agent"><Select className="w-full" value={r.agent} onValueChange={(v) => setR({ ...r, agent: v })} options={[{ value: "claude-code", label: "Claude Code" }]} /></Field>
            <Field label="Authentication profile" hint="Log in once per profile; credentials persist in a Docker volume on the worker.">
              <Select className="w-full" value={r.authProfileId} placeholder="Choose a profile" onValueChange={(v) => setR({ ...r, authProfileId: v })}
                options={[...profiles.map((p) => ({ value: p.id, label: `${p.name} (${p.scope})` })), ...(existing ? [] : [{ value: "new-workspace", label: "New login for this workspace only" }])]} />
            </Field>
            <Field label="Default model">
              <Select className="w-full" value={currentModel?.value ?? chosenModel} options={modelOpts} onValueChange={(v) => {
                // Drop an effort level the newly chosen model does not offer.
                const levels = models.find((m) => m.value === v)?.effortLevels;
                setR({ ...r, model: v === "default" ? "" : v, effort: levels && !levels.includes(r.effort) ? "" : r.effort });
              }} />
            </Field>
            <Field label="Default effort" hint={efforts.length === 0 ? "The chosen model does not offer effort levels." : undefined}>
              <Select className="w-full" value={r.effort || "default"} options={effortOpts} disabled={efforts.length === 0 && !r.effort}
                onValueChange={(v) => setR({ ...r, effort: v === "default" ? "" : v })} />
            </Field>
            <Field label="Default permission mode">
              <Select className="w-full" value={r.permissionMode} onValueChange={(v) => setR({ ...r, permissionMode: v })}
                options={Object.entries(permissionLabels).map(([value, label]) => ({ value, label }))} />
            </Field>
            <div className="col-span-2">
              <Field label="Environment variables (KEY=value per line)" hint="Visible to the agent. Do not put production credentials here.">
                <Textarea rows={3} className="font-mono text-xs" value={envText} onChange={(e) => setEnvText(e.target.value)} placeholder="NODE_ENV=development" />
              </Field>
            </div>
          </TabsContent>
          <TabsContent value="resources" className="grid grid-cols-2 gap-4">
            <Field label="CPU cores (0 = template default)"><Input type="number" min={0} step={0.5} value={r.resources.cpus || ""} onChange={(e) => setR({ ...r, resources: { ...r.resources, cpus: num(e.target.value) } })} /></Field>
            <Field label="Memory (MB)"><Input type="number" min={0} step={256} value={r.resources.memoryMb || ""} onChange={(e) => setR({ ...r, resources: { ...r.resources, memoryMb: num(e.target.value) } })} /></Field>
            <Field label="Process limit"><Input type="number" min={0} value={r.resources.pidsLimit || ""} onChange={(e) => setR({ ...r, resources: { ...r.resources, pidsLimit: num(e.target.value) } })} /></Field>
            <Field label="Turn timeout (seconds, 0 = none)" hint="A turn exceeding the timeout is cancelled."><Input type="number" min={0} value={r.resources.turnTimeoutSec || ""} onChange={(e) => setR({ ...r, resources: { ...r.resources, turnTimeoutSec: num(e.target.value) } })} /></Field>
            <p className="col-span-2 text-[11.5px] text-muted-foreground">Limits apply to the agent container and are enforced by the worker's rootless Docker daemon (cgroup v2 delegation required). Containers the agent starts itself are not covered, so limits are not tamper-proof.</p>
          </TabsContent>
          <TabsContent value="network" className="space-y-4">
            <Checkbox label="Allow Docker access" checked={r.allowDocker} onChange={(v) => setR({ ...r, allowDocker: v })} hint="Mounts the worker's rootless Docker socket so Claude can run databases and services. This grants control over every container and volume of the worker account." />
            <Checkbox label="Allow internet access" checked={r.network.internet} onChange={(v) => setR({ ...r, network: { ...r.network, internet: v } })} hint="When disabled the workspace network is internal: services cannot publish preview ports and Claude Code cannot reach the Anthropic API. Prefer host firewall rules (aw-worker netpolicy) for allow-lists." />
            <Checkbox label="Allow LAN / private network access" checked={r.network.lan} onChange={(v) => setR({ ...r, network: { ...r.network, lan: v } })} hint="Enforced by host firewall rules for the worker account, outside the agent's control." />
            <Field label="Published development ports" hint="Bound to 127.0.0.1 on the worker host only. Comma separated."><Input value={ports} onChange={(e) => setPorts(e.target.value)} placeholder="3000, 5173" /></Field>
            <div className="flex gap-2 rounded-md border border-warning/40 bg-warning/5 p-2.5 text-[11.5px]">
              <AlertIcon className="mt-0.5 size-3.5 shrink-0 text-warning" />
              Docker-level network settings can be changed by an agent with Docker access. Workspaces sharing one daemon are not isolated from each other; use separate worker accounts or remote workers for strong isolation.
            </div>
          </TabsContent>
          {existing && (
            <TabsContent value="project" className="space-y-4">
              <Field label="Project directory on the worker"><Input readOnly value={existing.projectDir} className="font-mono text-xs" /></Field>
              <div className="flex gap-2">
                <Button variant="outline" onClick={async () => { try { const n = await api.ImportProject(existing.id); if (n) st.toast("success", `Imported ${n} files`); } catch (e) { st.fail("Import failed", e); } }}><Upload /> Import local directory…</Button>
              </div>
              <Field label="Clone a Git repository (into an empty project)" hint="Runs inside the agent container. Your desktop Git credentials are not used; public repositories or credentials configured in the workspace only.">
                <div className="flex gap-2">
                  <Input value={repo} onChange={(e) => setRepo(e.target.value)} placeholder="https://github.com/org/repo.git" />
                  <Button variant="outline" disabled={!repo} onClick={async () => { try { await api.CloneRepository(existing.id, repo); st.toast("success", "Repository cloned"); st.set({ fileVersion: st.fileVersion + 1 }); } catch (e) { st.fail("Clone failed", e); } }}><GitBranch /> Clone</Button>
                </div>
              </Field>
            </TabsContent>
          )}
          {existing && (
            <TabsContent value="danger" className="space-y-4">
              <div className="flex items-center justify-between rounded-md border p-3">
                <div><div className="font-medium">{existing.archived ? "Unarchive" : "Archive"} workspace</div><div className="text-[12px] text-muted-foreground">Hides it from the list. Nothing is deleted.</div></div>
                <Button variant="outline" onClick={async () => { await api.ArchiveWorkspace(existing.id, !existing.archived); await st.refreshWorkspaces(); close(); }}>{existing.archived ? "Unarchive" : "Archive"}</Button>
              </div>
              <div className="space-y-3 rounded-md border border-destructive/40 p-3">
                <div className="font-medium text-destructive">Delete workspace</div>
                <p className="text-[12px] text-muted-foreground">Removes the agent container and this workspace's conversation history. You will be asked to confirm.</p>
                <Checkbox label="Also delete project files on the worker" checked={del.files} onChange={(v) => setDel({ ...del, files: v })} />
                <Checkbox label="Also delete persistent volumes (caches, workspace-only login)" checked={del.volumes} onChange={(v) => setDel({ ...del, volumes: v })} />
                <Button variant="destructive" onClick={async () => {
                  try { await api.DeleteWorkspace(existing.id, del.files, del.volumes); await st.refreshWorkspaces(); await st.selectWorkspace(useStore.getState().workspaces[0]?.id); close(); } catch (e) { st.fail("Delete failed", e); }
                }}><Trash /> Delete workspace…</Button>
              </div>
            </TabsContent>
          )}
        </Tabs>
        <div className="mt-5 flex justify-end gap-2 border-t pt-3">
          <Button variant="ghost" onClick={close}>Cancel</Button>
          <Button onClick={submit} disabled={busy || !r.name || !r.environmentId}>{busy && <Spinner />}{existing ? "Save" : "Create workspace"}</Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}

