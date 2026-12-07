import {
  ActivityIcon,
  PlugIcon,
  SlidersHorizontalIcon,
  UnplugIcon,
  type LucideIcon,
} from "lucide-react";
import { AgentLink, OutcomeBadge, PersonLink, RevokeReason } from "@/components/admin";
import { PermissionChips } from "@/components/permission-chips";
import type { AuditEvent } from "@/lib/api";
import { formatDateTime, relativeTime } from "@/lib/format";

const kindIcons: Record<AuditEvent["kind"], LucideIcon> = {
  call: ActivityIcon,
  connected: PlugIcon,
  permissions_changed: SlidersHorizontalIcon,
  revoked: UnplugIcon,
};

function Description({ event }: { event: AuditEvent }) {
  switch (event.kind) {
    case "call":
      return (
        <>
          <span>Called</span>
          <code className="rounded bg-muted px-1.5 py-0.5 font-mono text-[12.5px]">
            {event.operation}
          </code>
          <OutcomeBadge outcome={event.outcome} />
        </>
      );
    case "connected":
      return (
        <>
          <span>Connected with</span>
          {event.detail.permissions ? (
            <PermissionChips permissions={event.detail.permissions} />
          ) : null}
        </>
      );
    case "permissions_changed":
      return (
        <>
          <span>Permissions changed to</span>
          {event.detail.permissions ? (
            <PermissionChips permissions={event.detail.permissions} />
          ) : null}
        </>
      );
    case "revoked":
      return (
        <span>
          <RevokeReason reason={event.detail.reason ?? ""} />
        </span>
      );
  }
}

export function AuditEventList({
  events,
  omit,
}: {
  events: AuditEvent[];
  omit?: "person" | "agent";
}) {
  return (
    <ol className="divide-y">
      {events.map((e) => {
        const Icon = kindIcons[e.kind];
        return (
          <li key={e.id} className="flex items-start gap-3.5 px-5 py-3.5">
            <span className="mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-md bg-muted text-muted-foreground">
              <Icon className="size-3.5" aria-hidden />
            </span>
            <div className="min-w-0 flex-1">
              <div className="flex min-h-7 flex-wrap items-center gap-x-2 gap-y-1 text-sm">
                <Description event={e} />
              </div>
              <div className="mt-1.5 flex flex-wrap items-center gap-x-4 gap-y-1.5 text-[13px] text-muted-foreground">
                {omit === "person" ? null : <PersonLink person={e} compact />}
                {omit === "agent" ? null : (
                  <AgentLink product={e.product} name={e.agent_name} compact />
                )}
              </div>
            </div>
            <time
              dateTime={e.at}
              title={formatDateTime(e.at)}
              className="mt-1 shrink-0 text-[13px] text-muted-foreground tabular-nums"
            >
              {relativeTime(e.at)}
            </time>
          </li>
        );
      })}
    </ol>
  );
}
