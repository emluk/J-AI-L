import type { CheckResult } from "../api/types";
import { Badge } from "./ui";

export function ChecksList({ checks }: { checks: CheckResult[] }) {
  return (
    <div className="space-y-1">
      {checks.map((c) => (
        <div key={c.id} className="flex items-start gap-2 rounded px-2 py-1.5 text-[12.5px] hover:bg-accent/40">
          <Badge variant={c.status === "pass" ? "success" : c.status === "warn" ? "warning" : c.status === "fail" ? "destructive" : "primary"} className="mt-0.5 w-10 justify-center">{c.status}</Badge>
          <div className="min-w-0">
            <div className="font-medium">{c.title}{c.advisory && <span className="ml-1.5 text-[10.5px] font-normal text-muted-foreground">(advisory — not tamper-proof)</span>}</div>
            {c.detail && <div className="text-[11.5px] text-muted-foreground">{c.detail}</div>}
          </div>
        </div>
      ))}
    </div>
  );
}
