import type { Permission } from "@/lib/api";

export const PERMISSIONS: { id: Permission; label: string; short: string; description: string }[] =
  [
    {
      id: "read",
      label: "Read data",
      short: "Read",
      description:
        "Query ClickHouse, Prometheus and the explorers, and read docs and workflow status.",
    },
    {
      id: "trigger",
      label: "Start workflows",
      short: "Workflows",
      description: "Start the GitHub workflows you are allowed to run.",
    },
  ];

export function sortPermissions(perms: Permission[]) {
  return PERMISSIONS.map((p) => p.id).filter((id) => perms.includes(id));
}
