import { useState } from "react"

import { BAN_LENGTHS, BanDialog } from "@/components/BanDialog"
import { ConfirmDialog } from "@/components/ConfirmDialog"
import { FirewallJails } from "@/components/FirewallJails"
import { Icon } from "@/components/ingot/icons"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Callout } from "@/components/ui/callout"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Label } from "@/components/ui/label"
import { Select } from "@/components/ui/select"
import { SkeletonRows } from "@/components/ui/skeleton"
import { Switch } from "@/components/ui/switch"
import {
  TableFilter,
  TablePagination,
  TableToolbar,
  usePagedRows,
} from "@/components/ui/table-controls"
import { ApiError, type Ban, type BanSummary } from "@/lib/api"
import { displayAddr, JAIL_LABELS, jailLabel } from "@/lib/bans"
import { formatWhen } from "@/lib/cron"
import {
  useBans,
  useBanSummary,
  useDebounced,
  useExtendBan,
  useMakeBanPermanent,
  useReportBan,
  useSetAutoBan,
  useUnban,
} from "@/lib/queries"

function errorText(error: unknown, fallback: string): string | null {
  if (!error) return null
  return (error instanceof ApiError && error.detail) || fallback
}

/** The Bans tab: state, the banned addresses and the jails that ban them. */
export function FirewallBans({ initialJail = "all" }: { initialJail?: string }) {
  const summary = useBanSummary()

  if (summary.isPending) return <SkeletonRows label="Loading automatic bans…" />
  if (summary.error || !summary.data) {
    return (
      <p role="alert" className="text-destructive text-sm">
        {errorText(summary.error, "The automatic bans could not be loaded.")}
      </p>
    )
  }

  return (
    <div className="flex flex-col gap-6">
      <AutoBanStatus summary={summary.data} />
      <BanTable initialJail={initialJail} />
      <FirewallJails />
    </div>
  )
}

const NOT_ENFORCED: Record<string, { title: string; body: string }> = {
  firewall_off: {
    title: "Bans are recorded but not enforced: the firewall is off.",
    body: "Enable the firewall above.",
  },
  apply_needed: {
    title: "The firewall rules need applying.",
    body: "Press Apply changes above, then Keep, so the rule that reads the ban list matches this setting.",
  },
  ipset_missing: {
    title: "Bans are recorded but not enforced: ipset is not installed.",
    body: "The panel can install it.",
  },
}

function AutoBanStatus({ summary }: { summary: BanSummary }) {
  const set = useSetAutoBan()
  const warning = NOT_ENFORCED[summary.reason]
  const error = errorText(set.error, "Automatic bans could not be changed.")
  const counts = Object.entries(summary.active)

  return (
    <section aria-label="Automatic bans" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <Switch
          id="autoban-enabled"
          checked={summary.enabled}
          disabled={set.isPending}
          onCheckedChange={(on) => set.mutate(on)}
        />
        <Label htmlFor="autoban-enabled">Ban abusive addresses automatically</Label>
      </div>

      <dl className="flex flex-wrap gap-x-6 gap-y-1 text-sm">
        <Stat label="Banned now" value={summary.total} />
        <Stat label="Last 24 hours" value={summary.last24h} />
        {counts.map(([jail, n]) => (
          <Stat key={jail} label={jailLabel(jail)} value={n} />
        ))}
      </dl>

      {warning && (
        <Callout tone="warning" className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-col gap-1">
            <p className="text-sm font-medium">{warning.title}</p>
            <p className="text-muted-foreground text-xs">{warning.body}</p>
          </div>
          {summary.reason === "ipset_missing" && (
            <Button disabled={set.isPending} onClick={() => set.mutate(true)}>
              Install ipset
            </Button>
          )}
        </Callout>
      )}
      {set.data?.job && (
        <p role="status" className="text-muted-foreground text-xs">
          Installing ipset. Follow it in the jobs drawer.
        </p>
      )}
      {summary.capHit && (
        <Callout tone="destructive">
          <p className="text-sm font-medium">The ban limit was reached.</p>
          <p className="text-muted-foreground text-xs">
            Addresses that cross a jail&apos;s limit are not banned until the rate falls.
          </p>
        </Callout>
      )}
      {error && (
        <p role="alert" className="text-destructive text-xs">
          {error}
        </p>
      )}
    </section>
  )
}

function Stat({ label, value }: { label: string; value: number }) {
  return (
    <div className="flex items-baseline gap-2">
      <dt className="text-muted-foreground">{label}</dt>
      <dd className="font-semibold tabular-nums">{value.toLocaleString()}</dd>
    </div>
  )
}

function expiry(ban: Ban): string {
  return ban.expiresAt ? formatWhen(ban.expiresAt) : "Permanent"
}

function ended(ban: Ban): string {
  return ban.liftedAt
    ? `${formatWhen(ban.liftedAt)} by ${ban.liftedBy || "the panel"}`
    : `${expiry(ban)}, expired`
}

function BanTable({ initialJail }: { initialJail: string }) {
  const [state, setState] = useState<"active" | "history">("active")
  const [jail, setJail] = useState(initialJail)
  const [query, setQuery] = useState("")
  const search = useDebounced(query.trim(), 250)
  const bans = useBans({
    state,
    limit: 500,
    ...(jail === "all" ? {} : { jail }),
    ...(search === "" ? {} : { q: search }),
  })
  const list = bans.data ?? []
  const pager = usePagedRows(list, `${state}|${jail}|${search}`)
  const [adding, setAdding] = useState(false)
  const [viewing, setViewing] = useState<Ban | null>(null)
  const [lifting, setLifting] = useState<Ban | null>(null)
  const unban = useUnban()
  const active = state === "active"

  return (
    <section aria-labelledby="fw-bans" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h3 id="fw-bans" className="text-sm font-semibold">
          {active ? "Banned addresses" : "Ended bans"}
        </h3>
        <Button size="sm" onClick={() => setAdding(true)}>
          <Icon name="shield" aria-hidden="true" />
          Ban an address
        </Button>
      </div>

      <TableToolbar
        search={query}
        onSearchChange={setQuery}
        searchLabel="Search banned addresses"
        placeholder="Search address…"
      >
        <TableFilter
          label="Jail"
          value={jail}
          onChange={setJail}
          options={Object.entries(JAIL_LABELS).map(([value, label]) => ({ value, label }))}
        />
        <div className="flex min-w-36 flex-col gap-1">
          <Label htmlFor="ban-state" className="text-muted-foreground text-xs font-normal">
            Show
          </Label>
          <Select
            id="ban-state"
            value={state}
            onChange={(e) => setState(e.target.value === "history" ? "history" : "active")}
          >
            <option value="active">Active</option>
            <option value="history">History</option>
          </Select>
        </div>
      </TableToolbar>

      {bans.error && (
        <p role="alert" className="text-destructive text-sm">
          {errorText(bans.error, "The bans could not be loaded.")}
        </p>
      )}

      <div className="overflow-x-auto rounded-fu-sm border">
        <table className="w-full text-sm">
          <caption className="sr-only">{active ? "Banned addresses" : "Ended bans"}</caption>
          <thead className="bg-muted/50 text-muted-foreground text-left text-xs">
            <tr>
              <th scope="col" className="px-3 py-1.5 font-medium">Address</th>
              <th scope="col" className="px-3 py-1.5 font-medium">Country</th>
              <th scope="col" className="px-3 py-1.5 font-medium">Jail</th>
              <th scope="col" className="px-3 py-1.5 font-medium">Reason</th>
              <th scope="col" className="px-3 py-1.5 text-right font-medium">Events</th>
              <th scope="col" className="px-3 py-1.5 text-right font-medium">Offense</th>
              <th scope="col" className="px-3 py-1.5 font-medium">{active ? "Expires" : "Ended"}</th>
              {active && <th scope="col" className="px-3 py-1.5 text-right font-medium">Hits</th>}
              <th scope="col" className="px-3 py-1.5 text-right font-medium">Actions</th>
            </tr>
          </thead>
          <tbody className="divide-border divide-y">
            {list.length === 0 && (
              <tr>
                <td colSpan={active ? 9 : 8} className="text-muted-foreground px-3 py-3 text-sm">
                  {bans.isPending
                    ? "Loading bans…"
                    : jail !== "all" || search !== ""
                      ? "No bans match the filters."
                      : active
                        ? "No address is banned."
                        : "No ban has ended yet."}
                </td>
              </tr>
            )}
            {pager.rows.map((ban) => (
              <tr key={ban.id}>
                <td className="px-3 py-1.5 font-mono text-xs break-all">{displayAddr(ban.addr)}</td>
                <td className="px-3 py-1.5">{ban.country || "—"}</td>
                <td className="px-3 py-1.5">
                  <Badge variant="outline">{jailLabel(ban.jail)}</Badge>
                </td>
                <td className="text-muted-foreground px-3 py-1.5">{ban.reason}</td>
                <td className="px-3 py-1.5 text-right tabular-nums">{ban.events}</td>
                <td className="px-3 py-1.5 text-right tabular-nums">{ban.offense}</td>
                <td className="px-3 py-1.5 whitespace-nowrap">{active ? expiry(ban) : ended(ban)}</td>
                {active && (
                  <td className="px-3 py-1.5 text-right tabular-nums">{ban.hits.toLocaleString()}</td>
                )}
                <td className="px-3 py-1.5">
                  <div className="flex justify-end gap-1">
                    <Button
                      variant="ghost"
                      size="sm"
                      aria-label={`Details of ${displayAddr(ban.addr)}`}
                      onClick={() => setViewing(ban)}
                    >
                      Details
                    </Button>
                    {active && (
                      <Button
                        variant="ghost"
                        size="sm"
                        aria-label={`Unban ${displayAddr(ban.addr)}`}
                        onClick={() => setLifting(ban)}
                      >
                        Unban
                      </Button>
                    )}
                  </div>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      <TablePagination pager={pager} />

      {adding && <BanDialog onClose={() => setAdding(false)} />}
      {viewing && <BanDetails ban={viewing} active={active} onClose={() => setViewing(null)} />}
      <ConfirmDialog
        open={lifting !== null}
        onOpenChange={(next) => {
          if (!next) {
            unban.reset()
            setLifting(null)
          }
        }}
        title="Lift this ban?"
        confirmLabel="Unban"
        pendingLabel="Unbanning…"
        pending={unban.isPending}
        error={errorText(unban.error, "The ban could not be lifted.")}
        onConfirm={() =>
          lifting && unban.mutate(lifting.id, { onSuccess: () => setLifting(null) })
        }
      >
        <p>
          {lifting ? displayAddr(lifting.addr) : ""} can connect again at once. It can be banned
          again if it keeps failing; add it to the allow list to stop that.
        </p>
      </ConfirmDialog>
    </section>
  )
}

/** The events behind one ban, and what can still be done with it. */
function BanDetails({ ban, active, onClose }: { ban: Ban; active: boolean; onClose: () => void }) {
  const extend = useExtendBan()
  const permanent = useMakeBanPermanent()
  const report = useReportBan()
  const [length, setLength] = useState("86400")
  const error =
    errorText(extend.error, "The ban could not be extended.") ??
    errorText(permanent.error, "The ban could not be made permanent.") ??
    errorText(report.error, "The address could not be reported.")
  const busy = extend.isPending || permanent.isPending || report.isPending

  return (
    <Dialog open onOpenChange={(next) => !next && onClose()}>
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-[720px]">
        <DialogHeader>
          <DialogTitle className="font-mono break-all">{displayAddr(ban.addr)}</DialogTitle>
          <DialogDescription>
            {jailLabel(ban.jail)}: {ban.reason}. Banned {formatWhen(ban.createdAt)},{" "}
            {active ? `expires: ${expiry(ban)}` : `ended: ${ended(ban)}`}.
            {ban.abuseScore !== null && ` AbuseIPDB score ${ban.abuseScore}.`}
            {ban.reportedAt && ` Reported ${formatWhen(ban.reportedAt)}.`}
          </DialogDescription>
        </DialogHeader>

        {ban.evidence.length === 0 ? (
          <p className="text-muted-foreground text-sm">No events were recorded for this ban.</p>
        ) : (
          <div className="overflow-x-auto rounded-fu-sm border">
            <table className="w-full text-sm">
              <caption className="sr-only">Events behind the ban</caption>
              <thead className="bg-muted/50 text-muted-foreground text-left text-xs">
                <tr>
                  <th scope="col" className="px-3 py-1.5 font-medium">Time</th>
                  <th scope="col" className="px-3 py-1.5 font-medium">Address</th>
                  <th scope="col" className="px-3 py-1.5 font-medium">Event</th>
                </tr>
              </thead>
              <tbody className="divide-border divide-y">
                {ban.evidence.map((e, i) => (
                  <tr key={`${e.at}-${i}`}>
                    <td className="px-3 py-1 whitespace-nowrap">{formatWhen(e.at)}</td>
                    <td className="px-3 py-1 font-mono text-xs">{e.addr}</td>
                    <td className="px-3 py-1 font-mono text-xs break-all">{e.detail}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}

        <div className="flex flex-wrap items-end gap-2">
          {active && ban.expiresAt && (
            <>
              <div className="flex min-w-32 flex-col gap-1">
                <Label htmlFor="ban-extend" className="text-muted-foreground text-xs font-normal">
                  Extend by
                </Label>
                <Select id="ban-extend" value={length} onChange={(e) => setLength(e.target.value)}>
                  {BAN_LENGTHS.map((l) => (
                    <option key={l.seconds} value={l.seconds}>
                      {l.label}
                    </option>
                  ))}
                </Select>
              </div>
              <Button
                variant="outline"
                disabled={busy}
                onClick={() =>
                  extend.mutate({ id: ban.id, seconds: Number(length) }, { onSuccess: onClose })
                }
              >
                Extend
              </Button>
              <Button
                variant="outline"
                disabled={busy}
                onClick={() => permanent.mutate(ban.id, { onSuccess: onClose })}
              >
                Make permanent
              </Button>
            </>
          )}
          {!ban.reportedAt && (
            <Button
              variant="outline"
              disabled={busy}
              onClick={() => report.mutate(ban.id, { onSuccess: onClose })}
            >
              Report to AbuseIPDB
            </Button>
          )}
        </div>
        {error && (
          <p role="alert" className="text-destructive text-sm">
            {error}
          </p>
        )}
      </DialogContent>
    </Dialog>
  )
}
