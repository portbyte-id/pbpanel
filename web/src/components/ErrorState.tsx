import { Icon } from "@/components/ingot/icons"
import { Button } from "@/components/ui/button"
import { ApiError } from "@/lib/api"

/**
 * A failed page load: what went wrong in the server's words, what that likely
 * means, and a retry. A dead end here is worst exactly when a service is down.
 */
export function ErrorState({
  error,
  fallback,
  onRetry,
}: {
  error: unknown
  fallback: string
  onRetry?: () => void
}) {
  const detail = error instanceof ApiError ? error.detail : null
  const output = error instanceof ApiError ? error.output?.trim() : null
  return (
    <div
      role="alert"
      className="border-destructive/40 bg-destructive/5 flex items-start gap-3 rounded-fu-lg border p-4"
    >
      <span className="bg-fu-negative-soft text-fu-negative-text grid size-8 shrink-0 place-items-center rounded-fu-sm">
        <Icon name="alert" size={16} />
      </span>
      <div className="flex min-w-0 flex-1 flex-col items-start gap-2">
        <p className="text-fu-negative-text text-sm font-medium">{fallback}</p>
        {detail && <p className="text-fu-body text-sm break-words">{detail}</p>}
        {output && (
          <pre className="bg-fu-sunken text-fu-body border-fu-line w-full overflow-x-auto rounded-fu-xs border p-3 font-mono text-xs leading-relaxed whitespace-pre-wrap">
            {output}
          </pre>
        )}
        {!detail && (
          <p className="text-fu-muted text-sm">
            The panel could not reach its API. If the panel service was restarted, wait a few seconds and try again.
          </p>
        )}
        {onRetry && (
          <Button type="button" variant="outline" size="sm" onClick={onRetry}>
            <Icon name="refresh" size={14} />
            Try again
          </Button>
        )}
      </div>
    </div>
  )
}
