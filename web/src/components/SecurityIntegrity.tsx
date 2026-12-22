import { useState } from "react"

import { ConfirmDialog } from "@/components/ConfirmDialog"
import { ErrorState } from "@/components/ErrorState"
import { Panel } from "@/components/Panel"
import { Icon } from "@/components/ingot/icons"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { SkeletonRows } from "@/components/ui/skeleton"
import {
  formatTime,
  messageOf,
  useBaselineSite,
  useSiteBaselines,
  type FixResult,
  type SiteBaseline,
} from "@/lib/security"

export function IntegrityPanel({ watching, onStarted }: { watching: boolean; onStarted: (result: FixResult) => void }) {
  const sites = useSiteBaselines(watching)
  const baseline = useBaselineSite()
  const [confirming, setConfirming] = useState<SiteBaseline | null>(null)

  if (sites.isPending) return <SkeletonRows label="Loading sites…" />
  if (sites.error) {
    return (
      <ErrorState error={sites.error} fallback="Sites could not be loaded." onRetry={() => void sites.refetch()} />
    )
  }

  return (
    <Panel title="Site baselines" note={`${sites.data.length} sites`} bodyClassName="p-4">
      <p className="text-fu-muted mb-3 text-sm">
        A baseline is the list of a site's files you trust. Later scans report scripts that changed or appeared since.
      </p>
      {sites.data.length === 0 ? (
        <p className="text-fu-muted py-6 text-center text-sm">There are no sites to watch.</p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead className="text-fu-muted text-xs">
              <tr className="border-fu-line border-b">
                <th scope="col" className="py-2 pr-3 font-medium">
                  Site
                </th>
                <th scope="col" className="py-2 pr-3 font-medium">
                  Files
                </th>
                <th scope="col" className="py-2 pr-3 font-medium">
                  Baseline
                </th>
                <th scope="col" className="py-2 text-right font-medium">
                  Actions
                </th>
              </tr>
            </thead>
            <tbody>
              {sites.data.map((s) => (
                <tr key={s.site} className="border-fu-line border-b last:border-0">
                  <td className="py-3 pr-3">
                    <p className="text-fu-ink font-medium">{s.site}</p>
                    <p className="text-fu-muted font-mono text-xs break-all">{s.root}</p>
                  </td>
                  <td className="py-3 pr-3 tabular-nums">
                    {s.baselined_at ? s.files : "—"} {s.truncated && <Badge variant="warning">partial</Badge>}
                  </td>
                  <td className="text-fu-body py-3 pr-3">
                    {s.baselined_at ? formatTime(s.baselined_at) : "not taken"}
                  </td>
                  <td className="py-3 text-right">
                    <Button
                      size="sm"
                      variant={s.baselined_at ? "outline" : "default"}
                      disabled={watching}
                      aria-label={`${s.baselined_at ? "Take new" : "Take"} baseline of ${s.site}`}
                      onClick={() => setConfirming(s)}
                    >
                      <Icon name={s.baselined_at ? "refresh" : "check"} size={14} />
                      {s.baselined_at ? "Take new baseline" : "Take baseline"}
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      <ConfirmDialog
        open={confirming !== null}
        onOpenChange={(open) => {
          if (!open) {
            setConfirming(null)
            baseline.reset()
          }
        }}
        title="Take baseline"
        confirmLabel="Trust these files"
        pendingLabel="Starting…"
        pending={baseline.isPending}
        error={messageOf(baseline.error, "The baseline could not be started.")}
        onConfirm={() =>
          confirming &&
          baseline.mutate(confirming.site, {
            onSuccess: (result) => {
              setConfirming(null)
              onStarted(result)
            },
          })
        }
      >
        <p>
          Every file of {confirming?.site} as it is now will be treated as trusted. If the site may already be
          compromised, restore it from a clean copy first.
        </p>
      </ConfirmDialog>
    </Panel>
  )
}
