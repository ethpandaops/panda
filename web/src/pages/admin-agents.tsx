import { getRouteApi } from "@tanstack/react-router";
import { AdminGate, AdminNav } from "@/components/admin";
import { AgentsTable } from "@/components/admin-tables";
import { PageHeader } from "@/components/page-header";
import { listSearch, tableState } from "@/lib/table-state";
import { ListSkeleton } from "@/pages/admin-users";

const route = getRouteApi("/admin/agents");

export function AdminAgentsPage() {
  return (
    <AdminGate fallback={<ListSkeleton />}>
      <Agents />
    </AdminGate>
  );
}

function Agents() {
  const search = route.useSearch();
  const navigate = route.useNavigate();
  return (
    <div>
      <PageHeader
        title="Admin"
        description="Agents grouped by the name they report when they connect."
      />
      <AdminNav />
      <section className="overflow-hidden rounded-md border bg-card">
        <AgentsTable
          state={tableState(search, "calls_7d")}
          onStateChange={(s) => void navigate({ search: listSearch(s), replace: true })}
        />
      </section>
    </div>
  );
}
