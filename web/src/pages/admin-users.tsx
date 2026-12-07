import { useQuery } from "@tanstack/react-query";
import {
  AdminGate,
  AdminNav,
  EmptyRow,
  Forbidden,
  NumCell,
  NumHead,
  PersonLink,
  When,
} from "@/components/admin";
import { AgentAvatar } from "@/components/agent-avatar";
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
import { plural } from "@/lib/format";

export function AdminUsersPage() {
  return (
    <AdminGate fallback={<UsersSkeleton />}>
      <Users />
    </AdminGate>
  );
}

function Users() {
  const users = useQuery({ queryKey: queryKeys.adminUsers, queryFn: api.adminUsers });

  if (users.isPending) return <UsersSkeleton />;
  if (users.isError) {
    if (users.error instanceof ApiError && users.error.status === 403) return <Forbidden />;
    return (
      <>
        <PageHeader title="Admin" />
        <AdminNav />
        <ErrorState
          title="Couldn't load users"
          error={users.error}
          onRetry={() => void users.refetch()}
        />
      </>
    );
  }

  const list = users.data.users;

  return (
    <div>
      <PageHeader
        title="Admin"
        description={`${plural(list.length, "person", "people")} have signed in to panda.`}
      />
      <AdminNav />

      <section className="overflow-hidden rounded-md border bg-card">
        {list.length === 0 ? (
          <EmptyRow>Nobody has signed in yet.</EmptyRow>
        ) : (
          <Table>
            <TableHeader>
              <TableRow className="hover:bg-transparent">
                <TableHead className="h-10 pl-5">Person</TableHead>
                <TableHead className="hidden h-10 md:table-cell">Agents</TableHead>
                <NumHead wide>Connections</NumHead>
                <NumHead>Calls (7d)</NumHead>
                <NumHead wide>Errors (7d)</NumHead>
                <NumHead wide>Denied (7d)</NumHead>
                <TableHead className="h-10 pr-5 text-right">Last seen</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {list.map((u) => (
                <TableRow key={u.principal} className="relative h-14 hover:bg-muted/30">
                  <TableCell className="max-w-64 pl-5">
                    <div className="flex min-w-0 items-center gap-2">
                      <PersonLink person={u} overlay />
                      {u.name && u.name !== u.username ? (
                        <span className="hidden truncate text-muted-foreground lg:inline">
                          {u.name}
                        </span>
                      ) : null}
                    </div>
                  </TableCell>
                  <TableCell className="hidden md:table-cell">
                    {u.products.length === 0 ? (
                      <span className="text-muted-foreground">None</span>
                    ) : (
                      <span
                        className="flex items-center -space-x-1.5"
                        title={u.products.join(", ")}
                      >
                        {u.products.map((p) => (
                          <AgentAvatar
                            key={p}
                            agent={{ name: p, product: p }}
                            size="sm"
                            className="ring-2 ring-card"
                          />
                        ))}
                      </span>
                    )}
                  </TableCell>
                  <NumCell wide value={u.connections} />
                  <NumCell value={u.calls_7d} />
                  <NumCell wide value={u.errors_7d} tone="destructive" />
                  <NumCell wide value={u.denied_7d} tone="warning" />
                  <TableCell className="pr-5 text-right text-muted-foreground">
                    <When at={u.last_seen_at} />
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </section>
    </div>
  );
}

function UsersSkeleton() {
  return (
    <>
      <PageHeader title="Admin" />
      <AdminNav />
      <Skeleton className="h-80 w-full" />
    </>
  );
}
