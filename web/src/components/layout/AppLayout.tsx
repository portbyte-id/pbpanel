import { Outlet, useRouterState } from "@tanstack/react-router"
import { useEffect, useState } from "react"

import { Toaster } from "@/components/Toaster"
import { Icon } from "@/components/ingot/icons"
import { CommandPalette } from "@/components/layout/CommandPalette"
import { MobileNav } from "@/components/layout/MobileNav"
import { navItemFor } from "@/components/layout/nav"
import { NotifyBell } from "@/components/layout/NotifyBell"
import { Sidebar } from "@/components/layout/Sidebar"
import { UserMenu } from "@/components/layout/UserMenu"
import { VersionControl } from "@/components/layout/VersionControl"
import { useMe } from "@/lib/queries"

/** Pages that use the whole content width instead of the centred column. */
const FULL_WIDTH_PATHS = ["/files", "/logs", "/waf"]

/**
 * The signed-in frame: a rail on the page tone and one raised workspace surface
 * holding the header, the routed page and the footer. Only <main> scrolls.
 *
 * The layout is only mounted behind the auth guard (see `routes/__root.tsx`),
 * so `useMe` here reads a query the guard already resolved.
 */
export function AppLayout() {
  const { data: me } = useMe()
  const path = useRouterState({ select: (state) => state.location.pathname })
  const current = navItemFor(path)
  const [paletteOpen, setPaletteOpen] = useState(false)
  const [navOpen, setNavOpen] = useState(false)

  // Ctrl/Cmd+K opens the page switcher from anywhere, including inside a form.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
        e.preventDefault()
        setPaletteOpen((open) => !open)
      }
    }
    window.addEventListener("keydown", onKey)
    return () => window.removeEventListener("keydown", onKey)
  }, [])

  const fullBleed = path.startsWith("/files")
  const wide = FULL_WIDTH_PATHS.some((p) => path.startsWith(p))

  return (
    <div className="flex h-svh overflow-hidden bg-fu-page">
      <a
        href="#main"
        className="sr-only z-[70] rounded-fu-xs bg-fu-ink px-3 py-2 text-sm font-medium text-fu-page focus:not-sr-only focus:fixed focus:top-2 focus:left-2"
      >
        Skip to content
      </a>
      <Sidebar />
      <MobileNav open={navOpen} onOpenChange={setNavOpen} />
      <div className="flex min-h-0 min-w-0 flex-1 flex-col md:p-3 md:pl-0">
        <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-fu-surface md:rounded-fu-xl md:border md:border-fu-line md:shadow-fu-card">
          <header className="z-30 flex h-14 shrink-0 items-center justify-between gap-3 border-b border-fu-line px-4 sm:px-6 pointer-coarse:h-14">
            <div className="flex min-w-0 items-center gap-3">
              <button
                type="button"
                onClick={() => setNavOpen(true)}
                aria-label="Open navigation"
                className="-ml-1.5 grid size-9 shrink-0 place-items-center rounded-fu-sm text-fu-muted transition-colors hover:bg-fu-hover hover:text-fu-ink md:hidden pointer-coarse:size-10"
              >
                <Icon name="more-horizontal" size={18} />
              </button>
              <div className="flex min-w-0 flex-col">
                <h1 className="truncate text-[17px] leading-tight font-medium tracking-[-0.02em] text-fu-ink">
                  {current?.label ?? "Server Panel"}
                </h1>
                {current && <p className="hidden truncate text-[13px] text-fu-muted md:block">{current.description}</p>}
              </div>
            </div>
            <div className="flex shrink-0 items-center gap-2">
              <button
                type="button"
                onClick={() => setPaletteOpen(true)}
                aria-label="Go to page"
                className="flex h-9 items-center gap-2 rounded-full border border-fu-line-strong bg-fu-surface pr-2 pl-3 text-[13px] text-fu-muted transition-colors hover:bg-fu-hover hover:text-fu-ink pointer-coarse:h-10"
              >
                <Icon name="search" size={15} />
                <span className="hidden sm:inline">Go to…</span>
                <kbd className="hidden rounded-fu-xs bg-fu-hover px-1.5 font-sans text-[11px] leading-5 text-fu-muted sm:inline pointer-coarse:hidden">Ctrl K</kbd>
              </button>
              <NotifyBell />
              <UserMenu username={me?.username ?? "admin"} />
            </div>
          </header>
          {/* The page renders inside this scroll area; /files fills it so only its listing scrolls. */}
          <main id="main" tabIndex={-1} className="min-h-0 flex-1 overflow-y-auto outline-none">
            <div
              className={
                fullBleed
                  ? "h-full w-full"
                  : wide
                    ? "w-full px-4 py-4 sm:px-6 sm:py-5"
                    : "mx-auto w-full max-w-[84rem] px-4 py-4 sm:px-6 sm:py-5"
              }
            >
              {current && <p className="mb-4 text-[13px] text-fu-muted md:hidden">{current.description}</p>}
              <Outlet />
            </div>
          </main>
          <footer className="flex shrink-0 flex-wrap items-center justify-between gap-x-4 gap-y-1 border-t border-fu-line px-4 py-2 text-xs text-fu-muted sm:px-6">
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
              <VersionControl />
            </div>
            <span className="tabular-nums">{new Date().getFullYear()}</span>
          </footer>
        </div>
      </div>
      <CommandPalette open={paletteOpen} onOpenChange={setPaletteOpen} />
      <Toaster />
    </div>
  )
}
