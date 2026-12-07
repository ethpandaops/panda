import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  AdminGate,
  AdminNav,
  DailyChart,
  EmptyRow,
  Forbidden,
  Section,
  StatGrid,
} from "@/components/admin";
import { AgentsTable, OperationsTable } from "@/components/admin-tables";
import { AuditEventList } from "@/components/audit-events";
import type { TableState } from "@/components/data-table";
import { PageHeader } from "@/components/page-header";
import { ErrorState } from "@/components/states";
import { Skeleton } from "@/components/ui/skeleton";
import { api, ApiError, queryKeys } from "@/lib/api";
import { formatDateTime, relativeTime } from "@/lib/format";

export function AdminPage() {
  return (
    <AdminGate fallback={<AdminSkeleton />}>
      <Overview />
    </AdminGate>
  );
}

const RECENT = 8;

const TOP_AGENTS: TableState = {
  search: "",
  sorting: [{ id: "calls_7d", desc: true }],
  pagination: { pageIndex: 0, pageSize: 5 },
};

function Overview() {
  const usage = useQuery({ queryKey: queryKeys.usage, queryFn: api.usage });
  const recent = useQuery({
    queryKey: queryKeys.audit({}, RECENT),
    queryFn: () => api.auditEvents({}, undefined, RECENT),
  });

  if (usage.isPending) return <AdminSkeleton />;
  if (usage.isError) {
    if (usage.error instanceof ApiError && usage.error.status === 403) return <Forbidden />;
    return (
      <>
        <PageHeader title="Admin" />
        <AdminNav />
        <ErrorState
          title="Couldn't load usage"
          error={usage.error}
          onRetry={() => void usage.refetch()}
        />
      </>
    );
  }

  const { totals, operations } = usage.data;

  return (
    <div>
      <PageHeader
        title="Admin"
        description={
          <>
            Hosted panda usage. Updated{" "}
            <time
              dateTime={usage.data.generated_at}
              title={formatDateTime(usage.data.generated_at)}
            >
              {relativeTime(usage.data.generated_at)}
            </time>
            .
          </>
        }
      />
      <AdminNav />

      <StatGrid
        stats={[
          { label: "Connected users", value: totals.users },
          { label: "Active users (7d)", value: totals.active_users_7d },
          { label: "Connections", value: totals.connections },
          { label: "Calls (7d)", value: totals.calls_7d },
        ]}
      />

      <Section title="Daily calls by agent" aside="Last 30 days">
        <DailyChart daily={usage.data.daily} generatedAt={usage.data.generated_at} />
      </Section>

      <Section
        title="Top agents"
        aside={
          <Link to="/admin/agents" className="font-medium text-foreground hover:underline">
            View all agents
          </Link>
        }
      >
        <AgentsTable state={TOP_AGENTS} onStateChange={() => undefined} compact />
      </Section>

      <Section title="Top operations" aside="Last 7 days">
        <OperationsTable operations={operations} />
      </Section>

      <Section
        title="Recent activity"
        aside={
          <Link to="/admin/audit" className="font-medium text-foreground hover:underline">
            View audit log
          </Link>
        }
      >
        {recent.isPending ? (
          <Skeleton className="m-5 h-40" />
        ) : recent.isError ? (
          <EmptyRow>Couldn't load recent activity.</EmptyRow>
        ) : recent.data.events.length === 0 ? (
          <EmptyRow>Nothing has happened yet.</EmptyRow>
        ) : (
          <AuditEventList events={recent.data.events} />
        )}
      </Section>
    </div>
  );
}

export function AdminSkeleton() {
  return (
    <>
      <PageHeader title="Admin" />
      <AdminNav />
      <Skeleton className="h-[86px] w-full" />
      <Skeleton className="mt-6 h-[320px] w-full" />
      <Skeleton className="mt-6 h-64 w-full" />
    </>
  );
}
