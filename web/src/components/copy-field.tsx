import { CheckIcon, CopyIcon } from "lucide-react";
import { Fragment, useEffect, useRef, useState } from "react";
import { toast } from "sonner";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/utils";

function useCopy(value: string) {
  const [copied, setCopied] = useState(false);
  const timer = useRef<number | undefined>(undefined);

  useEffect(() => () => window.clearTimeout(timer.current), []);

  async function copy() {
    try {
      await navigator.clipboard.writeText(value);
      setCopied(true);
      window.clearTimeout(timer.current);
      timer.current = window.setTimeout(() => setCopied(false), 1600);
    } catch {
      toast.error("Couldn't copy. Select the text and copy it manually.");
    }
  }

  return { copied, copy };
}

export function CopyField({
  value,
  label,
  prominent,
  className,
}: {
  value: string;
  label: string;
  prominent?: boolean;
  className?: string;
}) {
  const { copied, copy } = useCopy(value);

  return (
    <div
      className={cn(
        "flex min-h-10 items-center gap-3 rounded-md border bg-card py-1 pr-1 pl-3",
        prominent && "min-h-14 pl-4",
        className,
      )}
    >
      <code
        className={cn(
          "min-w-0 flex-1 py-1 font-mono text-[13px] leading-5 break-words",
          prominent && "text-sm font-medium sm:text-[15px]",
        )}
      >
        {value.split(/(?<=\/)/).map((part, i) => (
          <Fragment key={i}>
            {part}
            <wbr />
          </Fragment>
        ))}
      </code>
      <Button
        type="button"
        variant={prominent ? "default" : "outline"}
        size="sm"
        onClick={copy}
        aria-label={label}
        className="shrink-0 max-sm:size-8 max-sm:px-0 sm:w-24 sm:px-3"
      >
        {copied ? <CheckIcon /> : <CopyIcon />}
        <span className="max-sm:sr-only">{copied ? "Copied" : "Copy"}</span>
      </Button>
    </div>
  );
}
