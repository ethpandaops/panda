import { cn } from "@/lib/utils";

export function PandaMark({ className }: { className?: string }) {
  return (
    <img
      src="/panda.png"
      alt=""
      aria-hidden
      draggable={false}
      className={cn("size-6 shrink-0 object-contain select-none", className)}
    />
  );
}

export function Wordmark({ className }: { className?: string }) {
  return (
    <span className={cn("inline-flex items-center gap-2", className)}>
      <PandaMark />
      <span className="text-[17px] leading-none font-semibold tracking-[-0.01em]">panda</span>
    </span>
  );
}
