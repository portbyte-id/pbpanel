import { Icon } from "@/components/ingot/icons"
import { Callout } from "@/components/ui/callout"
import { cn } from "@/lib/utils"

/**
 * The open-appsec tracking statement, exactly as the API sends it: no
 * truncation, no ellipsis, no rewriting of the server's `internal/appsec.Warning`.
 * The D5 decision (docs/design/open-appsec-plan.md §6.1) makes every screen that
 * offers the engine — the Store card, the install confirmation, the engine
 * picker — show that same sentence. `data-verbatim` is a test hook.
 */
export function AppsecWarning({
  warning,
  className,
  compact = false,
}: {
  /** The API's `warning` field. Rendered as-is; never a local copy. */
  warning: string
  className?: string
  /** The inline form the engine picker uses, which is a line under the option. */
  compact?: boolean
}) {
  if (warning === "") return null
  return (
    <Callout
      tone="warning"
      role="note"
      aria-label="open-appsec tracking warning"
      data-verbatim="open-appsec-warning"
      className={cn(compact ? "flex items-start gap-2 p-2" : "flex items-start gap-3", className)}
    >
      <Icon name="alert" size={compact ? 16 : 20} className="text-warning mt-0.5 shrink-0" aria-hidden="true" />
      <p className={cn("min-w-0", compact ? "text-xs" : "text-sm")}>{warning}</p>
    </Callout>
  )
}
