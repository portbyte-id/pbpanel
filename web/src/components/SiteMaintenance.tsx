import { SkeletonRows } from "@/components/ui/skeleton"
import { useId, useState } from "react"

import { ApplyError } from "@/components/ApplyError"
import { ErrorState } from "@/components/ErrorState"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Textarea } from "@/components/ui/textarea"
import type { MaintInput, MaintState } from "@/lib/api"
import { useSetSiteMaint, useSiteMaint } from "@/lib/queries"

const EFFECTIVE_LABEL: Record<MaintState["effective"], string> = {
  off: "Off",
  scheduled: "Scheduled",
  on: "On",
  overridden_by_disabled: "Off while disabled",
}

/** The chip a site shows in the sites list. A site that is off shows nothing. */
export function MaintChip({ effective }: { effective: string | undefined }) {
  if (effective === "on") return <Badge variant="warning">In maintenance</Badge>
  if (effective === "scheduled") return <Badge variant="info">Scheduled</Badge>
  if (effective === "overridden_by_disabled") return <Badge variant="outline">Disabled</Badge>
  return null
}

/** A time from the server (RFC 3339) as the local value a datetime-local input takes. */
export function toLocalInput(iso: string): string {
  if (iso === "") return ""
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ""
  const pad = (n: number) => String(n).padStart(2, "0")
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`
}

/** A datetime-local value as an RFC 3339 time in UTC; empty when unset or invalid. */
export function fromLocalInput(local: string): string {
  if (local === "") return ""
  const d = new Date(local)
  return Number.isNaN(d.getTime()) ? "" : d.toISOString()
}

/** One entry per line, with blank lines dropped. */
function lines(text: string): string[] {
  return text
    .split("\n")
    .map((l) => l.trim())
    .filter((l) => l !== "")
}

/** A site's maintenance: the switch, the schedule, the bypass link and the settings. */
export function SiteMaintenance({ domain }: { domain: string }) {
  const q = useSiteMaint(domain)
  if (q.isPending) return <SkeletonRows label="Loading maintenance…" />
  if (q.error) {
    return (
      <ErrorState
        error={q.error}
        fallback="The maintenance settings could not be loaded."
        onRetry={() => void q.refetch()}
      />
    )
  }
  // Keyed on the stored state, so the form starts again from what the server holds.
  return <MaintenanceForm key={`${q.data.updated_at}|${q.data.effective}`} domain={domain} st={q.data} />
}

function MaintenanceForm({ domain, st }: { domain: string; st: MaintState }) {
  const id = useId()
  const save = useSetSiteMaint(domain)
  const [startsAt, setStartsAt] = useState(toLocalInput(st.starts_at))
  const [endsAt, setEndsAt] = useState(toLocalInput(st.ends_at))
  const [allow, setAllow] = useState(st.allow.join("\n"))
  const [openPaths, setOpenPaths] = useState(st.open_paths.join("\n"))
  const [page, setPage] = useState(st.page)
  const [copied, setCopied] = useState(false)

  const hasLink = st.token !== "" && st.effective !== "off"
  const bypassURL = `https://${domain}/${st.bypass_query}`
  const scheduled = st.effective === "scheduled"

  /** The whole settings as one change; `over` replaces the parts that differ. */
  const send = (over: Partial<MaintInput>) =>
    save.mutate({
      active: false,
      starts_at: "",
      ends_at: fromLocalInput(endsAt),
      page,
      allow: lines(allow),
      open_paths: lines(openPaths),
      rotate_token: false,
      ...over,
    })

  const copyLink = async () => {
    try {
      await navigator.clipboard.writeText(bypassURL)
      setCopied(true)
    } catch {
      setCopied(false)
    }
  }

  return (
    <div className="flex flex-col gap-6">
      <section aria-labelledby={`${id}-status`} className="flex flex-col gap-3">
        <h3 id={`${id}-status`} className="text-sm font-semibold">
          Maintenance
        </h3>
        <p className="text-muted-foreground text-sm">
          Visitors get a 503 with a maintenance page and a Retry-After header, so search engines
          come back later instead of dropping the pages. Your own address and the bypass link still
          reach the real site.
        </p>
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <Badge variant={st.effective === "on" ? "warning" : "secondary"}>{EFFECTIVE_LABEL[st.effective]}</Badge>
          {scheduled && st.starts_at !== "" && <span>Starts {new Date(st.starts_at).toLocaleString()}</span>}
          {st.active && st.ends_at !== "" && <span>Ends {new Date(st.ends_at).toLocaleString()}</span>}
        </div>
        {st.effective === "overridden_by_disabled" && (
          <p className="text-sm">
            The site is disabled, so visitors see its disabled page. Maintenance comes back when the site
            is enabled.
          </p>
        )}
        {!st.attached && st.effective !== "off" && (
          <p className="text-sm">
            The site file has no maintenance block, so this switch cannot change it. Put back the
            maintenance markers or regenerate the site file.
          </p>
        )}

        <div className="flex flex-wrap items-center gap-3">
          {!st.active && !scheduled && (
            <>
              <Button disabled={save.isPending} onClick={() => send({ active: true })}>
                Put in maintenance now
              </Button>
              <Button
                variant="outline"
                disabled={save.isPending || fromLocalInput(startsAt) === ""}
                onClick={() => send({ active: true, starts_at: fromLocalInput(startsAt) })}
              >
                Schedule the window
              </Button>
            </>
          )}
          {st.active && (
            <Button variant="outline" disabled={save.isPending} onClick={() => send({ active: false })}>
              Take the site out of maintenance
            </Button>
          )}
          {scheduled && (
            <Button variant="outline" disabled={save.isPending} onClick={() => send({ active: false })}>
              Cancel the schedule
            </Button>
          )}
        </div>
        <ApplyError error={save.error} fallback="The maintenance could not be changed." />
      </section>

      {hasLink && (
        <section aria-labelledby={`${id}-link`} className="flex flex-col gap-3">
          <h3 id={`${id}-link`} className="text-sm font-semibold">
            Bypass link
          </h3>
          <p className="text-muted-foreground text-sm">
            Opening this link sets a cookie for a day, and the real site shows in that browser. Keep it
            private. A new link stops the old one from working.
          </p>
          <div className="flex flex-wrap items-center gap-2">
            <Label htmlFor={`${id}-url`} className="sr-only">
              Bypass link
            </Label>
            <Input id={`${id}-url`} readOnly value={bypassURL} className="min-w-0 flex-1 font-mono text-xs" />
            <Button variant="outline" onClick={() => void copyLink()}>
              {copied ? "Copied" : "Copy link"}
            </Button>
            <Button
              variant="outline"
              disabled={save.isPending}
              onClick={() => {
                setCopied(false)
                send({ active: st.active || scheduled, starts_at: scheduled ? st.starts_at : "", rotate_token: true })
              }}
            >
              New link
            </Button>
          </div>
        </section>
      )}

      <form
        aria-labelledby={`${id}-settings`}
        className="flex flex-col gap-4"
        onSubmit={(e) => {
          e.preventDefault()
          if (st.active) {
            send({ active: true, starts_at: "" })
          } else if (scheduled) {
            send({ active: true, starts_at: st.starts_at })
          } else {
            send({ active: false })
          }
        }}
      >
        <h3 id={`${id}-settings`} className="text-sm font-semibold">
          Window and settings
        </h3>

        <div className="grid gap-4 sm:grid-cols-2">
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${id}-starts`}>Starts at</Label>
            <Input
              id={`${id}-starts`}
              type="datetime-local"
              value={startsAt}
              disabled={st.active}
              onChange={(e) => setStartsAt(e.target.value)}
            />
            <p className="text-muted-foreground text-xs">Checked once a minute, so the start can be up to a minute late.</p>
          </div>
          <div className="flex flex-col gap-1.5">
            <Label htmlFor={`${id}-ends`}>Ends at</Label>
            <Input
              id={`${id}-ends`}
              type="datetime-local"
              value={endsAt}
              onChange={(e) => setEndsAt(e.target.value)}
            />
            <p className="text-muted-foreground text-xs">Empty means until you take the site out of maintenance.</p>
          </div>
        </div>

        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-allow`}>Addresses that still see the site</Label>
          <Textarea
            id={`${id}-allow`}
            rows={3}
            className="font-mono text-xs"
            placeholder={"203.0.113.10\n10.0.0.0/8"}
            value={allow}
            onChange={(e) => setAllow(e.target.value)}
          />
          <p className="text-muted-foreground text-xs">
            One address or CIDR per line. Nginx compares against the address it sees, so behind a CDN use the bypass link.
          </p>
        </div>

        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-paths`}>Paths that stay open</Label>
          <Textarea
            id={`${id}-paths`}
            rows={2}
            className="font-mono text-xs"
            placeholder={"/api/health\n/wp-admin"}
            value={openPaths}
            onChange={(e) => setOpenPaths(e.target.value)}
          />
          <p className="text-muted-foreground text-xs">
            Path prefixes, one per line. ACME challenges always stay open.
          </p>
        </div>

        <div className="flex flex-col gap-1.5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <Label htmlFor={`${id}-page`}>Maintenance page (HTML)</Label>
            <Button variant="ghost" type="button" disabled={page === ""} onClick={() => setPage("")}>
              Use the built-in page
            </Button>
          </div>
          <Textarea
            id={`${id}-page`}
            rows={8}
            className="font-mono text-xs"
            placeholder="Leave empty for the built-in page"
            value={page}
            onChange={(e) => setPage(e.target.value)}
          />
        </div>

        <div className="flex flex-wrap items-center gap-3">
          <Button type="submit" disabled={save.isPending}>
            {save.isPending ? "Saving…" : "Save settings"}
          </Button>
        </div>
      </form>
    </div>
  )
}
