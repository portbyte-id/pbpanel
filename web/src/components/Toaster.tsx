import { Icon } from "@/components/ingot/icons"
import { dismissToast, useToasts } from "@/lib/toast"
import { cn } from "@/lib/utils"

/**
 * Renders the toast stack. The container is a polite live region so a screen
 * reader announces each confirmation without taking focus.
 */
export function Toaster() {
  const toasts = useToasts()
  return (
    <div
      role="status"
      aria-live="polite"
      className="pointer-events-none fixed right-4 bottom-4 left-4 z-[60] flex flex-col items-end gap-2 sm:left-auto"
    >
      {toasts.map((t) => (
        <div
          key={t.id}
          className={cn(
            "bg-fu-raised text-fu-ink pointer-events-auto flex w-full max-w-sm items-start gap-3 rounded-fu-md border border-fu-line px-3.5 py-3 text-sm shadow-fu-overlay",
            "animate-in fade-in-0 slide-in-from-bottom-2 duration-200",
            t.kind === "error" && "border-destructive/50",
          )}
        >
          <span
            className={cn(
              "mt-px grid size-6 shrink-0 place-items-center rounded-fu-xs",
              t.kind === "success" ? "bg-fu-positive-soft text-fu-positive-text" : "bg-fu-negative-soft text-fu-negative-text",
            )}
          >
            <Icon name={t.kind === "success" ? "check" : "alert"} size={14} />
          </span>
          <p className="min-w-0 flex-1 pt-0.5 break-words">{t.message}</p>
          <button
            type="button"
            onClick={() => dismissToast(t.id)}
            aria-label="Dismiss"
            className="text-fu-muted hover:bg-fu-hover hover:text-fu-ink -mt-0.5 -mr-1 grid size-7 shrink-0 place-items-center rounded-fu-xs transition-colors pointer-coarse:size-10"
          >
            <Icon name="x" size={14} />
          </button>
        </div>
      ))}
    </div>
  )
}
