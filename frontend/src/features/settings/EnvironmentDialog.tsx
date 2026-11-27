import { useEffect, useState } from "react";
import { RefreshCw, ShieldCheck, Trash } from "lucide-react";
import { api } from "../../api/backend";
import { useStore } from "../../stores/app";
import type { CheckResult, Environment, SSHConfig } from "../../api/types";
import { ChecksList } from "../../components/ChecksList";
import { Button, Dialog, DialogContent, Field, Input, Select, Spinner } from "../../components/ui";
import { closeDialog as close } from "./closeDialog";

export function EnvironmentDialog({ editId }: { editId?: string }) {
  const st = useStore();
  const env = st.envs.find((e) => e.id === editId);
  return (
    <Dialog open onOpenChange={(o) => !o && close()}>
      <DialogContent title={env ? env.name : "Add environment"} description={env ? `${env.kind} worker` : "Workers run under a dedicated unprivileged account with their own rootless Docker daemon."} wide>
        {env ? <EnvDetails env={env} /> : <AddEnvironment />}
      </DialogContent>
    </Dialog>
  );
}

function EnvDetails({ env }: { env: Environment }) {
  const st = useStore();
  const [checks, setChecks] = useState<CheckResult[]>();
  const [busy, setBusy] = useState(false);
  const validate = async () => {
    setBusy(true);
    try { setChecks((await api.ValidateEnvironment(env.id)).checks); } catch (e) { st.fail("Validation failed", e); } finally { setBusy(false); }
  };
  useEffect(() => { if (env.state === "connected") void validate(); }, [env.state]);
  const h = env.hello;
  return (
    <div className="space-y-4">
      <div className="grid grid-cols-2 gap-x-6 gap-y-1 text-[12.5px]">
        <div className="text-muted-foreground">State</div><div>{env.state}{env.error && <span className="block text-[11.5px] text-destructive">{env.error}</span>}</div>
        <div className="text-muted-foreground">Target</div><div className="font-mono text-[11.5px]">{env.kind === "local" ? env.config.socket : env.kind === "ssh" ? `${env.config.user}@${env.config.host}:${env.config.port}` : env.config.distro}</div>
        {h && <><div className="text-muted-foreground">Worker</div><div>{h.workerVersion} · {h.os} · user {h.user} (uid {h.uid})</div></>}
        {h && <><div className="text-muted-foreground">Docker</div><div>{h.docker.available ? `${h.docker.version} · ${h.docker.rootless ? "rootless" : "ROOTFUL"} · cgroup v${h.docker.cgroupVersion}` : h.docker.error}</div></>}
        {h && <><div className="text-muted-foreground">Agents</div><div>{Object.keys(h.agents).join(", ")}</div></>}
      </div>
      {env.hostKey && (
        <div className={`rounded-md border p-3 text-[12.5px] ${env.hostKey.mismatch ? "border-destructive bg-destructive/5" : "border-warning bg-warning/5"}`}>
          <div className="font-medium">{env.hostKey.mismatch ? "Host key changed — possible man-in-the-middle attack" : "Unknown SSH host key"}</div>
          <div className="mt-1 font-mono text-[11.5px]">{env.hostKey.host} {env.hostKey.fingerprint}</div>
          {!env.hostKey.mismatch && <Button size="sm" className="mt-2" onClick={async () => { try { await api.TrustHostKey(env.id, env.hostKey!.fingerprint); } catch (e) { st.fail("Trusting host key failed", e); } }}><ShieldCheck /> Verify and trust…</Button>}
        </div>
      )}
      <div className="flex items-center gap-2">
        <Button variant="outline" size="sm" onClick={() => api.ReconnectEnvironment(env.id)}><RefreshCw /> Reconnect</Button>
        <Button variant="outline" size="sm" disabled={env.state !== "connected" || busy} onClick={validate}>{busy ? <Spinner /> : <ShieldCheck />} Validate security</Button>
        <div className="flex-1" />
        <Button variant="ghost" size="sm" className="text-destructive" onClick={async () => { try { await api.RemoveEnvironment(env.id); await st.refreshEnvs(); close(); } catch (e) { st.fail("Removing environment failed", e); } }}><Trash /> Remove…</Button>
      </div>
      {checks && <ChecksList checks={checks} />}
    </div>
  );
}

function AddEnvironment() {
  const st = useStore();
  const [kind, setKind] = useState<"local" | "ssh" | "wsl">("local");
  const [name, setName] = useState("");
  const [socket, setSocket] = useState("/run/agent-workspace/worker.sock");
  const [ssh, setSsh] = useState<SSHConfig>({ host: "", port: 22, user: "agentws", auth: "agent", keyPath: "", workerPath: "" });
  const [secret, setSecret] = useState("");
  const [wsl, setWsl] = useState({ distro: "agentws", user: "agentws", worker: "" });
  const [busy, setBusy] = useState(false);
  const submit = async () => {
    setBusy(true);
    try {
      if (kind === "local") await api.AddLocalEnvironment(name || "Local worker", socket);
      if (kind === "ssh") await api.AddSSHEnvironment(name || ssh.host, ssh, secret);
      if (kind === "wsl") await api.AddWSLEnvironment(name || `WSL ${wsl.distro}`, wsl.distro, wsl.user, wsl.worker);
      await st.refreshEnvs();
      close();
    } catch (e) { st.fail("Adding environment failed", e); } finally { setBusy(false); }
  };
  return (
    <div className="space-y-4">
      <div className="flex gap-2">
        {(["local", "ssh", "wsl"] as const).map((k) => <Button key={k} variant={kind === k ? "default" : "outline"} size="sm" onClick={() => setKind(k)}>{{ local: "Local Linux", ssh: "Remote (SSH)", wsl: "Windows WSL2" }[k]}</Button>)}
      </div>
      <Field label="Display name"><Input value={name} onChange={(e) => setName(e.target.value)} /></Field>
      {kind === "local" && <Field label="Worker socket" hint="Normally configured by Setup. Access is granted to your user by the worker's socket ACL and UID allow-list."><Input className="font-mono text-xs" value={socket} onChange={(e) => setSocket(e.target.value)} /></Field>}
      {kind === "ssh" && (
        <div className="grid grid-cols-3 gap-3">
          <div className="col-span-2"><Field label="Host"><Input value={ssh.host} onChange={(e) => setSsh({ ...ssh, host: e.target.value })} placeholder="devbox.example.com" /></Field></div>
          <Field label="Port"><Input type="number" value={ssh.port} onChange={(e) => setSsh({ ...ssh, port: Number(e.target.value) })} /></Field>
          <Field label="User"><Input value={ssh.user} onChange={(e) => setSsh({ ...ssh, user: e.target.value })} /></Field>
          <Field label="Authentication">
            <Select className="w-full" value={ssh.auth} onValueChange={(v) => setSsh({ ...ssh, auth: v as SSHConfig["auth"] })}
              options={[{ value: "agent", label: "SSH agent (desktop)" }, { value: "key", label: "Private key file" }, { value: "password", label: "Password" }]} />
          </Field>
          <Field label="Worker binary"><Input value={ssh.workerPath} onChange={(e) => setSsh({ ...ssh, workerPath: e.target.value })} placeholder="aw-worker" /></Field>
          {ssh.auth === "key" && <div className="col-span-2"><Field label="Key file"><Input className="font-mono text-xs" value={ssh.keyPath} onChange={(e) => setSsh({ ...ssh, keyPath: e.target.value })} placeholder="/home/me/.ssh/id_ed25519_agentws" /></Field></div>}
          {ssh.auth !== "agent" && <Field label={ssh.auth === "key" ? "Key passphrase" : "Password"} hint="Stored in the system keyring."><Input type="password" value={secret} onChange={(e) => setSecret(e.target.value)} /></Field>}
          <p className="col-span-3 text-[11.5px] text-muted-foreground">Agent forwarding is never enabled; the remote agent cannot use your SSH keys. The host key is verified and pinned on first connect.</p>
        </div>
      )}
      {kind === "wsl" && (
        <div className="grid grid-cols-3 gap-3">
          <Field label="Distribution"><Input value={wsl.distro} onChange={(e) => setWsl({ ...wsl, distro: e.target.value })} /></Field>
          <Field label="User"><Input value={wsl.user} onChange={(e) => setWsl({ ...wsl, user: e.target.value })} /></Field>
          <Field label="Worker binary"><Input value={wsl.worker} onChange={(e) => setWsl({ ...wsl, worker: e.target.value })} placeholder="aw-worker" /></Field>
          <p className="col-span-3 text-[11.5px] text-muted-foreground">Use a dedicated distribution with interop and drive automounting disabled; the security validator checks this.</p>
        </div>
      )}
      <div className="flex justify-end gap-2 border-t pt-3">
        <Button variant="ghost" onClick={close}>Cancel</Button>
        <Button onClick={submit} disabled={busy}>{busy && <Spinner />}Add environment</Button>
      </div>
    </div>
  );
}

