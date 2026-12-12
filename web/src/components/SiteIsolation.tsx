import { useId, useState } from "react"

import { ConfirmDialog } from "@/components/ConfirmDialog"
import { JobsDrawer } from "@/components/JobsDrawer"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Callout } from "@/components/ui/callout"
import { Label } from "@/components/ui/label"
import { Select } from "@/components/ui/select"
import { SkeletonRows } from "@/components/ui/skeleton"
import { describeError } from "@/lib/errors"
import {
  type IsolationCheck,
  type SiteIsolationView,
  useFixOwnership,
  useRefreshIsolation,
  useSetHardened,
  useSiteIsolation,
  useStartIsolation,
} from "@/lib/isolation"

/** The check names the API reports, in words an operator can act on. */
const CHECK_LABELS: Record<string, string> = {
  nginx_in_group: "nginx can read the site's files",
  root_owner: "The web root belongs to the site's user",
}

/** The isolation section of a PHP site: its state, what changes, and the actions. */
export function SiteIsolation({ domain }: { domain: string }) {
  const id = useId()
  const view = useSiteIsolation(domain)
  const [confirming, setConfirming] = useState<"isolate" | "remove" | null>(null)
  const [jobId, setJobId] = useState<string | null>(null)
  const start = useStartIsolation(domain)
  const fix = useFixOwnership(domain)
  const hardened = useSetHardened(domain)
  const refresh = useRefreshIsolation(domain)

  if (view.isPending) {
    return <SkeletonRows label="Loading the isolation state…" />
  }
  if (view.isError) {
    return (
      <Callout tone="destructive">
        <p className="text-sm">{describeError(view.error, "The isolation state could not be loaded.")}</p>
      </Callout>
    )
  }
  const st = view.data
  const running = st.state === "isolating" || st.state === "reverting"

  const begin = (action: "isolate" | "remove") => {
    start.mutate(action, {
      onSuccess: (job) => {
        setConfirming(null)
        setJobId(job)
      },
    })
  }

  return (
    <section aria-labelledby={`${id}-heading`} className="flex min-w-0 flex-col gap-6">
      <header className="flex flex-wrap items-center gap-3">
        <h3 id={`${id}-heading`} className="text-sm font-semibold">
          Isolation
        </h3>
        <StateBadge state={st.state} />
      </header>

      <Explanation st={st} />

      {running && (
        <Callout tone="warning">
          <p className="text-sm">
            An isolation job did not finish, so the site is in a half-changed state. Remove the
            isolation to roll it back. The job's journal keeps the owners it changed.
          </p>
        </Callout>
      )}

      {st.isolated && (
        <dl className="grid grid-cols-[max-content_1fr] items-baseline gap-x-6 gap-y-2 text-sm">
          <dt className="text-muted-foreground">System user</dt>
          <dd className="font-mono">{st.user}</dd>
          <dt className="text-muted-foreground">UID</dt>
          <dd className="font-mono">{st.uid}</dd>
        </dl>
      )}

      {(st.checks ?? []).length > 0 && <Checks checks={st.checks ?? []} />}

      {st.isolated && (
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-hardened`}>Hardened preset</Label>
          <Select
            id={`${id}-hardened`}
            value={st.hardened ? "on" : "off"}
            disabled={hardened.isPending}
            onChange={(e) => hardened.mutate(e.target.value === "on")}
            className="max-w-xs"
          >
            <option value="off">Off</option>
            <option value="on">On</option>
          </Select>
          <p className="text-muted-foreground text-xs">
            On turns off exec, system, shell_exec, passthru, proc_open, popen and pcntl_exec for
            this site's PHP. A site whose code runs commands, such as WP-CLI or an image tool, stops
            working until it is off again.
          </p>
          {hardened.isError && (
            <p role="alert" className="text-destructive text-xs">
              {describeError(hardened.error, "The hardened setting could not be saved.")}
            </p>
          )}
        </div>
      )}

      {!st.available && (
        <Callout>
          <p className="text-sm">Isolation is not configured on this host, so the site cannot be isolated here.</p>
        </Callout>
      )}

      <div className="flex flex-wrap gap-2">
        {!st.isolated && st.state === "" && (
          <Button onClick={() => setConfirming("isolate")} disabled={!st.available}>
            Isolate site
          </Button>
        )}
        {st.isolated && (
          <Button
            variant="outline"
            disabled={fix.isPending}
            onClick={() => fix.mutate(undefined, { onSuccess: (job) => setJobId(job) })}
          >
            Fix ownership
          </Button>
        )}
        {(st.isolated || running) && (
          <Button variant="destructive" onClick={() => setConfirming("remove")}>
            Remove isolation
          </Button>
        )}
      </div>
      {fix.isError && (
        <p role="alert" className="text-destructive text-sm">
          {describeError(fix.error, "The ownership fix could not start.")}
        </p>
      )}

      <ConfirmDialog
        open={confirming === "isolate"}
        onOpenChange={(open) => !open && setConfirming(null)}
        title={`Isolate ${domain}?`}
        confirmLabel="Isolate site"
        pendingLabel="Starting…"
        pending={start.isPending}
        error={start.error ? describeError(start.error, "The isolation could not start.") : null}
        onConfirm={() => begin("isolate")}
      >
        <p>
          The site gets its own system user, and every file in its web root moves to that user.
          PHP keeps serving while the files change. When the job ends, the site is checked again
          and the change is undone if the check fails.
        </p>
        <p>
          A file with a second name (a hard link) stops the job and is named in its output: replace
          that file with a copy and try again. A site with many files takes longer.
        </p>
      </ConfirmDialog>

      <ConfirmDialog
        open={confirming === "remove"}
        onOpenChange={(open) => !open && setConfirming(null)}
        title={`Remove the isolation of ${domain}?`}
        confirmLabel="Remove isolation"
        pendingLabel="Starting…"
        pending={start.isPending}
        error={start.error ? describeError(start.error, "The removal could not start.") : null}
        destructive
        onConfirm={() => begin("remove")}
      >
        <p>
          The site's files go back to the shared www account, and its system user is deleted. Cron
          jobs and apps attached to the site go back to www as well.
        </p>
      </ConfirmDialog>

      <JobsDrawer
        jobId={jobId}
        onClose={() => {
          setJobId(null)
          refresh()
        }}
      />
    </section>
  )
}

function StateBadge({ state }: { state: string }) {
  switch (state) {
    case "isolated":
      return <Badge variant="success">Isolated</Badge>
    case "isolating":
      return <Badge variant="warning">Isolating</Badge>
    case "reverting":
      return <Badge variant="warning">Removing isolation</Badge>
    default:
      return <Badge variant="secondary">Shared user</Badge>
  }
}

function Explanation({ st }: { st: SiteIsolationView }) {
  if (st.isolated) {
    return (
      <p className="text-sm">
        This site runs as its own system user. The PHP of other sites cannot read or change its
        files, and its sessions and temporary files are its own.
      </p>
    )
  }
  if (st.state === "") {
    return (
      <p className="text-sm">
        This site shares the www account with every other site. A PHP script on any of them can read
        this site's files, including its database password, and change them. Isolating gives the site
        its own user.
      </p>
    )
  }
  return null
}

function Checks({ checks }: { checks: IsolationCheck[] }) {
  return (
    <ul className="flex flex-col gap-2">
      {checks.map((c) => (
        <li key={c.name} className="flex flex-wrap items-center gap-2 text-sm">
          <Badge variant={c.ok ? "success" : "warning"}>{c.ok ? "OK" : "Check failed"}</Badge>
          <span>{CHECK_LABELS[c.name] ?? c.name}</span>
          <span className="text-muted-foreground text-xs">{c.detail}</span>
        </li>
      ))}
    </ul>
  )
}
