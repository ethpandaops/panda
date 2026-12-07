import { useQuery } from "@tanstack/react-query";
import { getRouteApi, Link } from "@tanstack/react-router";
import { SearchXIcon } from "lucide-react";
import type { ReactNode } from "react";
import {
  AdminGate,
  Breadcrumb,
  ConnectionsTable,
  DailyChart,
  EmptyRow,
  Forbidden,
  OperationsTable,
  Section,
  StatGrid,
  type StatItem,
} from "@/components/admin";
import { AgentAvatar } from "@/components/agent-avatar";
import { AuditEventList } from "@/components/audit-events";
import { ErrorState, PageState } from "@/components/states";
import { Button } from "@/components/ui/button";
import { Skeleton } from "@/components/ui/skeleton";
import { UserAvatar } from "@/components/user-avatar";
import {
  api,
  ApiError,
  queryKeys,
  type AdminConnection,
  type AuditFilter,
  type DailyUsage,
  type OperationUsage,
} from "@/lib/api";
import { formatDate, relativeTime } from "@/lib/format";

const userRoute = getRouteApi("/admin/users/$principal");
const agentRoute = getRouteApi("/admin/agents/$product");

export function AdminUserPage() {
  const { principal } = userRoute.useParams();
  return (
    <AdminGate fallback={<DetailSkeleton />}>
      <UserDetail principal={principal} />
    </AdminGate>
  );
}

export function AdminAgentPage() {
  const { product } = agentRoute.useParams();
  return (
    <AdminGate fallback={<DetailSkeleton />}>
      <AgentDetail product={product} />
    </AdminGate>
  );
}

function UserDetail({ principal }: { principal: string }) {
  const detail = useQuery({
    queryKey: queryKeys.adminUser(principal),
    queryFn: () => api.adminUser(principal),
  });

  if (detail.isPending) return <DetailSkeleton />;
  if (detail.isError) {
    return <DetailError error={detail.error} what="person" onRetry={() => void detail.refetch()} />;
  }

  const { user } = detail.data;
  return (
    <DetailBody
      crumb={<Link to="/admin/users">Users</Link>}
      icon={<UserAvatar session={user} className="size-12 text-base" />}
      title={user.name || user.username}
      subtitle={
        <>
          {user.username} · signed in since {formatDate(user.created_at)}
          {user.last_seen_at ? <> · last active {relativeTime(user.last_seen_at)}</> : null}
        </>
      }
      stats={[
        { label: "Connections", value: user.connections },
        { label: "Calls (7d)", value: user.calls_7d },
        { label: "Errors (7d)", value: user.errors_7d, tone: "destructive" },
        { label: "Denied (7d)", value: user.denied_7d, tone: "warning" },
      ]}
      chartTitle="Daily calls by agent"
      connectionsBy="agent"
      filter={{ principal }}
      data={detail.data}
    />
  );
}

function AgentDetail({ product }: { product: string }) {
  const detail = useQuery({
    queryKey: queryKeys.adminAgent(product),
    queryFn: () => api.adminAgent(product),
  });

  if (detail.isPending) return <DetailSkeleton />;
  if (detail.isError) {
    return <DetailError error={detail.error} what="agent" onRetry={() => void detail.refetch()} />;
  }

  const { agent } = detail.data;
  return (
    <DetailBody
      crumb={<Link to="/admin">Agents</Link>}
      icon={<AgentAvatar agent={{ name: agent.product, product: agent.product }} size="lg" />}
      title={agent.product}
      subtitle={
        <>
          Connections whose agent reports this name ·{" "}
          {agent.users === 1 ? "1 person" : `${agent.users} people`} connected
          {agent.last_seen_at ? <> · last active {relativeTime(agent.last_seen_at)}</> : null}
        </>
      }
      stats={[
        { label: "Active users (7d)", value: agent.active_users_7d },
        { label: "Connections", value: agent.connections },
        { label: "Calls (7d)", value: agent.calls_7d },
        { label: "Errors (7d)", value: agent.errors_7d, tone: "destructive" },
      ]}
      chartTitle="Daily calls"
      connectionsBy="person"
      filter={{ product }}
      data={detail.data}
    />
  );
}

const RECENT = 10;

function DetailBody({
  crumb,
  icon,
  title,
  subtitle,
  stats,
  chartTitle,
  connectionsBy,
  filter,
  data,
}: {
  crumb: ReactNode;
  icon: ReactNode;
  title: string;
  subtitle: ReactNode;
  stats: StatItem[];
  chartTitle: string;
  connectionsBy: "person" | "agent";
  filter: AuditFilter;
  data: {
    generated_at: string;
    connections: AdminConnection[];
    daily: DailyUsage;
    operations: OperationUsage[];
  };
}) {
  const recent = useQuery({
    queryKey: queryKeys.audit(filter, RECENT),
    queryFn: () => api.auditEvents(filter, undefined, RECENT),
  });

  return (
    <div>
      <Breadcrumb>
        <span className="hover:text-foreground [&>a]:outline-none [&>a]:hover:underline">
          {crumb}
        </span>
      </Breadcrumb>
      <div className="mb-8 flex items-center gap-4">
        {icon}
        <div className="min-w-0">
          <h1 className="truncate text-[28px] leading-9 font-semibold tracking-[-0.015em]">
            {title}
          </h1>
          <p className="text-[15px] leading-6 text-muted-foreground">{subtitle}</p>
        </div>
      </div>

      <StatGrid stats={stats} />

      <Section title={chartTitle} aside="Last 30 days">
        <DailyChart daily={data.daily} generatedAt={data.generated_at} />
      </Section>

      <Section title="Connections">
        <ConnectionsTable connections={data.connections} by={connectionsBy} />
      </Section>

      <Section title="Operations" aside="Last 7 days">
        <OperationsTable operations={data.operations} />
      </Section>

      <Section
        title="Recent activity"
        aside={
          <Link
            to="/admin/audit"
            search={filter}
            className="font-medium text-foreground hover:underline"
          >
            View all
          </Link>
        }
      >
        {recent.isPending ? (
          <Skeleton className="m-5 h-40" />
        ) : recent.isError ? (
          <EmptyRow>Couldn't load recent activity.</EmptyRow>
        ) : recent.data.events.length === 0 ? (
          <EmptyRow>No activity in the last 90 days.</EmptyRow>
        ) : (
          <AuditEventList
            events={recent.data.events}
            omit={connectionsBy === "agent" ? "person" : "agent"}
          />
        )}
      </Section>
    </div>
  );
}

function DetailError({
  error,
  what,
  onRetry,
}: {
  error: Error;
  what: string;
  onRetry: () => void;
}) {
  if (error instanceof ApiError && error.status === 403) return <Forbidden />;
  if (error instanceof ApiError && error.status === 404) {
    return (
      <PageState
        icon={SearchXIcon}
        title={`No such ${what}`}
        description={`Nobody has connected that ${what} to panda.`}
      >
        <Button asChild variant="outline" size="sm">
          <Link to="/admin">Back to admin</Link>
        </Button>
      </PageState>
    );
  }
  return <ErrorState title={`Couldn't load this ${what}`} error={error} onRetry={onRetry} />;
}

function DetailSkeleton() {
  return (
    <>
      <Skeleton className="mb-3 h-5 w-20" />
      <div className="mb-8 flex items-center gap-4">
        <Skeleton className="size-12 rounded-lg" />
        <div className="space-y-2">
          <Skeleton className="h-8 w-48" />
          <Skeleton className="h-5 w-72" />
        </div>
      </div>
      <Skeleton className="h-[86px] w-full" />
      <Skeleton className="mt-6 h-[300px] w-full" />
    </>
  );
}
