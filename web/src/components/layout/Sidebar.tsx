import { Link } from "@tanstack/react-router"
import { useState } from "react"

import { Icon } from "@/components/ingot/icons"
import { futureSections, navGroups } from "@/components/layout/nav"
import { cn } from "@/lib/utils"

const KEY = "panel.sidebar.collapsed"

function readCollapsed(): boolean {
  try {
    return window.localStorage.getItem(KEY) === "1"
  } catch {
    return false
  }
}

/**
 * The rail: brand, grouped links and a collapse control. The active page sits on a
 * raised white card; the rest of the rail is the page tone, so the eye lands on the
 * current section first. A page that does not exist yet is a disabled control whose
 * title names the milestone.
 */
export function Sidebar({
  mobile = false,
  onNavigate,
}: {
  /** Inside the mobile drawer: always expanded, no collapse control. */
  mobile?: boolean
  onNavigate?: () => void
}) {
  const [stored, setCollapsed] = useState(readCollapsed)
  const collapsed = !mobile && stored

  const toggle = () => {
    setCollapsed((prev) => {
      try {
        window.localStorage.setItem(KEY, prev ? "0" : "1")
      } catch {
        // Not persisted; the toggle still works for this page.
      }
      return !prev
    })
  }

  return (
    <aside
      data-collapsed={collapsed}
      className={cn(
        "flex flex-col bg-fu-page text-fu-body",
        mobile ? "h-full w-full" : "sticky top-0 hidden h-svh shrink-0 transition-[width] duration-150 md:flex",
        !mobile && (collapsed ? "w-[4.25rem]" : "w-60"),
      )}
    >
      <div className={cn("flex h-14 shrink-0 items-center gap-2.5 px-4", collapsed && "justify-center px-0")}>
        <span className="grid size-8 shrink-0 place-items-center rounded-fu-sm text-fu-accent-ink shadow-fu-button [background:var(--fu-accent-grad)]">
          <Icon name="layers" size={16} />
        </span>
        {!collapsed && <span className="truncate text-[15px] font-medium tracking-[-0.02em] text-fu-ink">Server Panel</span>}
      </div>

      <nav className="flex flex-1 flex-col gap-5 overflow-y-auto px-3 pb-3" aria-label="Sections">
        {navGroups.map((group) => (
          <div key={group.label} className="flex flex-col gap-0.5">
            {collapsed ? (
              <div className="mx-2 mb-1 h-px bg-fu-line first:hidden" role="presentation" />
            ) : (
              <p className="px-2.5 pb-1.5 text-[11px] font-medium tracking-[0.05em] text-fu-faint uppercase">{group.label}</p>
            )}
            {group.items.map((item) => (
              <Link
                key={item.path}
                to={item.path}
                title={collapsed ? item.label : undefined}
                aria-label={collapsed ? item.label : undefined}
                activeOptions={{ exact: false }}
                onClick={onNavigate}
                className={cn(
                  "flex h-9 items-center gap-2.5 rounded-fu-md border border-transparent px-2.5 text-[13px] font-medium text-fu-muted transition-colors hover:bg-fu-hover hover:text-fu-body",
                  "data-[status=active]:border-fu-line data-[status=active]:bg-fu-surface data-[status=active]:text-fu-ink data-[status=active]:shadow-fu-card",
                  collapsed && "justify-center px-0",
                )}
              >
                <Icon name={item.icon} size={17} className="shrink-0" />
                {!collapsed && <span className="truncate">{item.label}</span>}
              </Link>
            ))}
          </div>
        ))}

        {futureSections.length > 0 && (
          <div className="flex flex-col gap-0.5">
            {futureSections.map((section) => (
              <button
                key={section.label}
                type="button"
                disabled
                title={`${section.label}: not built yet (${section.milestone})`}
                aria-label={`${section.label} — not built yet`}
                className={cn(
                  "flex h-8 cursor-not-allowed items-center justify-between gap-2 rounded-fu-md px-2.5 text-[13px] text-fu-faint",
                  collapsed && "justify-center px-0",
                )}
              >
                <span className="flex items-center gap-2.5">
                  <Icon name={section.icon} size={17} />
                  {!collapsed && section.label}
                </span>
                {!collapsed && <span className="text-[11px] tracking-wide uppercase">{section.milestone}</span>}
              </button>
            ))}
          </div>
        )}
      </nav>

      <div className={cn("p-3", mobile && "hidden")}>
        <button
          type="button"
          onClick={toggle}
          aria-label={collapsed ? "Expand sidebar" : "Collapse sidebar"}
          aria-pressed={collapsed}
          className={cn(
            "flex h-8 w-full items-center gap-2 rounded-fu-md px-2.5 text-xs text-fu-muted transition-colors hover:bg-fu-hover hover:text-fu-ink",
            collapsed && "justify-center px-0",
          )}
        >
          <Icon name={collapsed ? "chevron-right" : "chevron-left"} size={16} />
          {!collapsed && "Collapse"}
        </button>
      </div>
    </aside>
  )
}
