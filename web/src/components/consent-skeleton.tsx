import { ConsentShell } from "@/components/consent-panel";
import { Skeleton } from "@/components/ui/skeleton";

export function ConsentSkeleton() {
  return (
    <ConsentShell>
      <div className="flex flex-col items-center" aria-busy>
        <div className="flex items-center gap-3">
          <Skeleton className="size-12 rounded-lg" />
          <Skeleton className="h-1 w-8" />
          <Skeleton className="size-12 rounded-lg" />
        </div>
        <Skeleton className="mt-6 h-6 w-64" />
        <Skeleton className="mt-3 h-4 w-40" />
      </div>
      <Skeleton className="mt-7 h-20 w-full rounded-lg" />
      <Skeleton className="mt-7 h-4 w-12" />
      <Skeleton className="mt-3 h-48 w-full rounded-lg" />
      <Skeleton className="mt-6 h-4 w-16" />
      <Skeleton className="mt-3 h-24 w-full rounded-lg" />
      <div className="mt-8 grid grid-cols-2 gap-3">
        <Skeleton className="h-10 rounded-md" />
        <Skeleton className="h-10 rounded-md" />
      </div>
    </ConsentShell>
  );
}
