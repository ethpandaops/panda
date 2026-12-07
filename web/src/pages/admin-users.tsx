import { getRouteApi } from "@tanstack/react-router";
import { AdminGate, AdminNav } from "@/components/admin";
import { UsersTable } from "@/components/admin-tables";
import { PageHeader } from "@/components/page-header";
import { Skeleton } from "@/components/ui/skeleton";
import { listSearch, tableState } from "@/lib/table-state";

const route = getRouteApi("/admin/users");

export function AdminUsersPage() {
  return (
    <AdminGate fallback={<ListSkeleton />}>
      <Users />
    </AdminGate>
  );
}

function Users() {
  const search = route.useSearch();
  const navigate = route.useNavigate();
  return (
    <div>
      <PageHeader title="Admin" description="Everyone who has signed in to panda." />
      <AdminNav />
      <section className="overflow-hidden rounded-md border bg-card">
        <UsersTable
          state={tableState(search, "calls_7d")}
          onStateChange={(s) => void navigate({ search: listSearch(s), replace: true })}
        />
      </section>
    </div>
  );
}

export function ListSkeleton() {
  return (
    <>
      <PageHeader title="Admin" />
      <AdminNav />
      <Skeleton className="h-96 w-full" />
    </>
  );
}
