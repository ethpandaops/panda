import type { CSSProperties } from "react";
import type { Agent } from "@/lib/api";
import { cn } from "@/lib/utils";

function hueFor(key: string) {
  let h = 0;
  for (const ch of key.toLowerCase()) h = (h * 31 + ch.charCodeAt(0)) % 360;
  return h;
}

const sizes = {
  xs: "size-5 rounded text-[10px]",
  sm: "size-7 rounded-md text-xs",
  md: "size-9 rounded-lg text-sm",
  lg: "size-12 rounded-lg text-lg",
};

export function AgentAvatar({
  agent,
  size = "md",
  className,
}: {
  agent: Pick<Agent, "name" | "product">;
  size?: keyof typeof sizes;
  className?: string;
}) {
  const key = agent.product && agent.product !== "Other" ? agent.product : agent.name;
  const letter = (agent.name.trim()[0] ?? "?").toUpperCase();
  return (
    <span
      aria-hidden
      style={{ "--h": hueFor(key) } as CSSProperties}
      className={cn(
        "inline-flex shrink-0 items-center justify-center font-semibold select-none",
        "bg-[oklch(0.95_0.035_var(--h))] text-[oklch(0.45_0.11_var(--h))] ring-1 ring-[oklch(0.45_0.11_var(--h)/0.12)] ring-inset",
        "dark:bg-[oklch(0.3_0.05_var(--h))] dark:text-[oklch(0.88_0.08_var(--h))] dark:ring-[oklch(0.88_0.08_var(--h)/0.1)]",
        sizes[size],
        className,
      )}
    >
      {letter}
    </span>
  );
}
