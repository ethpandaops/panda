import { Link } from "@tanstack/react-router";
import { CheckIcon, CopyIcon } from "lucide-react";
import { Fragment, useEffect, useRef, useState } from "react";
import { toast } from "sonner";
import { loginUrl } from "@/lib/api";
import { useInfo, useSession } from "@/lib/queries";

export function HomePage() {
  const session = useSession();
  const info = useInfo();
  const signinError = new URLSearchParams(window.location.search).get("signin_error");
  const message = info.data ? `Follow the steps at ${info.data.connect_md_url}` : null;

  return (
    <div className="fixed inset-0 z-50 flex flex-col overflow-auto bg-[#eef3f8] text-[#0b1a27]">
      <div className="flex justify-end gap-6 p-5 text-[15px] sm:p-8">
        {session.data ? (
          <Link to="/connections" className="underline-offset-4 hover:underline">
            Your agents
          </Link>
        ) : session.isPending ? null : (
          <a href={loginUrl("/connections")} className="underline-offset-4 hover:underline">
            Sign in
          </a>
        )}
      </div>

      <main className="flex flex-1 flex-col items-center justify-center px-6 pb-20">
        {signinError && !session.data ? (
          <p
            role="alert"
            className="mb-8 max-w-md rounded-lg border-2 border-[#b42318] bg-white px-4 py-3 text-[15px] text-[#b42318]"
          >
            {signinError === "denied"
              ? "Sign-in was refused: your GitHub account isn't in an organisation that has panda access."
              : "Sign-in didn't complete. Try again."}
          </p>
        ) : null}

        <div className="flex w-full max-w-4xl flex-col items-center gap-6 md:flex-row md:items-center md:gap-10">
          <img
            src="/panda-512.png"
            alt="panda"
            draggable={false}
            className="w-44 shrink-0 select-none md:w-64"
          />
          <div className="relative w-full rounded-2xl border-2 border-[#0b1a27] bg-white p-6 shadow-[6px_6px_0_#0b1a27] sm:p-7">
            <span
              aria-hidden
              className="absolute -top-[11px] left-1/2 size-5 -translate-x-1/2 rotate-45 border-t-2 border-l-2 border-[#0b1a27] bg-white md:top-1/2 md:-left-[11px] md:-translate-x-0 md:-translate-y-1/2 md:-rotate-45"
            />
            <p className="text-[19px] leading-7 font-semibold text-balance">
              I'm not an AI agent. I give yours access to ethPandaOps data.
            </p>
            <p className="mt-1 text-[16px] leading-6 text-[#556576]">Send this to your agent:</p>
            {message ? (
              <p className="mt-4 font-mono text-[17px] leading-7">
                {message.split(/(?<=\/)/).map((part, i) => (
                  <Fragment key={i}>
                    {part}
                    <wbr />
                  </Fragment>
                ))}
              </p>
            ) : info.isError ? (
              <p className="mt-4 text-[15px] text-[#556576]">
                Couldn't load the connection details. Reload the page to try again.
              </p>
            ) : (
              <div className="mt-4 h-7 w-full animate-pulse rounded bg-[#eef3f8]" />
            )}
            {message ? (
              <div className="mt-5">
                <CopyButton value={message} />
              </div>
            ) : null}
          </div>
        </div>
      </main>
    </div>
  );
}

function CopyButton({ value }: { value: string }) {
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

  return (
    <button
      type="button"
      onClick={copy}
      className="inline-flex h-10 items-center gap-2 rounded-lg border-2 border-[#0b1a27] bg-[#4d9fd7] px-4 text-[15px] font-semibold text-white transition-transform outline-none focus-visible:ring-[3px] focus-visible:ring-[#4d9fd7]/50 active:translate-y-px"
    >
      {copied ? <CheckIcon className="size-4" /> : <CopyIcon className="size-4" />}
      {copied ? "Copied" : "Copy"}
    </button>
  );
}
