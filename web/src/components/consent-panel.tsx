import {
  BadgeCheckIcon,
  ChevronRightIcon,
  DatabaseIcon,
  Loader2Icon,
  ShieldAlertIcon,
  WorkflowIcon,
} from "lucide-react";
import { useId, useState } from "react";
import { AgentAvatar } from "@/components/agent-avatar";
import { Alert, AlertDescription, AlertTitle } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from "@/components/ui/collapsible";
import { UserAvatar } from "@/components/user-avatar";
import { PandaMark } from "@/components/wordmark";
import { kindDescription } from "@/lib/agents";
import type { ConsentRequest, Permission, Session } from "@/lib/api";
import { plural, relativeTime } from "@/lib/format";
import { cn } from "@/lib/utils";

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
  onDecide: (decision: Decision, permissions: Permission[]) => void;
}) {
  const { agent } = request;
  const [selected, setSelected] = useState<Permission[]>(() =>
    request.permissions.filter((p) => p.available && p.default).map((p) => p.id),
  );
  const busy = pending !== null;

  function toggle(id: Permission, on: boolean) {
    setSelected((prev) => (on ? [...new Set([...prev, id])] : prev.filter((p) => p !== id)));
  }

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

      <fieldset className="mt-7" disabled={busy}>
        <legend className="text-sm font-medium">It will be able to</legend>
        <div className="mt-3 divide-y rounded-lg border">
          {request.permissions.map((p) => (
            <PermissionRow
              key={p.id}
              label={p.label}
              description={p.description}
              checked={selected.includes(p.id)}
              available={p.available}
              reason={p.unavailable_reason}
              onChange={(on) => toggle(p.id, on)}
            />
          ))}
        </div>
      </fieldset>

      <AccessSummary access={request.access} />

      <div className="sticky bottom-0 -mx-4 mt-8 grid grid-cols-2 gap-3 border-t bg-background/90 px-4 pt-3 pb-[max(0.75rem,env(safe-area-inset-bottom))] backdrop-blur-md sm:static sm:mx-0 sm:border-0 sm:bg-transparent sm:p-0 sm:backdrop-blur-none">
        <Button variant="outline" size="lg" disabled={busy} onClick={() => onDecide("deny", [])}>
          {pending === "deny" ? <Loader2Icon className="animate-spin" /> : null}
          Deny
        </Button>
        <Button
          size="lg"
          disabled={busy || selected.length === 0}
          onClick={() => onDecide("allow", selected)}
        >
          {pending === "allow" ? <Loader2Icon className="animate-spin" /> : null}
          Allow
        </Button>
      </div>
      <p className="mt-4 text-center text-xs text-balance text-muted-foreground">
        {selected.length === 0 ? (
          "Select at least one permission to allow access."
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

function PermissionRow({
  label,
  description,
  checked,
  available,
  reason,
  onChange,
}: {
  label: string;
  description: string;
  checked: boolean;
  available: boolean;
  reason?: string;
  onChange: (on: boolean) => void;
}) {
  const id = useId();
  return (
    <label
      htmlFor={id}
      className={cn(
        "flex items-start gap-3 px-4 py-3.5 transition-colors first:rounded-t-lg last:rounded-b-lg",
        available ? "cursor-pointer hover:bg-muted/40" : "cursor-not-allowed",
      )}
    >
      <Checkbox
        id={id}
        checked={available && checked}
        disabled={!available}
        onCheckedChange={(v) => onChange(v === true)}
        className="mt-0.5 bg-background"
        aria-describedby={`${id}-desc`}
      />
      <span className="min-w-0 flex-1">
        <span
          className={cn(
            "block text-sm leading-5 font-medium",
            !available && "text-muted-foreground",
          )}
        >
          {label}
        </span>
        <span
          id={`${id}-desc`}
          className="mt-0.5 block text-[13px] leading-5 text-muted-foreground"
        >
          {available ? description : (reason ?? "Not available for your account.")}
        </span>
      </span>
    </label>
  );
}

function AccessSummary({ access }: { access: ConsentRequest["access"] }) {
  const [open, setOpen] = useState(false);
  const { datasources, workflows } = access;
  if (datasources.length === 0 && workflows.length === 0) return null;

  return (
    <Collapsible open={open} onOpenChange={setOpen} className="mt-4">
      <CollapsibleTrigger className="group flex h-11 w-full items-center gap-2 rounded-lg border px-4 text-left text-sm leading-5 outline-none hover:bg-muted/40 focus-visible:ring-[3px] focus-visible:ring-ring/50">
        <span className="font-medium">Your access</span>
        <span className="ml-auto text-muted-foreground">
          {[
            datasources.length ? plural(datasources.length, "datasource") : null,
            workflows.length ? plural(workflows.length, "workflow") : null,
          ]
            .filter(Boolean)
            .join(", ")}
        </span>
        <ChevronRightIcon className="size-4 text-muted-foreground transition-transform duration-200 group-data-[state=open]:rotate-90" />
      </CollapsibleTrigger>
      <CollapsibleContent className="overflow-hidden data-[state=closed]:animate-collapsible-up data-[state=open]:animate-collapsible-down">
        <div className="space-y-4 px-1 pt-4 pb-1">
          <p className="text-[13px] text-muted-foreground">
            The agent gets the same access you have, limited by the permissions above.
          </p>
          {datasources.length ? (
            <AccessList
              icon={DatabaseIcon}
              title="Datasources"
              items={datasources.map((d) => ({
                key: `${d.type}/${d.name}`,
                name: d.name,
                meta: d.type,
                description: d.description,
              }))}
            />
          ) : null}
          {workflows.length ? (
            <AccessList
              icon={WorkflowIcon}
              title="Workflows"
              items={workflows.map((w) => ({ key: w.id, name: w.name, meta: w.id }))}
            />
          ) : null}
        </div>
      </CollapsibleContent>
    </Collapsible>
  );
}

function AccessList({
  icon: Icon,
  title,
  items,
}: {
  icon: typeof DatabaseIcon;
  title: string;
  items: { key: string; name: string; meta: string; description?: string }[];
}) {
  return (
    <div>
      <h3 className="flex items-center gap-1.5 text-[13px] font-medium text-muted-foreground">
        <Icon className="size-3.5" aria-hidden />
        {title}
      </h3>
      <ul className="mt-2 space-y-1.5">
        {items.map((item) => (
          <li key={item.key} className="flex items-baseline gap-2 text-sm">
            <span className="min-w-0 truncate font-medium">{item.name}</span>
            {item.description ? (
              <span className="min-w-0 truncate text-[13px] text-muted-foreground">
                {item.description}
              </span>
            ) : null}
            <span className="ml-auto shrink-0 text-[13px] text-muted-foreground">{item.meta}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}
