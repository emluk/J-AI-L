import { useEffect, useState } from "react";
import { CloudUpload, Signature, UserPen, X } from "lucide-react";
import { api } from "../../api/backend";
import { useStore } from "../../stores/app";
import type { SigningPlan } from "../../api/types";
import { cn, relTime } from "../../lib/utils";
import { Badge, Button, Field, Input, Spinner } from "../../components/ui";

function Header({ icon, title, onClose }: { icon: React.ReactNode; title: string; onClose: () => void }) {
  return (
    <div className="flex h-8 shrink-0 items-center gap-1.5 border-b px-2 text-[12.5px] [&_svg]:size-3.5">
      {icon}<span className="flex-1 font-medium">{title}</span>
      <Button variant="ghost" size="icon-sm" title="Close" onClick={onClose}><X /></Button>
    </div>
  );
}

/** Sign the newest commits of the branch on this computer. Never pushes. */
export function SignView({ wsId, onClose }: { wsId: string; onClose: (changed: boolean) => void }) {
  const st = useStore();
  const [plan, setPlan] = useState<SigningPlan>();
  const [err, setErr] = useState<string>();
  const [n, setN] = useState(0);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    api.PrepareSigning(wsId).then((p) => { setPlan(p); setN(p.default); }).catch((e) => setErr(String(e?.message ?? e)));
  }, [wsId]);

  const sign = async () => {
    if (!plan) return;
    setBusy(true);
    try {
      const k = await api.SignCommits(wsId, plan.tip, n);
      st.toast("success", `Signed ${k} commit${k === 1 ? "" : "s"}`, "Nothing was pushed.");
      onClose(true);
    } catch (e) {
      st.fail("Signing failed", e);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="flex h-full min-h-0 flex-col">
      <Header icon={<Signature />} title={plan ? `Sign commits on ${plan.branch}` : "Sign commits"} onClose={() => onClose(false)} />
      <div className="min-h-0 flex-1 overflow-y-auto p-2 text-[12px]">
        {err && <div className="text-destructive">{err}</div>}
        {!plan && !err && <div className="flex justify-center p-6"><Spinner /></div>}
        {plan && (
          <>
            <p className="mb-2 text-muted-foreground">
              Signing happens on this computer with your own Git signing key; your passphrase is asked by your usual pinentry.
              Commits are re-created with you as committer; content, authors and messages stay the same. Click a commit to sign it and everything newer.
            </p>
            {plan.max === 0 && <p className="mb-2 text-warning">There are no unpublished commits to sign.</p>}
            {plan.commits.map((c, i) => {
              const sel = i < n, can = i < plan.max;
              return (
                <button key={c.hash} disabled={!can} onClick={() => setN(i + 1 === n ? i : i + 1)}
                  className={cn("flex w-full items-baseline gap-2 rounded px-1.5 py-1 text-left", can ? "hover:bg-accent" : "opacity-60", sel && "bg-primary/10")}
                  title={`${c.hash}\n${c.author}\n${c.date}`}>
                  <input type="checkbox" readOnly checked={sel} disabled={!can} tabIndex={-1} className="translate-y-[1px] accent-[var(--primary)]" />
                  <span className="shrink-0 font-mono text-[11px] text-primary">{c.hash.slice(0, 7)}</span>
                  <span className="min-w-0 flex-1 truncate">{c.subject}</span>
                  {c.pushed && <Badge>pushed</Badge>}
                  {c.verified ? <Badge variant="success">verified</Badge> : c.signed ? <Badge variant="primary">signed</Badge> : null}
                  <span className="shrink-0 text-[10.5px] text-muted-foreground">{relTime(c.date)}</span>
                </button>
              );
            })}
          </>
        )}
      </div>
      {plan && (
        <div className="border-t p-2">
          <Button size="sm" className="w-full" disabled={n === 0 || busy} onClick={sign}>{busy ? <Spinner /> : <Signature />} Sign {n} commit{n === 1 ? "" : "s"}…</Button>
        </div>
      )}
    </div>
  );
}

/** Push the branch with the user's own credentials. Never signs, never forces. */
export function PushView({ wsId, onClose }: { wsId: string; onClose: (changed: boolean) => void }) {
  const st = useStore();
  const [target, setTarget] = useState<string>();
  const [draft, setDraft] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => { api.GetPushTarget(wsId).then((t) => { setTarget(t); setDraft(t); }).catch((e) => st.fail("Loading push target failed", e)); }, [wsId]);

  const save = async () => {
    try { await api.SetPushTarget(wsId, draft); setTarget(draft.trim()); st.toast("success", "Push target saved"); } catch (e) { st.fail("Saving push target failed", e); }
  };
  const push = async () => {
    setBusy(true);
    try {
      const k = await api.PushBranch(wsId);
      st.toast("success", k ? `Pushed ${k} commit${k === 1 ? "" : "s"}` : "Nothing to push", k ? undefined : "The remote already has every commit.");
      onClose(true);
    } catch (e) {
      st.fail("Push failed", e);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="flex h-full min-h-0 flex-col">
      <Header icon={<CloudUpload />} title="Push" onClose={() => onClose(false)} />
      <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-2 text-[12px]">
        {target === undefined ? <div className="flex justify-center p-6"><Spinner /></div> : (
          <>
            <Field label="Push target" hint="https://, ssh:// or user@host:path. Stored in J-AI-L, not in the workspace; the workspace's own remotes are not used.">
              <div className="flex gap-1.5">
                <Input className="font-mono text-xs" placeholder="git@github.com:you/project.git" value={draft} onChange={(e) => setDraft(e.target.value)} onKeyDown={(e) => e.key === "Enter" && save()} />
                <Button size="sm" variant="outline" disabled={draft.trim() === target} onClick={save}>Save</Button>
              </div>
            </Field>
            <p className="text-muted-foreground">
              Pushes the current branch from this computer with your own Git credentials (SSH agent or credential helper). J-AI-L shows which commits are unsigned and asks before pushing. It never force-pushes and never signs: use Sign first.
            </p>
          </>
        )}
      </div>
      <div className="border-t p-2">
        <Button size="sm" className="w-full" disabled={!target || busy || draft.trim() !== target} onClick={push}>{busy ? <Spinner /> : <CloudUpload />} Push…</Button>
      </div>
    </div>
  );
}

/** Author identity for commits made in the workspace. */
export function AuthorView({ wsId, onClose }: { wsId: string; onClose: (changed: boolean) => void }) {
  const st = useStore();
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const save = async () => {
    try { await api.SetGitIdentity(wsId, name, email); st.toast("success", "Commit author saved"); onClose(true); } catch (e) { st.fail("Saving commit author failed", e); }
  };
  return (
    <div className="flex h-full min-h-0 flex-col">
      <Header icon={<UserPen />} title="Commit author" onClose={() => onClose(false)} />
      <div className="min-h-0 flex-1 space-y-3 overflow-y-auto p-2 text-[12px]">
        <p className="text-muted-foreground">Name and e-mail for commits made in this workspace, by Claude or the Commit button. Saved in the repository's own Git configuration. Use the e-mail of your Git hosting account so signed commits show as verified.</p>
        <Field label="Name"><Input value={name} onChange={(e) => setName(e.target.value)} /></Field>
        <Field label="E-mail"><Input value={email} onChange={(e) => setEmail(e.target.value)} placeholder="12345+you@users.noreply.github.com" /></Field>
      </div>
      <div className="border-t p-2"><Button size="sm" className="w-full" disabled={!name.trim() || !email.trim()} onClick={save}>Save</Button></div>
    </div>
  );
}
