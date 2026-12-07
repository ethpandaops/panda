import type { QueryClient } from "@tanstack/react-query";
import {
  createRootRouteWithContext,
  createRoute,
  createRouter,
  lazyRouteComponent,
} from "@tanstack/react-router";
import { z } from "zod";
import { RootLayout } from "@/components/root-layout";
import { auditFilterSchema } from "@/lib/api";
import { listSearchSchema } from "@/lib/table-state";
import { ConsentPage } from "@/pages/consent";
import { ConnectionsPage } from "@/pages/connections";
import { DevicePage } from "@/pages/device";
import { HomePage } from "@/pages/home";
import { NotFoundPage } from "@/pages/not-found";

const rootRoute = createRootRouteWithContext<{ queryClient: QueryClient }>()({
  component: RootLayout,
  notFoundComponent: NotFoundPage,
  head: () => ({ meta: [{ title: "panda" }] }),
});

const title = (page: string) => () => ({ meta: [{ title: `${page} – panda` }] });

const homeRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/",
  component: HomePage,
});

const connectionsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/connections",
  component: ConnectionsPage,
  head: title("Connections"),
});

const consentRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/consent/$requestId",
  component: ConsentPage,
  head: title("Authorize agent"),
});

const deviceRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/device",
  validateSearch: z.object({ user_code: z.string().optional() }),
  component: DevicePage,
  head: title("Connect a device"),
});

const adminRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/admin",
  component: lazyRouteComponent(() => import("@/pages/admin"), "AdminPage"),
  head: title("Admin"),
});

const adminUsersRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/admin/users",
  validateSearch: listSearchSchema,
  component: lazyRouteComponent(() => import("@/pages/admin-users"), "AdminUsersPage"),
  head: title("Users"),
});

const adminUserRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/admin/users/$principal",
  component: lazyRouteComponent(() => import("@/pages/admin-detail"), "AdminUserPage"),
  head: title("User"),
});

const adminAgentsRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/admin/agents",
  validateSearch: listSearchSchema,
  component: lazyRouteComponent(() => import("@/pages/admin-agents"), "AdminAgentsPage"),
  head: title("Agents"),
});

const adminAgentRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/admin/agents/$product",
  component: lazyRouteComponent(() => import("@/pages/admin-detail"), "AdminAgentPage"),
  head: title("Agent"),
});

const adminAuditRoute = createRoute({
  getParentRoute: () => rootRoute,
  path: "/admin/audit",
  validateSearch: auditFilterSchema,
  component: lazyRouteComponent(() => import("@/pages/admin-audit"), "AdminAuditPage"),
  head: title("Audit log"),
});

const routeTree = rootRoute.addChildren([
  homeRoute,
  connectionsRoute,
  consentRoute,
  deviceRoute,
  adminRoute,
  adminUsersRoute,
  adminUserRoute,
  adminAgentsRoute,
  adminAgentRoute,
  adminAuditRoute,
]);

export function createAppRouter(queryClient: QueryClient) {
  return createRouter({
    routeTree,
    context: { queryClient },
    defaultPreload: "intent",
    scrollRestoration: true,
  });
}

declare module "@tanstack/react-router" {
  interface Register {
    router: ReturnType<typeof createAppRouter>;
  }
}
