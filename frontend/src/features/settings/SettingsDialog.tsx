import { useEffect, useState } from "react";
import { Hammer, KeyRound, LogIn, LogOut, RefreshCw, Plus } from "lucide-react";
import { api } from "../../api/backend";
import { useStore } from "../../stores/app";
import type { AuthProfile, AuthStatus, Settings, Template } from "../../api/types";
import { Badge, Button, Dialog, DialogContent, Field, Input, Spinner, Tabs, TabsContent, TabsList, TabsTrigger, Textarea } from "../../components/ui";
import { applyTheme, THEMES, themeById } from "./theme";
import { cn } from "../../lib/utils";
import { closeDialog as close } from "./closeDialog";

export function SettingsDialog() {
  const st = useStore();
  const ws = st.workspaces.find((w) => w.id === st.activeWorkspace);
  const [s, setS] = useState<Settings>();
  const [editor, setEditor] = useState("");
  useEffect(() => { api.GetSettings().then((x) => { setS(x); setEditor((x.externalEditor ?? []).join(" ")); }).catch((e) => st.fail("Loading settings failed", e)); }, []);
  const save = async (next: Settings) => {
    try {
      await api.UpdateSettings(next); setS(next);
      // A theme change is its own feedback; only confirm other settings.
      if (next.theme !== s?.theme) applyTheme(next.theme); else st.toast("success", "Settings saved");
    } catch (e) { st.fail("Saving settings failed", e); }
  };
  return (
    <Dialog open onOpenChange={(o) => !o && close()}>
      <DialogContent title="Settings" wide>
        <Tabs defaultValue="auth">
          <TabsList className="-mx-1 mb-4">
            <TabsTrigger value="auth"><KeyRound />Authentication</TabsTrigger>
            <TabsTrigger value="templates"><Hammer />Templates</TabsTrigger>
            <TabsTrigger value="general">General</TabsTrigger>
            <TabsTrigger value="shortcuts">Shortcuts</TabsTrigger>
            <TabsTrigger value="setup">Sandbox</TabsTrigger>
          </TabsList>
          <TabsContent value="auth">{ws ? <AuthPanel wsId={ws.id} /> : <p className="text-[12.5px] text-muted-foreground">Select a workspace to manage its authentication profile.</p>}</TabsContent>
          <TabsContent value="templates"><TemplatesPanel envId={ws?.environmentId ?? st.envs[0]?.id} /></TabsContent>
          <TabsContent value="general" className="space-y-4">
            {s && (
              <>
                <Field label="Theme" hint="System follows your desktop's light or dark preference."><ThemePicker value={s.theme} onChange={(theme) => save({ ...s, theme })} /></Field>
                <Field label="Conversation retention (days, 0 = keep forever)" hint="Stored events and messages older than this are purged on startup.">
                  <Input type="number" min={0} value={s.retentionDays} onChange={(e) => setS({ ...s, retentionDays: Number(e.target.value) })} onBlur={() => save(s)} />
                </Field>
                <Field label="External editor command" hint="Files are copied to a private cache and opened with this program (e.g. code --wait). They are never executed.">
                  <Input className="font-mono text-xs" value={editor} onChange={(e) => setEditor(e.target.value)} onBlur={() => save({ ...s, externalEditor: editor.trim() ? editor.trim().split(/\s+/) : [] })} />
                </Field>
              </>
            )}
          </TabsContent>
          <TabsContent value="setup" className="space-y-3 text-[12.5px]">
            <p className="text-muted-foreground">Re-run validation, repair the local sandbox after system changes, or remove the worker service. Projects and logins are preserved unless you explicitly choose otherwise.</p>
            <div className="flex gap-2">
              {(["validate", "repair", "uninstall"] as const).map((m) => (
                <Button key={m} variant={m === "uninstall" ? "destructive" : "outline"} size="sm" onClick={() => useStore.setState({ dialog: { kind: "setup", editId: m } })}>{m[0].toUpperCase() + m.slice(1)}…</Button>
              ))}
            </div>
          </TabsContent>
          <TabsContent value="shortcuts">
            <table className="w-full text-[12.5px]"><tbody>
              {[["Enter", "Send prompt"], ["Shift+Enter", "New line"], ["Esc", "Cancel running turn"], ["Ctrl+N", "New conversation"], ["Ctrl+B", "Toggle sidebar"], ["Ctrl+J", "Toggle right panel"], ["Ctrl+`", "Toggle bottom panel"], ["Ctrl+Shift+T", "New terminal"], ["Ctrl+Shift+C / V", "Copy / paste in terminal"]].map(([k, v]) => (
                <tr key={k} className="border-b"><td className="py-1.5 pr-4 font-mono text-[11.5px]">{k}</td><td>{v}</td></tr>
              ))}
            </tbody></table>
          </TabsContent>
        </Tabs>
      </DialogContent>
    </Dialog>
  );
}

function AuthPanel({ wsId }: { wsId: string }) {
  const st = useStore();
  const ws = st.workspaces.find((w) => w.id === wsId)!;
  const [status, setStatus] = useState<AuthStatus>();
  const [key, setKey] = useState("");
  const [profiles, setProfiles] = useState<AuthProfile[]>([]);
  const refresh = () => api.AuthStatus(wsId).then(setStatus).catch((e) => st.fail("Checking authentication failed", e));
  useEffect(() => { void refresh(); api.ListAuthProfiles().then(setProfiles).catch(() => {}); }, [wsId]);
  const profile = profiles.find((p) => p.id === ws.authProfileId);
  return (
    <div className="space-y-4 text-[12.5px]">
      <div className="rounded-md border p-3">
        <div className="flex items-center gap-2">
          <span className="font-medium">{profile?.name ?? ws.authProfileId}</span>
          {profile && <Badge>{profile.scope}</Badge>}
          <div className="flex-1" />
          {status ? (status.authenticated ? <Badge variant="success">authenticated ({status.method})</Badge> : <Badge variant="warning">{status.method === "unknown" ? "unknown" : "not logged in"}</Badge>) : <Spinner />}
          <Button variant="ghost" size="icon-sm" onClick={refresh}><RefreshCw /></Button>
        </div>
        {status?.detail && <div className="mt-1 text-[11.5px] text-muted-foreground">{status.detail}</div>}
      </div>
      <div className="space-y-2">
        <div className="font-medium">Subscription login</div>
        <p className="text-[11.5px] text-muted-foreground">Opens Claude Code's own login flow in a terminal inside the agent container. Open the sign-in page from the bar above the terminal, then paste the code it shows into the terminal. You only need to do this once per profile.</p>
        <div className="flex gap-2">
          <Button size="sm" onClick={async () => {
            try { const r = await api.Login(wsId); st.openBottom({ id: r.termId, kind: "terminal", title: "Claude login", termId: r.termId }); close(); } catch (e) { st.fail("Starting login failed", e); }
          }}><LogIn /> Log in…</Button>
          <Button size="sm" variant="outline" onClick={async () => { try { await api.Logout(wsId); await refresh(); } catch (e) { st.fail("Logout failed", e); } }}><LogOut /> Log out…</Button>
        </div>
      </div>
      <div className="space-y-2">
        <div className="font-medium">API key</div>
        <p className="text-[11.5px] text-muted-foreground">Stored on the worker (mode 0600) and passed to the agent process. Anything the agent can use must be considered exposed to it — use a scoped, revocable key.</p>
        <div className="flex gap-2">
          <Input type="password" value={key} onChange={(e) => setKey(e.target.value)} placeholder="sk-ant-…" autoComplete="off" />
          <Button size="sm" variant="outline" disabled={!key} onClick={async () => { try { await api.SetAPIKey(wsId, key); setKey(""); await refresh(); st.toast("success", "API key stored"); } catch (e) { st.fail("Storing API key failed", e); } }}>Save key</Button>
        </div>
      </div>
      <div className="space-y-2">
        <div className="font-medium">New profile</div>
        <Button size="sm" variant="outline" onClick={async () => { try { await api.CreateAuthProfile("Login " + (profiles.length + 1), "client", "subscription"); setProfiles(await api.ListAuthProfiles()); } catch (e) { st.fail("Creating profile failed", e); } }}><Plus /> Create per-client profile</Button>
        <p className="text-[11.5px] text-muted-foreground">Assign profiles to workspaces in workspace settings. Shared profiles share one login across workspaces; client and workspace profiles keep logins separate.</p>
      </div>
    </div>
  );
}

function TemplatesPanel({ envId }: { envId?: string }) {
  const st = useStore();
  const list = envId ? st.templates[envId] : undefined;
  const [edit, setEdit] = useState<Template>();
  useEffect(() => { if (envId) void st.loadTemplates(envId); }, [envId]);
  if (!envId) return <p className="text-[12.5px] text-muted-foreground">No environment.</p>;
  if (edit) {
    return (
      <div className="space-y-3">
        <div className="grid grid-cols-2 gap-3">
          <Field label="Name (lowercase)"><Input value={edit.name} onChange={(e) => setEdit({ ...edit, name: e.target.value })} /></Field>
          <Field label="Title"><Input value={edit.title} onChange={(e) => setEdit({ ...edit, title: e.target.value })} /></Field>
          <div className="col-span-2"><Field label="Description"><Input value={edit.description} onChange={(e) => setEdit({ ...edit, description: e.target.value })} /></Field></div>
          <Field label="Image tag"><Input className="font-mono text-xs" value={edit.image} onChange={(e) => setEdit({ ...edit, image: e.target.value })} placeholder="agentws-custom/name:1" /></Field>
          <Field label="Persistent directories (comma separated)"><Input className="font-mono text-xs" value={(edit.persistentDirs ?? []).join(", ")} onChange={(e) => setEdit({ ...edit, persistentDirs: e.target.value.split(",").map((s) => s.trim()).filter(Boolean) })} /></Field>
        </div>
        <Field label="Dockerfile" hint="Pin tool versions for reproducible builds. Claude Code must be installed as `claude` on PATH."><Textarea rows={14} className="font-mono text-[11.5px]" value={edit.dockerfile ?? ""} onChange={(e) => setEdit({ ...edit, dockerfile: e.target.value })} /></Field>
        <div className="flex justify-end gap-2">
          <Button variant="ghost" onClick={() => setEdit(undefined)}>Cancel</Button>
          <Button onClick={async () => { try { await api.SaveTemplate(envId, { ...edit, builtin: false, built: false, resources: edit.resources ?? {} }); await st.loadTemplates(envId); setEdit(undefined); } catch (e) { st.fail("Saving template failed", e); } }}>Save template</Button>
        </div>
      </div>
    );
  }
  return (
    <div className="space-y-2">
      {!list && <Spinner />}
      {list?.map((t) => (
        <div key={t.name} className="flex items-center gap-3 rounded-md border p-2.5 text-[12.5px]">
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1.5 font-medium">{t.title}<span className="font-mono text-[11px] font-normal text-muted-foreground">{t.image}</span>{t.builtin ? <Badge>builtin</Badge> : <Badge variant="primary">custom</Badge>}{t.built && <Badge variant="success">built</Badge>}</div>
            <div className="text-[11.5px] text-muted-foreground">{t.description}</div>
          </div>
          <Button size="sm" variant="outline" onClick={async () => { try { await api.BuildTemplate(envId, t.name, false); st.openBottom({ id: "progress", kind: "progress", title: "Builds" }); } catch (e) { st.fail("Build failed", e); } }}><Hammer /> {t.built ? "Rebuild" : "Build"}</Button>
          <Button size="sm" variant="ghost" onClick={() => setEdit(t.builtin ? { ...t, name: t.name + "-custom", title: t.title + " (custom)", image: "", builtin: false } : t)}>{t.builtin ? "Duplicate" : "Edit"}</Button>
        </div>
      ))}
      <Button size="sm" variant="outline" onClick={() => setEdit({ name: "custom", title: "Custom", description: "", image: "", dockerfile: "FROM agentws/base:0.1.0\n", resources: {}, builtin: false, built: false })}><Plus /> Custom Dockerfile</Button>
    </div>
  );
}

function ThemePicker({ value, onChange }: { value: string; onChange: (id: string) => void }) {
  const current = value === "system" || !themeById(value) ? "system" : value;
  const card = (id: string, label: string, swatches: [string, string, string][]) => (
    <button key={id} type="button" role="radio" aria-checked={current === id} onClick={() => current !== id && onChange(id)}
      className={cn("flex flex-col gap-1.5 rounded-md border p-1.5 text-left text-[12px] outline-none transition-colors hover:bg-accent focus-visible:ring-2 focus-visible:ring-ring",
        current === id && "border-primary ring-1 ring-primary")}>
      <div className="flex h-10 overflow-hidden rounded-sm border">
        {swatches.map(([bg, cardBg, primary], i) => (
          <div key={i} className="flex flex-1 items-end gap-1 p-1" style={{ background: bg }}>
            <div className="h-4 flex-1 rounded-[3px]" style={{ background: cardBg, boxShadow: "inset 0 0 0 1px rgb(128 128 128 / 0.25)" }} />
            <div className="h-4 w-2.5 rounded-[3px]" style={{ background: primary }} />
          </div>
        ))}
      </div>
      <span className="truncate px-0.5">{label}</span>
    </button>
  );
  const grid = "grid grid-cols-3 gap-2 sm:grid-cols-5";
  return (
    <div role="radiogroup" aria-label="Theme" className="space-y-3">
      <div className={grid}>{card("system", "System", [themeById("light")!.swatch, themeById("dark")!.swatch])}</div>
      {(["light", "dark"] as const).map((kind) => (
        <div key={kind} className="space-y-1.5">
          <div className="text-[11px] font-medium uppercase tracking-wide text-muted-foreground">{kind === "light" ? "Light" : "Dark"}</div>
          <div className={grid}>{THEMES.filter((t) => t.kind === kind).map((t) => card(t.id, t.label, [t.swatch]))}</div>
        </div>
      ))}
    </div>
  );
}
