import type { Access, Permissions } from "@/lib/api";
import { plural } from "@/lib/format";

export const NODES = "ethnode";
export const CLUSTERS = "clusters";
const ACTION_FEATURES = ["faucet", "uploads"];

export function hasData(access: Access) {
  return access.datasources.length > 0 || access.features.includes(NODES);
}

export function withoutAllData(value: Permissions, access: Access): Permissions {
  return {
    ...value,
    all_data: false,
    datasources: access.datasources.map((d) => d.id),
    features: access.features.includes(NODES)
      ? [...new Set([...value.features, NODES])]
      : value.features,
  };
}

export function normalizePermissions(value: Permissions, access: Access): Permissions {
  const allData = value.all_data && hasData(access);
  return {
    all_data: allData,
    datasources: allData
      ? []
      : access.datasources.map((d) => d.id).filter((id) => value.datasources.includes(id)),
    workflows: access.workflows.map((w) => w.id).filter((id) => value.workflows.includes(id)),
    features: access.features.filter((f) => (allData && f === NODES) || value.features.includes(f)),
  };
}

export function hasAnyPermission(value: Permissions) {
  return (
    value.all_data ||
    value.datasources.length > 0 ||
    value.workflows.length > 0 ||
    value.features.length > 0
  );
}

export function samePermissions(a: Permissions, b: Permissions) {
  return JSON.stringify(a) === JSON.stringify(b);
}

export function permissionSummary(value: Permissions) {
  const items: string[] = [];
  if (value.all_data) items.push("All data");
  else if (value.datasources.length > 0) items.push(plural(value.datasources.length, "datasource"));
  if (!value.all_data && value.features.includes(NODES)) items.push("Nodes");
  if (value.features.includes(CLUSTERS)) items.push("kubectl and SSH");
  const actions =
    value.workflows.length + value.features.filter((f) => ACTION_FEATURES.includes(f)).length;
  if (actions > 0) items.push(plural(actions, "action"));
  return items;
}
