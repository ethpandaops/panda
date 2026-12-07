import { Badge } from "@/components/ui/badge";
import type { Permissions } from "@/lib/api";
import { permissionSummary } from "@/lib/permissions";

export function PermissionChips({ permissions }: { permissions: Permissions }) {
  const summary = permissionSummary(permissions);
  if (summary.length === 0) {
    return <span className="text-sm text-muted-foreground">None</span>;
  }
  return (
    <span className="inline-flex flex-wrap gap-1.5">
      {summary.map((p) => (
        <Badge
          key={p}
          variant="outline"
          className="h-6 rounded-md bg-secondary/60 px-2 font-medium text-foreground/80"
        >
          {p}
        </Badge>
      ))}
    </span>
  );
}
