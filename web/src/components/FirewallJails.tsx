import { useId, useState } from "react"

import { Button } from "@/components/ui/button"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { SkeletonRows } from "@/components/ui/skeleton"
import { Switch } from "@/components/ui/switch"
import { Textarea } from "@/components/ui/textarea"
import { ApiError, type Jail, type JailName } from "@/lib/api"
import { formatSeconds, jailLabel, parseSeconds } from "@/lib/bans"
import { useJails, useSaveJail } from "@/lib/queries"

const ABOUT: Record<JailName, string> = {
  sshd: "Failed SSH logins read from the system journal.",
  panel_login: "Failed logins to this panel.",
  waf: "Requests the web firewall blocked.",
  http_4xx:
    "Many client errors from one address. Off by default: behind a CDN or proxy this bans the proxy.",
  scanner:
    "Requests for paths only a probe asks for. Off by default: behind a CDN or proxy this bans the proxy.",
  abuseipdb: "Addresses AbuseIPDB already scores as abusive, banned on their first event.",
}

/** One card per jail: on or off, its limits and its ban times. */
export function FirewallJails() {
  const jails = useJails()

  return (
    <section aria-labelledby="fw-jails" className="flex flex-col gap-3">
      <div className="flex flex-col gap-1">
        <h3 id="fw-jails" className="text-sm font-semibold">
          Jails
        </h3>
        <p className="text-muted-foreground text-xs">
          Times are written as 90s, 10m, 1h or 30d. Each repeat offense multiplies the ban time by
          the factor, up to the maximum.
        </p>
      </div>
      {jails.isPending && <SkeletonRows label="Loading jails…" />}
      {jails.error && (
        <p role="alert" className="text-destructive text-sm">
          The jails could not be loaded.
        </p>
      )}
      <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
        {jails.data?.map((jail) => <JailCard key={jail.name} jail={jail} />)}
      </div>
    </section>
  )
}

interface Draft {
  threshold: string
  window: string
  ban: string
  factor: string
  max: string
  permanentAfter: string
  statuses: string
  paths: string
}

const draftOf = (j: Jail): Draft => ({
  threshold: String(j.threshold),
  window: formatSeconds(j.windowSeconds),
  ban: formatSeconds(j.banSeconds),
  factor: String(j.factor),
  max: formatSeconds(j.maxBanSeconds),
  permanentAfter: String(j.permanentAfter),
  statuses: (j.statuses ?? []).join(", "),
  paths: (j.paths ?? []).join("\n"),
})

const words = (text: string) => text.split(/[\s,]+/).filter(Boolean)

/** The jail the draft describes, or the label of the first field that does not parse. */
function jailOf(base: Jail, d: Draft): Jail | string {
  const whole = (text: string) => (/^\d+$/.test(text.trim()) ? Number(text) : null)
  const threshold = whole(d.threshold)
  if (threshold === null) return base.name === "abuseipdb" ? "Score" : "Events"
  const windowSeconds = parseSeconds(d.window)
  if (windowSeconds === null) return "Within"
  const banSeconds = parseSeconds(d.ban)
  if (banSeconds === null) return "Ban for"
  const factor = Number(d.factor)
  if (!Number.isFinite(factor) || d.factor.trim() === "") return "Factor"
  const maxBanSeconds = parseSeconds(d.max)
  if (maxBanSeconds === null) return "Longest ban"
  const permanentAfter = whole(d.permanentAfter)
  if (permanentAfter === null) return "Permanent after"
  return {
    ...base,
    threshold,
    windowSeconds,
    banSeconds,
    factor,
    maxBanSeconds,
    permanentAfter,
    ...(base.name === "http_4xx" ? { statuses: words(d.statuses).map(Number) } : {}),
    ...(base.name === "scanner" ? { paths: words(d.paths) } : {}),
  }
}

function JailCard({ jail }: { jail: Jail }) {
  const id = useId()
  const save = useSaveJail()
  const toggle = useSaveJail()
  // Null until the operator types, so a refetch keeps showing the server's values.
  const [edited, setEdited] = useState<Draft | null>(null)
  const [invalid, setInvalid] = useState<string | null>(null)
  const draft = edited ?? draftOf(jail)
  const name = jailLabel(jail.name)
  const failed = save.error ?? toggle.error
  const error =
    invalid ??
    (failed
      ? (failed instanceof ApiError && failed.detail) || "The jail could not be saved."
      : null)

  const field = (key: keyof Draft, label: string) => (
    <div className="flex min-w-0 flex-col gap-1">
      <Label htmlFor={`${id}-${key}`} className="text-muted-foreground text-xs font-normal">
        {label}
      </Label>
      <Input
        id={`${id}-${key}`}
        value={draft[key]}
        onChange={(e) => setEdited({ ...draft, [key]: e.target.value })}
        autoComplete="off"
      />
    </div>
  )

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    const next = jailOf(jail, draft)
    if (typeof next === "string") {
      setInvalid(`${next} is not a valid value.`)
      return
    }
    setInvalid(null)
    save.mutate(next, { onSuccess: () => setEdited(null) })
  }

  return (
    <Card role="group" aria-label={`${name} jail`}>
      <CardHeader>
        <div className="flex items-center justify-between gap-3">
          <CardTitle>{name}</CardTitle>
          <Switch
            aria-label={`${name} jail on`}
            checked={jail.enabled}
            disabled={toggle.isPending}
            onCheckedChange={(enabled) => toggle.mutate({ ...jail, enabled })}
          />
        </div>
        <CardDescription>{ABOUT[jail.name]}</CardDescription>
      </CardHeader>
      <CardContent className="flex-1">
        <form onSubmit={submit} className="flex h-full flex-col gap-3" noValidate>
          <div className="grid grid-cols-2 gap-3">
            {field("threshold", jail.name === "abuseipdb" ? "Score (1 to 100)" : "Events")}
            {jail.name !== "abuseipdb" && field("window", "Within")}
            {field("ban", "Ban for")}
            {field("factor", "Factor")}
            {field("max", "Longest ban")}
            {field("permanentAfter", "Permanent after (0: never)")}
          </div>
          {jail.name === "http_4xx" && field("statuses", "Status codes")}
          {jail.name === "scanner" && (
            <div className="flex flex-col gap-1">
              <Label htmlFor={`${id}-paths`} className="text-muted-foreground text-xs font-normal">
                Path prefixes, one per line
              </Label>
              <Textarea
                id={`${id}-paths`}
                value={draft.paths}
                rows={6}
                spellCheck={false}
                className="font-mono text-xs"
                onChange={(e) => setEdited({ ...draft, paths: e.target.value })}
              />
            </div>
          )}
          {jail.name === "abuseipdb" && (
            <p className="text-muted-foreground text-xs">
              Needs an API key.{" "}
              <a href="/settings?tab=Firewall" className="text-foreground underline">
                Set it in Settings
              </a>
              .
            </p>
          )}
          {error && (
            <p role="alert" className="text-destructive text-xs">
              {error}
            </p>
          )}
          <Button
            type="submit"
            variant="outline"
            size="sm"
            className="mt-auto self-start"
            disabled={save.isPending || edited === null}
            aria-label={`Save ${name} jail`}
          >
            {save.isPending ? "Saving…" : "Save"}
          </Button>
        </form>
      </CardContent>
    </Card>
  )
}
