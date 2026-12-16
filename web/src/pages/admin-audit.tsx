import { useInfiniteQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { XIcon } from "lucide-react";
import { AdminGate, AdminNav, EmptyRow, Forbidden } from "@/components/admin";
import { AuditEventList } from "@/components/audit-events";
import { PageHeader } from "@/components/page-header";
import { ErrorState } from "@/components/states";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { api, ApiError, queryKeys, type AuditEvent, type AuditFilter } from "@/lib/api";
import { cn } from "@/lib/utils";

const route = getRouteApi("/admin/audit");

export function AdminAuditPage() {
  return (
    <AdminGate fallback={<AuditSkeleton />}>
      <Audit />
    </AdminGate>
  );
}

const kinds: { value: AuditFilter["kind"]; label: string }[] = [
  { value: undefined, label: "All events" },
  { value: "call", label: "Calls" },
  { value: "connected", label: "Connected" },
  { value: "permissions_changed", label: "Permission changes" },
  { value: "revoked", label: "Revoked" },
];

const outcomes: { value: AuditFilter["outcome"]; label: string }[] = [
  { value: undefined, label: "Any outcome" },
  { value: "ok", label: "OK" },
  { value: "error", label: "Errors" },
  { value: "denied", label: "Denied" },
];

function Audit() {
  const filter = route.useSearch();
  const events = useInfiniteQuery({
    queryKey: queryKeys.audit(filter),
    queryFn: ({ pageParam }) => api.auditEvents(filter, pageParam),
    initialPageParam: undefined as number | undefined,
    getNextPageParam: (last) => last.next_before ?? undefined,
  });

  const list = events.data?.pages.flatMap((p) => p.events) ?? [];

  return (
    <div>
      <PageHeader
        title="Admin"
        description="Every connection change and every call agents make, kept for 90 days."
      />
      <AdminNav />

      <div className="mb-4 flex flex-col gap-3">
        <Segmented
          label="Event"
          options={kinds}
          value={filter.kind}
          onSearch={(kind) => ({
            ...filter,
            kind,
            outcome: kind === "call" ? filter.outcome : undefined,
          })}
        />
        {filter.kind === "call" ? (
          <Segmented
            label="Outcome"
            options={outcomes}
            value={filter.outcome}
            onSearch={(outcome) => ({ ...filter, outcome })}
          />
        ) : null}
        <ScopeChips filter={filter} events={list} />
      </div>

      <section className="overflow-hidden rounded-md border bg-card">
        {events.isPending ? (
          <Skeleton className="m-5 h-64" />
        ) : events.isError ? (
          events.error instanceof ApiError && events.error.status === 403 ? (
            <Forbidden />
          ) : (
            <ErrorState
              title="Couldn't load the audit log"
              error={events.error}
              onRetry={() => void events.refetch()}
            />
          )
        ) : list.length === 0 ? (
          <EmptyRow>No events match.</EmptyRow>
        ) : (
          <>
            <AuditEventList events={list} />
            {events.hasNextPage ? (
              <div className="border-t p-3 text-center">
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={events.isFetchingNextPage}
                  onClick={() => void events.fetchNextPage()}
                >
                  {events.isFetchingNextPage ? "Loading…" : "Load older events"}
                </Button>
              </div>
            ) : null}
          </>
        )}
      </section>
    </div>
  );
}

function Segmented<T extends string | undefined>({
  label,
  options,
  value,
  onSearch,
}: {
  label: string;
  options: { value: T; label: string }[];
  value: T;
  onSearch: (value: T) => AuditFilter;
}) {
  return (
    <div
      role="group"
      aria-label={label}
      className="inline-flex w-fit flex-wrap gap-1 rounded-lg bg-muted p-1"
    >
      {options.map((o) => (
        <Link
          key={o.label}
          to="/admin/audit"
          search={onSearch(o.value)}
          aria-current={o.value === value ? "true" : undefined}
          className={cn(
            "inline-flex h-7 items-center rounded-md px-2.5 text-[13px] font-medium text-muted-foreground transition-colors outline-none hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50",
            o.value === value && "bg-background text-foreground shadow-xs",
          )}
        >
          {o.label}
        </Link>
      ))}
    </div>
  );
}

function ScopeChips({ filter, events }: { filter: AuditFilter; events: AuditEvent[] }) {
  const chips: { key: keyof AuditFilter; label: string }[] = [];
  if (filter.principal) {
    const person = events.find((e) => e.principal === filter.principal);
    chips.push({ key: "principal", label: `Person: ${person?.username || filter.principal}` });
  }
  if (filter.product) chips.push({ key: "product", label: `Agent: ${filter.product}` });
  if (filter.connection) {
    const conn = events.find((e) => e.connection_id === filter.connection);
    chips.push({
      key: "connection",
      label: conn ? `Connection: ${conn.agent_name} for ${conn.username}` : "One connection",
    });
  }
  if (chips.length === 0) return null;

  return (
    <div className="flex flex-wrap gap-2">
      {chips.map((c) => (
        <Link
          key={c.key}
          to="/admin/audit"
          search={{ ...filter, [c.key]: undefined }}
          aria-label={`Remove filter ${c.label}`}
          className="inline-flex h-7 items-center gap-1.5 rounded-full border bg-card pr-2 pl-3 text-[13px] font-medium outline-none hover:bg-muted focus-visible:ring-[3px] focus-visible:ring-ring/50"
        >
          {c.label}
          <XIcon className="size-3.5 text-muted-foreground" aria-hidden />
        </Link>
      ))}
    </div>
  );
}

function AuditSkeleton() {
  return (
    <>
      <PageHeader title="Admin" />
      <AdminNav />
      <Skeleton className="mb-4 h-9 w-96" />
      <Skeleton className="h-96 w-full" />
    </>
  );
}
