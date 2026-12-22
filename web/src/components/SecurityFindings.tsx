import { Link } from "@tanstack/react-router"
import { useId, useState, type FormEvent } from "react"

import { ConfirmDialog } from "@/components/ConfirmDialog"
import { ErrorState } from "@/components/ErrorState"
import { Panel } from "@/components/Panel"
import { Icon } from "@/components/ingot/icons"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Select } from "@/components/ui/select"
import { Switch } from "@/components/ui/switch"
import { TableFilter, TablePagination, TableToolbar, usePagedRows } from "@/components/ui/table-controls"
import { Textarea } from "@/components/ui/textarea"
import {
  FAMILY_LABELS,
  SEVERITIES,
  formatTime,
  messageOf,
  useAcceptFinding,
  useFindingHistory,
  useFixFinding,
  useResolvedFindings,
  useUnacceptFinding,
  type Family,
  type Finding,
  type Fix,
  type FixResult,
  type Severity,
} from "@/lib/security"

export const SEVERITY_TONE: Record<Severity, "destructive" | "warning" | "info" | "secondary" | "outline"> = {
  critical: "destructive",
  high: "warning",
  medium: "info",
  low: "secondary",
  info: "outline",
}

/** What each fix button says, and what the operator agrees to by pressing it. */
const FIXES: Record<Fix, { label: string; explain: string }> = {
  "updates.all": { label: "Apply updates", explain: "Installs every pending package. Services may restart." },
  "updates.security": {
    label: "Apply security updates",
    explain: "Installs the pending security packages. Services may restart.",
  },
  unattended: {
    label: "Turn on automatic updates",
    explain: "Installs unattended-upgrades if it is missing and turns it on.",
  },
  ssh: {
    label: "Fix SSH setting",
    explain:
      "Changes the SSH server's configuration and reloads it. The old settings come back by themselves unless you confirm in time, so keep this page open.",
  },
  chmod: { label: "Remove world write", explain: "Takes away write permission from other users on this path." },
  chown: { label: "Fix owner", explain: "Gives this path to the user its site runs as." },
  baseline: { label: "Take baseline", explain: "Records this site's files as they are now as the known good state." },
  accept_file: { label: "Mark as expected", explain: "Records this file as it is now as the known good state." },
}

const LINKS: Record<string, string> = {
  "/firewall": "Open firewall",
  "/docker": "Open Docker",
  "/settings": "Open settings",
  "/tls": "Open TLS",
  "/files": "Open files",
}

/** Host-wide checks use "-" where there is no particular file, port or site. */
const targetOf = (f: Finding) => (f.target === "-" ? "" : f.target)

export function FindingsPanel({
  findings,
  family,
  onFamilyChange,
  onFixed,
}: {
  /** The open findings, accepted ones included. */
  findings: Finding[]
  family: string
  onFamilyChange: (family: string) => void
  onFixed: (result: FixResult) => void
}) {
  const [status, setStatus] = useState<"open" | "resolved">("open")
  const [severity, setSeverity] = useState("all")
  const [search, setSearch] = useState("")
  const [details, setDetails] = useState<Finding | null>(null)
  const [accepting, setAccepting] = useState<Finding | null>(null)
  const [fixing, setFixing] = useState<Finding | null>(null)
  const resolved = useResolvedFindings(status === "resolved")
  const unaccept = useUnacceptFinding()
  const statusId = useId()

  const source = status === "open" ? findings : (resolved.data ?? [])
  const needle = search.trim().toLowerCase()
  const matching = source
    .filter((f) => family === "all" || f.family === family)
    .filter((f) => severity === "all" || f.severity === severity)
    .filter((f) => needle === "" || `${f.title} ${f.target} ${f.check}`.toLowerCase().includes(needle))
    // Accepted risks sink below what still needs a decision.
    .sort(
      (a, b) =>
        Number(Boolean(a.accepted)) - Number(Boolean(b.accepted)) ||
        SEVERITIES.indexOf(a.severity) - SEVERITIES.indexOf(b.severity),
    )
  const pager = usePagedRows(matching, `${status}|${family}|${severity}|${needle}`)
  const unacceptError = messageOf(unaccept.error, "The acceptance could not be removed.")

  return (
    <Panel title="Findings" note={`${matching.length} shown`} bodyClassName="p-4">
      <TableToolbar search={search} onSearchChange={setSearch} searchLabel="Search findings">
        <TableFilter
          label="Area"
          value={family}
          onChange={onFamilyChange}
          options={Object.entries(FAMILY_LABELS).map(([value, label]) => ({ value, label }))}
        />
        <TableFilter
          label="Severity"
          value={severity}
          onChange={setSeverity}
          options={SEVERITIES.map((s) => ({ value: s, label: s }))}
        />
        <div className="flex min-w-36 flex-col gap-1">
          <Label htmlFor={statusId} className="text-muted-foreground text-xs font-normal">
            State
          </Label>
          <Select id={statusId} value={status} onChange={(e) => setStatus(e.target.value as "open" | "resolved")}>
            <option value="open">Open</option>
            <option value="resolved">Resolved</option>
          </Select>
        </div>
      </TableToolbar>

      {unacceptError && (
        <p role="alert" className="text-destructive mb-3 text-sm">
          {unacceptError}
        </p>
      )}

      {status === "resolved" && resolved.error ? (
        <ErrorState
          error={resolved.error}
          fallback="Resolved findings could not be loaded."
          onRetry={() => void resolved.refetch()}
        />
      ) : matching.length === 0 ? (
        <p className="text-fu-muted py-6 text-center text-sm">
          {source.length === 0
            ? status === "open"
              ? "No open findings."
              : "Nothing has been resolved yet."
            : "No finding matches these filters."}
        </p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead className="text-fu-muted text-xs">
              <tr className="border-fu-line border-b">
                <th scope="col" className="py-2 pr-3 font-medium">
                  Severity
                </th>
                <th scope="col" className="py-2 pr-3 font-medium">
                  Finding
                </th>
                <th scope="col" className="py-2 pr-3 font-medium">
                  Area
                </th>
                <th scope="col" className="py-2 text-right font-medium">
                  Actions
                </th>
              </tr>
            </thead>
            <tbody>
              {pager.rows.map((f) => (
                <tr key={f.id} className="border-fu-line border-b align-top last:border-0">
                  <td className="py-3 pr-3">
                    <Badge variant={SEVERITY_TONE[f.severity]}>{f.severity}</Badge>
                  </td>
                  <td className="py-3 pr-3">
                    <p className="text-fu-ink font-medium">{f.title}</p>
                    <p className="text-fu-muted font-mono text-xs break-all">{targetOf(f)}</p>
                    {f.accepted && (
                      <p className="text-fu-muted mt-1 text-xs">
                        <Badge variant="secondary">accepted</Badge> {f.accepted.reason}
                        {f.accepted.expires_at && ` (until ${formatTime(f.accepted.expires_at)})`}
                      </p>
                    )}
                    {f.resolved_at && (
                      <p className="text-fu-muted mt-1 text-xs">Resolved {formatTime(f.resolved_at)}</p>
                    )}
                  </td>
                  <td className="text-fu-body py-3 pr-3 whitespace-nowrap">{FAMILY_LABELS[f.family]}</td>
                  <td className="py-3">
                    <div className="flex flex-wrap justify-end gap-2">
                      <Button
                        variant="ghost"
                        size="sm"
                        aria-label={`Details of ${f.title} ${targetOf(f)}`.trim()}
                        onClick={() => setDetails(f)}
                      >
                        <Icon name="file" size={14} />
                        Details
                      </Button>
                      {f.status === "open" && !f.accepted && f.fix && (
                        <Button size="sm" onClick={() => setFixing(f)}>
                          <Icon name="wrench" size={14} />
                          {FIXES[f.fix].label}
                        </Button>
                      )}
                      {f.status === "open" && f.link && LINKS[f.link] && (
                        <Button asChild variant="outline" size="sm">
                          <Link to={f.link}>
                            <Icon name="external" size={14} />
                            {LINKS[f.link]}
                          </Link>
                        </Button>
                      )}
                      {f.status === "open" &&
                        (f.accepted ? (
                          <Button
                            variant="outline"
                            size="sm"
                            disabled={unaccept.isPending}
                            onClick={() => unaccept.mutate(f.id)}
                          >
                            <Icon name="refresh" size={14} />
                            Stop accepting
                          </Button>
                        ) : (
                          <Button variant="outline" size="sm" onClick={() => setAccepting(f)}>
                            <Icon name="check" size={14} />
                            Accept risk
                          </Button>
                        ))}
                    </div>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <TablePagination pager={pager} />

      {details && <DetailsDialog finding={details} onClose={() => setDetails(null)} />}
      {accepting && <AcceptDialog finding={accepting} onClose={() => setAccepting(null)} />}
      {fixing && (
        <FixDialog
          finding={fixing}
          onClose={() => setFixing(null)}
          onFixed={(result) => {
            setFixing(null)
            onFixed(result)
          }}
        />
      )}
    </Panel>
  )
}

function FixDialog({
  finding,
  onClose,
  onFixed,
}: {
  finding: Finding
  onClose: () => void
  onFixed: (result: FixResult) => void
}) {
  const fix = useFixFinding()
  const valueId = useId()
  const rootLogin = finding.check === "ssh.root_login"
  const [value, setValue] = useState("prohibit-password")
  const { label, explain } = FIXES[finding.fix!]

  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => !open && onClose()}
      title={label}
      confirmLabel={label}
      pendingLabel="Working…"
      pending={fix.isPending}
      error={messageOf(fix.error, "The fix failed.")}
      onConfirm={() =>
        fix.mutate({ id: finding.id, value: rootLogin ? value : undefined }, { onSuccess: onFixed })
      }
    >
      <p>{explain}</p>
      <p className="font-mono text-xs break-all">{targetOf(finding)}</p>
      {rootLogin && (
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={valueId}>Root login</Label>
          <Select id={valueId} value={value} onChange={(e) => setValue(e.target.value)}>
            <option value="prohibit-password">Keys only</option>
            <option value="no">Not allowed</option>
          </Select>
        </div>
      )}
    </ConfirmDialog>
  )
}

function DetailsDialog({ finding, onClose }: { finding: Finding; onClose: () => void }) {
  const history = useFindingHistory(finding.id)
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="max-h-[85vh] overflow-y-auto sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{finding.title}</DialogTitle>
          <DialogDescription className="font-mono text-xs break-all">
            {targetOf(finding) || "This server"}
          </DialogDescription>
        </DialogHeader>
        <p className="text-fu-muted text-sm">
          First seen {formatTime(finding.first_seen)}, last seen {formatTime(finding.last_seen)}.
        </p>
        <section aria-label="Evidence">
          <h3 className="text-fu-ink mb-1 text-sm font-semibold">Evidence</h3>
          {finding.evidence?.length ? (
            <pre className="bg-fu-sunken text-fu-body border-fu-line overflow-x-auto rounded-fu-xs border p-3 font-mono text-xs whitespace-pre-wrap">
              {finding.evidence.join("\n")}
            </pre>
          ) : (
            <p className="text-fu-muted text-sm">No evidence was recorded.</p>
          )}
        </section>
        <section aria-label="History">
          <h3 className="text-fu-ink mb-1 text-sm font-semibold">History</h3>
          {history.error ? (
            <p role="alert" className="text-destructive text-sm">
              {messageOf(history.error, "The history could not be loaded.")}
            </p>
          ) : (
            <ul className="text-fu-body flex flex-col gap-1 text-sm">
              {(history.data ?? []).map((e, i) => (
                <li key={`${e.at}-${i}`}>
                  <span className="text-fu-muted tabular-nums">{formatTime(e.at)}</span> {e.kind}
                  {e.detail && `: ${e.detail}`}
                </li>
              ))}
            </ul>
          )}
        </section>
      </DialogContent>
    </Dialog>
  )
}

function AcceptDialog({ finding, onClose }: { finding: Finding; onClose: () => void }) {
  const accept = useAcceptFinding()
  const [reason, setReason] = useState("")
  const [until, setUntil] = useState("")
  const [whole, setWhole] = useState(false)
  const reasonId = useId()
  const untilId = useId()
  const wholeId = useId()

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (reason.trim() === "") return
    accept.mutate(
      {
        id: finding.id,
        reason: reason.trim(),
        // The acceptance lasts through the chosen day, in the operator's time.
        expires_at: until ? new Date(`${until}T23:59:59`).toISOString() : undefined,
        whole,
      },
      { onSuccess: onClose },
    )
  }
  const error = messageOf(accept.error, "The risk could not be accepted.")

  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Accept this risk</DialogTitle>
          <DialogDescription>
            {finding.title} stays listed but stops counting against the score.
          </DialogDescription>
        </DialogHeader>
        <form className="flex flex-col gap-3" onSubmit={submit}>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={reasonId}>Why this is acceptable</Label>
            <Textarea id={reasonId} rows={3} value={reason} onChange={(e) => setReason(e.target.value)} />
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={untilId}>Ask again after (optional)</Label>
            <Input id={untilId} type="date" value={until} onChange={(e) => setUntil(e.target.value)} />
          </div>
          <div className="flex items-center gap-2">
            <Switch id={wholeId} checked={whole} onCheckedChange={setWhole} />
            <Label htmlFor={wholeId}>Accept every finding of this check</Label>
          </div>
          {error && (
            <p role="alert" className="text-destructive text-sm">
              {error}
            </p>
          )}
          <DialogFooter>
            <Button type="button" variant="outline" onClick={onClose}>
              Cancel
            </Button>
            <Button type="submit" disabled={reason.trim() === "" || accept.isPending}>
              Accept risk
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

export type FamilyFilter = Family | "all"
