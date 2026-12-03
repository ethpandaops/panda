import { HeadContent, Outlet } from "@tanstack/react-router";
import { AppHeader } from "@/components/app-header";

export function RootLayout() {
  return (
    <div className="flex min-h-dvh flex-col">
      <HeadContent />
      <a
        href="#main"
        className="sr-only z-50 rounded-md border bg-background px-3 py-2 text-sm focus:not-sr-only focus:fixed focus:top-3 focus:left-3 focus-visible:ring-[3px] focus-visible:ring-ring/50"
      >
        Skip to content
      </a>
      <AppHeader />
      <main
        id="main"
        className="mx-auto flex w-full max-w-5xl flex-1 flex-col px-4 py-10 sm:px-6 sm:py-14"
      >
        <Outlet />
      </main>
      <footer className="border-t">
        <div className="mx-auto flex h-14 max-w-5xl items-center justify-between gap-4 px-4 text-[13px] text-muted-foreground sm:px-6">
          <span>
            panda by{" "}
            <a
              href="https://ethpandaops.io"
              className="font-medium text-foreground/80 underline-offset-4 transition-colors hover:text-foreground hover:underline"
            >
              ethPandaOps
            </a>
          </span>
          <a
            href="https://github.com/ethpandaops/panda"
            className="underline-offset-4 transition-colors hover:text-foreground hover:underline"
          >
            Source
          </a>
        </div>
      </footer>
    </div>
  );
}
