import { BadgeCheckIcon, Loader2Icon, ShieldAlertIcon } from "lucide-react";
import { useState } from "react";
import { AgentAvatar } from "@/components/agent-avatar";
import { PermissionChecklist } from "@/components/permission-checklist";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { UserAvatar } from "@/components/user-avatar";
import { PandaMark } from "@/components/wordmark";
import { kindDescription } from "@/lib/agents";
import type { ConsentRequest, Permissions, Session } from "@/lib/api";
import { relativeTime } from "@/lib/format";
import { hasAnyPermission, normalizePermissions } from "@/lib/permissions";

export type Decision = "allow" | "deny";

export function ConsentPanel({
  request,
  session,
  pending,
  onDecide,
}: {
  request: ConsentRequest;
  session: Session;
  pending: Decision | null;
  onDecide: (decision: Decision, permissions: Permissions) => void;
}) {
  const { agent } = request;
  const [selected, setSelected] = useState<Permissions>(request.defaults);
  const permissions = normalizePermissions(selected, request.access);
  const empty = !hasAnyPermission(permissions);
  const busy = pending !== null;

  return (
    <ConsentShell>
      <div className="flex flex-col items-center text-center">
        <div className="flex items-center gap-3" aria-hidden>
          <AgentAvatar agent={agent} size="lg" />
          <div className="flex items-center gap-1">
            <span className="size-1 rounded-full bg-border" />
            <span className="size-1 rounded-full bg-border" />
            <span className="size-1 rounded-full bg-border" />
          </div>
          <span className="flex size-12 items-center justify-center rounded-lg border bg-background">
            <PandaMark className="size-8" />
          </span>
        </div>
        <h1 className="mt-6 text-[22px] leading-7 font-semibold text-balance">
          {agent.name}
          {agent.verified ? null : (
            <span className="font-medium text-warning-foreground"> (unverified)</span>
          )}{" "}
          wants to use panda as you
        </h1>
        <p className="mt-3 inline-flex h-6 items-center gap-2 text-sm text-muted-foreground">
          Signed in as
          <span className="inline-flex items-center gap-1.5">
            <UserAvatar session={session} className="size-5 text-[8px]" />
            <span className="font-medium text-foreground">{session.username}</span>
          </span>
        </p>
      </div>

      <dl className="mt-7 grid grid-cols-[auto_1fr] items-center gap-x-4 gap-y-2.5 rounded-lg border bg-background/60 px-4 py-3 text-sm leading-5">
        <dt className="text-muted-foreground">Agent</dt>
        <dd className="min-w-0 truncate text-right font-medium">{agent.name}</dd>
        <dt className="text-muted-foreground">Identity</dt>
        <dd className="flex min-w-0 justify-end">
          {agent.verified && agent.host ? (
            <span className="inline-flex min-w-0 items-center gap-1.5 font-medium">
              <BadgeCheckIcon className="size-4 shrink-0 text-success" aria-hidden />
              <span className="truncate">{agent.host}</span>
              <span className="sr-only">(verified domain)</span>
            </span>
          ) : (
            <span className="inline-flex items-center gap-1.5 font-medium text-warning-foreground">
              <ShieldAlertIcon className="size-4 shrink-0 text-warning" aria-hidden />
              Unverified
            </span>
          )}
        </dd>
        {!agent.verified ? (
          <>
            <dt className="text-muted-foreground">Client ID</dt>
            <dd className="min-w-0 truncate text-right font-mono text-[13px] leading-5">
              {agent.client_id}
            </dd>
          </>
        ) : null}
        {request.user_code ? (
          <>
            <dt className="text-muted-foreground">Code</dt>
            <dd className="text-right font-mono text-[13px] leading-5 font-medium">
              {request.user_code}
            </dd>
          </>
        ) : null}
      </dl>

      {!agent.verified ? (
        <Alert variant="warning" className="mt-3">
          <ShieldAlertIcon />
          <AlertTitle>panda can't confirm who runs this agent</AlertTitle>
          <AlertDescription>
            {kindDescription[agent.kind]} Only allow it if you started this connection yourself
            {request.user_code ? " and the code above matches the one your agent shows" : null}.
          </AlertDescription>
        </Alert>
      ) : null}

      <div className="mt-7">
        <PermissionChecklist
          access={request.access}
          value={selected}
          onChange={setSelected}
          disabled={busy}
        />
      </div>

      <div className="sticky bottom-0 -mx-4 mt-8 grid grid-cols-2 gap-3 border-t bg-background/90 px-4 pt-3 pb-[max(0.75rem,env(safe-area-inset-bottom))] backdrop-blur-md sm:static sm:mx-0 sm:border-0 sm:bg-transparent sm:p-0 sm:backdrop-blur-none">
        <Button
          variant="outline"
          size="lg"
          disabled={busy}
          onClick={() => onDecide("deny", permissions)}
        >
          {pending === "deny" ? <Loader2Icon className="animate-spin" /> : null}
          Deny
        </Button>
        <Button size="lg" disabled={busy || empty} onClick={() => onDecide("allow", permissions)}>
          {pending === "allow" ? <Loader2Icon className="animate-spin" /> : null}
          Allow
        </Button>
      </div>
      <p className="mt-4 text-center text-xs text-balance text-muted-foreground">
        {empty ? (
          "Select at least one item to allow access."
        ) : (
          <>
            You can change or revoke access at any time in Connections. This request expires{" "}
            {relativeTime(request.expires_at)}.
          </>
        )}
      </p>
    </ConsentShell>
  );
}

export function ConsentShell({ children }: { children: React.ReactNode }) {
  return (
    <div className="mx-auto w-full max-w-[460px] sm:py-4">
      <div className="sm:rounded-lg sm:border sm:bg-card sm:p-8">{children}</div>
    </div>
  );
}
