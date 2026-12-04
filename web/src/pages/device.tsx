import { useMutation, useQuery } from "@tanstack/react-query";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { REGEXP_ONLY_DIGITS_AND_CHARS } from "input-otp";
import { CheckIcon, XIcon } from "lucide-react";
import { useState } from "react";
import { toast } from "sonner";
import { ConsentPanel, ConsentShell, type Decision } from "@/components/consent-panel";
import { ConsentSkeleton } from "@/components/consent-skeleton";
import { PandaMark } from "@/components/wordmark";
import { RequireSession } from "@/components/require-session";
import { ErrorState, PageState } from "@/components/states";
import { Button } from "@/components/ui/button";
import {
  InputOTP,
  InputOTPGroup,
  InputOTPSeparator,
  InputOTPSlot,
} from "@/components/ui/input-otp";
import { api, ApiError, queryKeys, type Permissions, type Session } from "@/lib/api";
import { cn } from "@/lib/utils";

const CODE_LENGTH = 8;

function normalizeCode(raw: string) {
  return raw
    .toUpperCase()
    .replace(/[^A-Z0-9]/g, "")
    .slice(0, CODE_LENGTH);
}

function formatCode(raw: string) {
  const code = normalizeCode(raw);
  return code.length > 4 ? `${code.slice(0, 4)}-${code.slice(4)}` : code;
}

export function DevicePage() {
  const search = useSearch({ from: "/device" });
  const userCode = search.user_code ? formatCode(search.user_code) : "";

  return (
    <RequireSession fallback={<ConsentSkeleton />}>
      {(session) =>
        userCode.length === CODE_LENGTH + 1 ? (
          <DeviceRequest key={userCode} userCode={userCode} session={session} />
        ) : (
          <CodeEntry initial={userCode} />
        )
      }
    </RequireSession>
  );
}

function CodeEntry({ initial = "", error: errorMessage }: { initial?: string; error?: string }) {
  const navigate = useNavigate();
  const [value, setValue] = useState(normalizeCode(initial));
  const complete = value.length === CODE_LENGTH;
  const error = value === normalizeCode(initial) ? errorMessage : undefined;

  function submit(code: string) {
    if (code.length !== CODE_LENGTH) return;
    void navigate({ to: "/device", search: { user_code: formatCode(code) } });
  }

  return (
    <ConsentShell>
      <form
        className="flex flex-col items-center text-center"
        onSubmit={(e) => {
          e.preventDefault();
          submit(value);
        }}
      >
        <span className="flex size-12 items-center justify-center rounded-lg border bg-background">
          <PandaMark className="size-8" />
        </span>
        <h1 className="mt-6 text-[22px] leading-7 font-semibold">Connect an agent</h1>
        <p className="mt-2 text-sm text-balance text-muted-foreground">
          Enter the code your agent is showing.
        </p>
        <label htmlFor="user-code" className="sr-only">
          Device code
        </label>
        <InputOTP
          id="user-code"
          maxLength={CODE_LENGTH}
          value={value}
          onChange={(v) => setValue(normalizeCode(v))}
          onComplete={(v: string) => submit(normalizeCode(v))}
          pattern={REGEXP_ONLY_DIGITS_AND_CHARS}
          pasteTransformer={(text) => normalizeCode(text)}
          inputMode="text"
          autoComplete="one-time-code"
          autoCapitalize="characters"
          autoFocus
          aria-invalid={error ? true : undefined}
          containerClassName="mt-8 justify-center gap-2 sm:gap-3"
        >
          <InputOTPGroup>
            {[0, 1, 2, 3].map((i) => (
              <CodeSlot key={i} index={i} invalid={Boolean(error)} />
            ))}
          </InputOTPGroup>
          <InputOTPSeparator className="text-muted-foreground/70 [&_svg]:size-4" />
          <InputOTPGroup>
            {[4, 5, 6, 7].map((i) => (
              <CodeSlot key={i} index={i} invalid={Boolean(error)} />
            ))}
          </InputOTPGroup>
        </InputOTP>
        <p
          role={error ? "alert" : undefined}
          className={cn(
            "mt-4 min-h-5 text-[13px]",
            error ? "text-destructive" : "text-muted-foreground",
          )}
        >
          {error ?? "You can paste the whole code."}
        </p>
        <Button type="submit" size="lg" className="mt-5 w-full" disabled={!complete}>
          Continue
        </Button>
      </form>
    </ConsentShell>
  );
}

function CodeSlot({ index, invalid }: { index: number; invalid: boolean }) {
  return (
    <InputOTPSlot
      index={index}
      aria-invalid={invalid || undefined}
      className="h-12 w-9 bg-background font-mono text-lg font-medium uppercase first:rounded-l-md last:rounded-r-md data-[active=true]:ring-ring/25 sm:w-10"
    />
  );
}

type Outcome = { kind: "allowed"; agentWaiting: boolean } | { kind: "denied"; agentName: string };

function DeviceRequest({ userCode, session }: { userCode: string; session: Session }) {
  const request = useQuery({
    queryKey: queryKeys.device(userCode),
    queryFn: () => api.device(userCode),
    staleTime: Infinity,
    refetchOnWindowFocus: false,
  });
  const [outcome, setOutcome] = useState<Outcome | null>(null);
  const decide = useMutation({
    mutationFn: (vars: { decision: Decision; permissions: Permissions }) =>
      api.decideDevice(userCode, vars.decision, vars.permissions),
    onSuccess: (data, vars) => {
      setOutcome(
        vars.decision === "allow"
          ? { kind: "allowed", agentWaiting: data.agent_waiting }
          : { kind: "denied", agentName: request.data?.agent.name ?? "The agent" },
      );
    },
    onError: (err) => {
      toast.error("Couldn't send your decision", {
        description: err instanceof Error ? err.message : undefined,
      });
    },
  });

  if (outcome?.kind === "allowed") {
    return (
      <ConsentShell>
        <PageState
          icon={CheckIcon}
          tone="success"
          title="Connected"
          description={
            outcome.agentWaiting
              ? "Your agent has been notified."
              : "You can go back to your agent."
          }
          className="py-10"
        >
          <Button asChild variant="outline" size="sm">
            <Link to="/connections">Manage connections</Link>
          </Button>
        </PageState>
      </ConsentShell>
    );
  }
  if (outcome?.kind === "denied") {
    return (
      <ConsentShell>
        <PageState
          icon={XIcon}
          title="Request denied"
          description={`${outcome.agentName} was not given access. You can close this page.`}
          className="py-10"
        />
      </ConsentShell>
    );
  }

  if (request.isPending) return <ConsentSkeleton />;
  if (request.isError) {
    if (request.error instanceof ApiError && request.error.status === 404) {
      return (
        <CodeEntry
          initial={userCode}
          error="That code is invalid or has expired. Check it and try again."
        />
      );
    }
    return <ErrorState error={request.error} onRetry={() => void request.refetch()} />;
  }

  return (
    <ConsentPanel
      request={request.data}
      session={session}
      pending={decide.isPending ? (decide.variables?.decision ?? null) : null}
      onDecide={(decision, permissions) => decide.mutate({ decision, permissions })}
    />
  );
}
