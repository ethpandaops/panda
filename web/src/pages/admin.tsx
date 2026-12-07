import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import {
  AdminGate,
  AdminNav,
  AgentLink,
  DailyChart,
  EmptyRow,
  Forbidden,
  NumCell,
  NumHead,
  OperationsTable,
  Section,
  StatGrid,
  When,
} from "@/components/admin";
import { AuditEventList } from "@/components/audit-events";
import { PageHeader } from "@/components/page-header";
import { ErrorState } from "@/components/states";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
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

  const { totals, products, operations } = usage.data;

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

      <Section title="Agents">
        {products.length === 0 ? (
          <EmptyRow>No agents have connected yet.</EmptyRow>
        ) : (
          <Table>
            <TableHeader>
              <TableRow className="hover:bg-transparent">
                <TableHead className="h-10 pl-5">Agent</TableHead>
                <NumHead wide>Connections</NumHead>
                <NumHead wide>Users</NumHead>
                <NumHead wide>Active (7d)</NumHead>
                <NumHead>Calls (7d)</NumHead>
                <NumHead wide>Errors (7d)</NumHead>
                <NumHead wide>Denied (7d)</NumHead>
                <TableHead className="h-10 pr-5 text-right">Last seen</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {products.map((p) => (
                <TableRow key={p.product} className="relative h-14 hover:bg-muted/30">
                  <TableCell className="pl-5">
                    <AgentLink product={p.product} overlay />
                  </TableCell>
                  <NumCell wide value={p.connections} />
                  <NumCell wide value={p.users} />
                  <NumCell wide value={p.active_users_7d} />
                  <NumCell value={p.calls_7d} />
                  <NumCell wide value={p.errors_7d} tone="destructive" />
                  <NumCell wide value={p.denied_7d} tone="warning" />
                  <TableCell className="pr-5 text-right text-muted-foreground">
                    <When at={p.last_seen_at} />
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </Section>

      <Section title="Top operations" aside="Last 7 days">
        <OperationsTable operations={operations} limit={10} />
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
