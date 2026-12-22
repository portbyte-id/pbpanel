import { useId, useState } from "react"

import { ConfirmDialog } from "@/components/ConfirmDialog"
import { ErrorState } from "@/components/ErrorState"
import { Panel } from "@/components/Panel"
import { Icon } from "@/components/ingot/icons"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Callout } from "@/components/ui/callout"
import { Label } from "@/components/ui/label"
import { SkeletonRows } from "@/components/ui/skeleton"
import { Switch } from "@/components/ui/switch"
import { TablePagination, usePagedRows } from "@/components/ui/table-controls"
import {
  formatTime,
  messageOf,
  useApplyUpdates,
  useSecurityPackages,
  useSetUnattended,
  type FixResult,
} from "@/lib/security"

export function UpdatesPanel({ watching, onStarted }: { watching: boolean; onStarted: (result: FixResult) => void }) {
  const updates = useSecurityPackages(watching)
  const apply = useApplyUpdates()
  const unattended = useSetUnattended()
  const [confirming, setConfirming] = useState<"all" | "security" | null>(null)
  const switchId = useId()
  const packages = updates.data?.packages ?? []
  const pager = usePagedRows(packages)

  if (updates.isPending) return <SkeletonRows label="Loading packages…" />
  if (updates.error) {
    return (
      <ErrorState
        error={updates.error}
        fallback="The package list could not be loaded."
        onRetry={() => void updates.refetch()}
      />
    )
  }

  const { auto, phased, reboot_required, scanned_at } = updates.data
  const security = packages.filter((p) => p.security).length
  const toggleError = messageOf(unattended.error, "Automatic updates could not be changed.")

  return (
    <div className="flex flex-col gap-4">
      {reboot_required && (
        <Callout tone="warning">
          <p className="text-sm">This server must be restarted before installed updates take effect.</p>
        </Callout>
      )}

      <Panel title="Automatic updates" bodyClassName="flex flex-col gap-2 p-4">
        <div className="flex items-center gap-2">
          <Switch
            id={switchId}
            checked={auto.enabled}
            disabled={unattended.isPending || watching}
            onCheckedChange={(enabled) => unattended.mutate(enabled, { onSuccess: onStarted })}
          />
          <Label htmlFor={switchId}>Install security updates automatically</Label>
        </div>
        {!auto.installed && (
          <p className="text-fu-muted text-sm">Turning this on installs the unattended-upgrades package.</p>
        )}
        {toggleError && (
          <p role="alert" className="text-destructive text-sm">
            {toggleError}
          </p>
        )}
      </Panel>

      <Panel
        title="Pending packages"
        note={scanned_at ? `${packages.length} pending, ${security} security, checked ${formatTime(scanned_at)}` : "not checked yet"}
        bodyClassName="p-4"
        action={
          <div className="flex gap-2">
            <Button size="sm" variant="outline" disabled={security === 0 || watching} onClick={() => setConfirming("security")}>
              <Icon name="download" size={14} />
              Security only
            </Button>
            <Button size="sm" disabled={packages.length === 0 || watching} onClick={() => setConfirming("all")}>
              <Icon name="download" size={14} />
              Apply all
            </Button>
          </div>
        }
      >
        {packages.length === 0 ? (
          <p className="text-fu-muted py-6 text-center text-sm">
            {scanned_at ? "Every package is up to date." : "Run a scan to list pending updates."}
          </p>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full text-left text-sm">
              <thead className="text-fu-muted text-xs">
                <tr className="border-fu-line border-b">
                  <th scope="col" className="py-2 pr-3 font-medium">
                    Package
                  </th>
                  <th scope="col" className="py-2 pr-3 font-medium">
                    Installed
                  </th>
                  <th scope="col" className="py-2 font-medium">
                    Available
                  </th>
                </tr>
              </thead>
              <tbody>
                {pager.rows.map((p) => (
                  <tr key={p.name} className="border-fu-line border-b last:border-0">
                    <td className="py-2 pr-3">
                      <span className="font-mono">{p.name}</span>{" "}
                      {p.security && <Badge variant="warning">security</Badge>}
                    </td>
                    <td className="text-fu-muted py-2 pr-3 font-mono text-xs break-all">{p.from || "new"}</td>
                    <td className="py-2 font-mono text-xs break-all">{p.to}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
        <TablePagination pager={pager} />
        {phased > 0 && (
          <p className="text-fu-muted mt-3 text-sm">
            {phased} more are still being rolled out by the distribution and are not offered to this server yet.
          </p>
        )}
      </Panel>

      <ConfirmDialog
        open={confirming !== null}
        onOpenChange={(open) => {
          if (!open) {
            setConfirming(null)
            apply.reset()
          }
        }}
        title={confirming === "security" ? "Apply security updates" : "Apply all updates"}
        confirmLabel="Install"
        pendingLabel="Starting…"
        pending={apply.isPending}
        error={messageOf(apply.error, "The updates could not be started.")}
        onConfirm={() =>
          apply.mutate(confirming === "security", {
            onSuccess: (result) => {
              setConfirming(null)
              onStarted(result)
            },
          })
        }
      >
        <p>
          Installs {confirming === "security" ? security : packages.length} packages. Services may restart while they are
          upgraded.
        </p>
      </ConfirmDialog>
    </div>
  )
}
