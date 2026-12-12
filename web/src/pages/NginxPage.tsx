import { SkeletonRows } from "@/components/ui/skeleton"
import { useQueryClient } from "@tanstack/react-query"
import { useEffect, useId, useState } from "react"

import { ApplyError } from "@/components/ApplyError"
import { ConfigFilePanel } from "@/components/ConfigFilePanel"
import { BuildHistory, formatBuildTime } from "@/components/ImageBuilds"
import { KpiCard } from "@/components/ingot/kpi-card"
import { JobsDrawer } from "@/components/JobsDrawer"
import { Badge } from "@/components/ui/badge"
import { Button } from "@/components/ui/button"
import { Card, CardContent, CardHeader, CardTitle } from "@/components/ui/card"
import { Input } from "@/components/ui/input"
import { Label } from "@/components/ui/label"
import { Select } from "@/components/ui/select"
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs"
import {
  ApiError,
  type ImageBuild,
  type JobRef,
  type NginxCompression,
  type NginxServiceStatus,
  type NginxSettings,
} from "@/lib/api"
import {
  queryKeys,
  useActivateNginxImageBuild,
  useNginxContainerAction,
  useNginxHTTP3,
  useNginxImage,
  useNginxService,
  useSetNginxVersion,
  useNginxSettings,
  useSaveNginxSettings,
  useUpdateNginxImage,
} from "@/lib/queries"

/** nginx as a whole: whether it is running, the common settings, and nginx.conf. */
export function NginxPage() {
  return (
    <Tabs defaultValue="settings">
      <TabsList>
        <TabsTrigger value="settings">Status</TabsTrigger>
        <TabsTrigger value="build">Build</TabsTrigger>
        <TabsTrigger value="common">Settings</TabsTrigger>
        <TabsTrigger value="conf">nginx.conf</TabsTrigger>
      </TabsList>
      <TabsContent value="settings">
        <ServiceStatus />
        <Http3Status />
      </TabsContent>
      <TabsContent value="build">
        <BuildCard />
      </TabsContent>
      <TabsContent value="common">
        <SettingsForm />
      </TabsContent>
      <TabsContent value="conf">
        <ConfigFilePanel source={{ kind: "nginx" }} />
      </TabsContent>
    </Tabs>
  )
}

/** A sentence and a badge for nginx's state, from what systemd reports. */
export function describeService(c: NginxServiceStatus["container"]): {
  badge: string
  ok: boolean
  text: string
} {
  if (c.error) return { badge: "unknown", ok: false, text: c.error }
  if (!c.exists) {
    return {
      badge: "not installed",
      ok: false,
      text: "The nginx service is not installed. The panel installs it when it starts.",
    }
  }
  if (!c.running) {
    return { badge: c.status || "stopped", ok: false, text: "nginx is not running." }
  }
  const since = c.started_at ? ` since ${new Date(c.started_at).toLocaleString()}` : ""
  return { badge: "running", ok: true, text: `nginx is running${since}.` }
}

function ServiceStatus() {
  const client = useQueryClient()
  const { data, isPending, error } = useNginxService()
  const action = useNginxContainerAction()
  const [jobId, setJobId] = useState<string | null>(null)

  return (
    <Card>
      <CardHeader>
        <CardTitle>Status</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-3 text-sm">
        {isPending ? (
          <SkeletonRows label="Asking systemd…" />
        ) : error ? (
          <p role="alert" className="text-destructive">
            {error instanceof ApiError ? error.detail : "The status could not be loaded."}
          </p>
        ) : (
          <>
            <StatusBody status={data} />
            <div className="flex flex-wrap items-center gap-3">
              <Button
                disabled={action.isPending || data.container.running}
                onClick={() => action.mutate("start", { onSuccess: (job: JobRef) => setJobId(job.id) })}
              >
                Start
              </Button>
              <Button
                variant="outline"
                disabled={action.isPending || !data.container.running}
                onClick={() => action.mutate("stop", { onSuccess: (job: JobRef) => setJobId(job.id) })}
              >
                Stop
              </Button>
              <Button
                variant="outline"
                disabled={action.isPending || !data.container.running}
                onClick={() => action.mutate("restart", { onSuccess: (job: JobRef) => setJobId(job.id) })}
              >
                Restart
              </Button>
            </div>
            <p className="text-muted-foreground text-xs">
              Stopping nginx takes every site offline. A stop made here is kept when the panel
              restarts; use Start to bring nginx back.
            </p>
            <ApplyError error={action.error} fallback="The action could not be started." />
          </>
        )}
      </CardContent>
      <JobsDrawer
        jobId={jobId}
        onClose={() => {
          setJobId(null)
          void client.invalidateQueries({ queryKey: queryKeys.nginxService })
        }}
      />
    </Card>
  )
}

function StatusBody({ status }: { status: NginxServiceStatus }) {
  const c = describeService(status.container)
  const r = status.reconcile

  return (
    <>
      <div className="flex items-center gap-3">
        <Badge variant={c.ok ? "secondary" : "destructive"}>{c.badge}</Badge>
        <span>{c.text}</span>
      </div>

      {!r.done ? (
        <p className="text-muted-foreground">The panel is still setting nginx up after its start.</p>
      ) : r.ok ? null : (
        <div role="alert" className="border-destructive/40 bg-destructive/5 rounded-fu-xs border p-3">
          <p className="text-destructive font-medium">
            The panel could not bring nginx up when it started.
          </p>
          <ol className="mt-2 flex flex-col gap-1">
            {r.steps.map((step, i) => (
              <li key={`${step.name}-${i}`} className="flex gap-2 text-xs">
                <span className="w-10 shrink-0 font-medium">{step.ok ? "ok" : "failed"}</span>
                <span className="font-mono">{step.name}</span>
                <span className="text-muted-foreground">{step.detail}</span>
              </li>
            ))}
          </ol>
          {r.output && (
            <pre className="mt-2 overflow-x-auto font-mono text-xs whitespace-pre-wrap">
              {r.output.trimEnd()}
            </pre>
          )}
          <p className="text-muted-foreground mt-2 text-xs">
            Fix the cause, then restart the panel service to try again. The full error is in the
            panel's log.
          </p>
        </div>
      )}
    </>
  )
}

/**
 * What the server accepts: a series such as 1.30, or one release of it such as
 * 1.30.1. The rule is nginx.CheckVersion, repeated here so a typo is caught before
 * a job is started.
 */
export const NGINX_VERSION_PATTERN = /^[1-9][0-9]?\.[0-9]{1,2}(\.[0-9]{1,2})?$/

/** Why the server would refuse this version, or null when it would accept it. */
export function validateNginxVersion(raw: string): string | null {
  if (raw === "") return null
  if (NGINX_VERSION_PATTERN.test(raw)) return null
  return "Use a version such as 1.30, or a full release such as 1.30.1."
}

/**
 * The nginx builds: which one serves, the one it rolls back to, and the rebuild that
 * compiles a new one from the newest sources. A build's job is watched in the drawer.
 */
export function BuildCard() {
  const client = useQueryClient()
  const { data, isPending, error } = useNginxImage()
  const update = useUpdateNginxImage()
  const activate = useActivateNginxImageBuild()
  const setVersion = useSetNginxVersion()
  const [jobId, setJobId] = useState<string | null>(null)
  const [draft, setDraft] = useState("")
  const draftError = draft.trim() === "" ? null : validateNginxVersion(draft.trim())

  return (
    <Card>
      <CardHeader>
        <CardTitle>Build</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-4 text-sm">
        {isPending ? (
          <SkeletonRows label="Loading the builds…" />
        ) : error ? (
          <p role="alert" className="text-destructive">
            {error instanceof ApiError ? error.detail : "The builds could not be loaded."}
          </p>
        ) : (
          <>
            <div className="grid gap-3 sm:grid-cols-3">
              <KpiCard label="Builds kept" value={String(data.builds.length)} icon="layers" />
              <KpiCard label="Previous build" value={data.previous ? "Kept" : "None"} icon="refresh" />
              <KpiCard label="Rebuild" value={data.busy ? "In progress" : "Idle"} icon="sparkle" tone={data.busy ? "accent" : "neutral"} />
            </div>
            <div className="flex flex-wrap items-center gap-3">
              <Badge variant={data.present ? "secondary" : "destructive"}>
                {data.present ? "present" : "missing"}
              </Badge>
              <span>
                {data.present
                  ? "An nginx build is on this host."
                  : "No nginx build is on this host yet."}
              </span>
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="nginx-version">nginx version</Label>
              <div className="flex flex-wrap items-center gap-3">
                <Input
                  id="nginx-version"
                  list="nginx-versions"
                  value={draft}
                  placeholder="1.30 or 1.30.1…"
                  autoComplete="off"
                  spellCheck={false}
                  aria-invalid={draftError !== null}
                  aria-describedby="nginx-version-hint"
                  onChange={(e) => setDraft(e.target.value)}
                  className="w-40 font-mono"
                />
                <datalist id="nginx-versions">
                  {data.versions.map((v) => (
                    <option key={v} value={v} />
                  ))}
                </datalist>
                <Button
                  variant="outline"
                  disabled={
                    data.busy ||
                    setVersion.isPending ||
                    draftError !== null ||
                    draft === "" ||
                    draft === data.version
                  }
                  onClick={() =>
                    setVersion.mutate(draft, {
                      onSuccess: (job: JobRef) => {
                        setJobId(job.id)
                        setDraft("")
                      },
                    })
                  }
                >
                  {setVersion.isPending ? "Starting…" : "Switch version"}
                </Button>
              </div>
              <p id="nginx-version-hint" className="text-muted-foreground text-xs">
                {draftError ?? (
                  <>
                    A series such as <span className="font-mono">1.30</span> takes the newest patch
                    nginx.org has when it builds; type the patch as well —{" "}
                    <span className="font-mono">1.30.1</span> — to pin that release. The new version
                    is built, your current configuration is checked against it with nginx -t, and
                    only then is nginx swapped over. If it fails, the running version stays.
                  </>
                )}
              </p>
              <ApplyError error={setVersion.error} fallback="The version could not be changed." />
            </div>

            <dl className="grid gap-x-4 gap-y-2 sm:grid-cols-[max-content_1fr]">
              <dt className="text-muted-foreground">Serving</dt>
              <dd>
                {data.current ? (
                  <span className="flex flex-wrap items-baseline gap-2">
                    <span className="font-medium">
                      nginx {data.release || data.current.nginx_version || data.version}
                    </span>
                    <BuildSummary build={data.current} />
                  </span>
                ) : (
                  <span className="text-muted-foreground">No build yet.</span>
                )}
              </dd>
              {data.previous && (
                <>
                  <dt className="text-muted-foreground">Previous</dt>
                  <dd>
                    <span className="flex flex-wrap items-baseline gap-2">
                      {data.previous.nginx_version && (
                        <span className="font-medium">nginx {data.previous.nginx_version}</span>
                      )}
                      <BuildSummary build={data.previous} />
                    </span>
                  </dd>
                </>
              )}
              <dt className="text-muted-foreground">Source</dt>
              <dd className="text-xs">
                {data.prebuilt
                  ? "CI-built package when one fits this host, otherwise compiled here"
                  : "Compiled on this host (Settings › Runtimes can use CI-built packages)"}
              </dd>
              <dt className="text-muted-foreground">Built from</dt>
              <dd className="text-xs">{data.base}</dd>
            </dl>

            <div className="flex flex-wrap items-center gap-3">
              <Button
                disabled={data.busy || update.isPending}
                onClick={() => update.mutate(undefined, { onSuccess: (job: JobRef) => setJobId(job.id) })}
              >
                {update.isPending ? "Starting…" : "Rebuild nginx"}
              </Button>
              {data.previous && data.previous.state === "ready" && (
                <Button
                  variant="outline"
                  disabled={data.busy || activate.isPending}
                  onClick={() =>
                    activate.mutate(data.previous?.id ?? "", {
                      onSuccess: (job: JobRef) => setJobId(job.id),
                    })
                  }
                >
                  Roll back
                </Button>
              )}
              {data.busy && (
                <span className="text-muted-foreground text-xs" aria-live="polite">
                  A build is running.
                </span>
              )}
            </div>
            <p className="text-muted-foreground text-xs">
              {data.prebuilt
                ? "A rebuild downloads the package CI built for this host when one fits, and compiles nginx here (5 to 8 minutes) when none does. It"
                : "A rebuild compiles nginx from the newest sources and takes about 5 to 8 minutes. It"}
              serves only once nginx -t passes; the build before it stays for rollback.
            </p>
            <ApplyError error={update.error ?? activate.error} fallback="The build could not be changed." />

            <div className="flex flex-col gap-2">
              <h3 className="text-sm font-medium">History</h3>
              <BuildHistory
                builds={data.builds}
                emptyText="No builds yet."
                showExtensions={false}
                onActivate={(build) => activate.mutate(build.id, { onSuccess: (job: JobRef) => setJobId(job.id) })}
                activating={activate.isPending || data.busy}
                error={null}
                fallback=""
              />
            </div>
          </>
        )}
      </CardContent>

      <JobsDrawer
        jobId={jobId}
        onClose={() => {
          setJobId(null)
          void client.invalidateQueries({ queryKey: queryKeys.nginxImage, exact: true })
        }}
      />
    </Card>
  )
}

function BuildSummary({ build }: { build: ImageBuild }) {
  return (
    <span className="flex flex-wrap items-center gap-2">
      <span className="font-mono text-xs">{build.id}</span>
      <span className="text-muted-foreground text-xs">created {formatBuildTime(build.created_at)}</span>
    </span>
  )
}

const timeouts: { key: keyof NginxSettings; label: string; hint: string }[] = [
  { key: "keepalive_timeout", label: "Keep-alive", hint: "How long an idle connection stays open." },
  {
    key: "client_header_timeout",
    label: "Request headers",
    hint: "How long a client may take to send its headers.",
  },
  {
    key: "client_body_timeout",
    label: "Request body",
    hint: "The longest pause allowed while a client uploads.",
  },
  { key: "send_timeout", label: "Response", hint: "The longest pause allowed while a client downloads." },
]

const tlsCiphers = [
  { id: "chacha20", label: "ChaCha20-Poly1305", hint: "Fastest on phones and older CPUs without AES hardware." },
  { id: "aes128", label: "AES-128-GCM", hint: "Fast with AES hardware; 128-bit keys are still strong." },
  { id: "aes256", label: "AES-256-GCM", hint: "Larger keys; a little slower than AES-128." },
]

/** The setting is a preference-ordered list; an empty one means the default. */
function cipherList(value: string | undefined): string[] {
  const names = (value ?? "").split(",").map((c) => c.trim()).filter(Boolean)
  return names.length ? names : tlsCiphers.map((c) => c.id)
}

/** Keeps the chosen first choice first and the rest in the default order. */
function cipherValue(enabled: string[], first: string): string {
  const rest = tlsCiphers.map((c) => c.id).filter((id) => enabled.includes(id) && id !== first)
  return (enabled.includes(first) ? [first, ...rest] : rest).join(",")
}

/** Splits what the operator typed into MIME types: commas or spaces, lower case. */
function parseTypes(text: string): string[] {
  return text
    .split(/[\s,]+/)
    .map((t) => t.trim().toLowerCase())
    .filter(Boolean)
}

/**
 * A comma-separated list typed by hand. The text is kept while typing and handed
 * up on blur, so a trailing comma does not vanish; a change from outside (Discard,
 * a save) replaces the text.
 */
function TypesField({
  id,
  types,
  invalid,
  onCommit,
}: {
  id: string
  types: string[]
  invalid: boolean
  onCommit: (types: string[]) => void
}) {
  const [text, setText] = useState(types.join(", "))
  useEffect(() => {
    if (JSON.stringify(parseTypes(text)) !== JSON.stringify(types)) setText(types.join(", "))
    // Only an outside change to types should reset the text, not each keystroke.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [types])
  return (
    <Input
      id={id}
      value={text}
      onChange={(e) => setText(e.target.value)}
      onBlur={() => onCommit(parseTypes(text))}
      aria-invalid={invalid}
    />
  )
}

/**
 * The HTTP/3 status: the switch, each HTTPS site's Alt-Svc header, and whether a
 * socket is bound to UDP 443 here. It is a reading from this host, and the note
 * from the panel says what it cannot show.
 */
function Http3Status() {
  const { data, isPending, error } = useNginxHTTP3()
  if (isPending) return <SkeletonRows label="Checking HTTP/3…" />
  if (error || !data) {
    return (
      <p role="alert" className="text-destructive text-sm">
        {error instanceof ApiError ? error.detail : "The HTTP/3 status could not be read."}
      </p>
    )
  }
  const udp = { listening: "listening", closed: "closed", unknown: "unknown" }[data.udp_443]
  return (
    <Card className="mt-4">
      <CardHeader>
        <CardTitle>HTTP/3</CardTitle>
      </CardHeader>
      <CardContent className="flex flex-col gap-3">
        <p className="text-sm">
          HTTP/3 is {data.enabled ? "on" : "off"}. UDP 443 is {udp} on this host.
        </p>
        {data.sites.length === 0 ? (
          <p className="text-muted-foreground text-sm">No sites yet.</p>
        ) : (
          <table className="w-full text-sm">
            <thead>
              <tr className="text-muted-foreground text-left text-xs">
                <th className="py-1 pr-4 font-medium">Site</th>
                <th className="py-1 pr-4 font-medium">Certificate</th>
                <th className="py-1 pr-4 font-medium">Alt-Svc</th>
              </tr>
            </thead>
            <tbody>
              {data.sites.map((site) => (
                <tr key={site.domain} className="border-t">
                  <td className="py-1 pr-4">{site.domain}</td>
                  <td className="py-1 pr-4">{site.certificate ? "yes" : "no"}</td>
                  <td className="py-1 pr-4">
                    {!site.certificate
                      ? "no HTTPS"
                      : site.error
                        ? `probe failed: ${site.error}`
                        : site.alt_svc || "not sent"}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
        <p className="text-muted-foreground text-xs">{data.note}</p>
      </CardContent>
    </Card>
  )
}

function SettingsForm() {
  const id = useId()
  const { data, isPending, error } = useNginxSettings()
  const save = useSaveNginxSettings()
  const [draft, setDraft] = useState<NginxSettings | null>(null)
  const [saved, setSaved] = useState(false)

  // The form follows the server: on first load and after every save.
  useEffect(() => {
    if (data) setDraft(data)
  }, [data])

  if (isPending || (!draft && !error)) {
    return <SkeletonRows label="Loading settings…" />
  }
  if (error || !draft || !data) {
    return (
      <p role="alert" className="text-destructive text-sm">
        {error instanceof ApiError ? error.detail : "The settings could not be loaded."}
      </p>
    )
  }

  const set = <K extends keyof NginxSettings>(key: K, value: NginxSettings[K]) => {
    setDraft({ ...draft, [key]: value })
    setSaved(false)
  }
  const setComp = (patch: Partial<NginxCompression>) => set("compression", { ...draft.compression, ...patch })
  const compressionError =
    save.error instanceof ApiError && save.error.field?.startsWith("compression.") ? save.error.detail : null
  const dirty = JSON.stringify(draft) !== JSON.stringify(data)
  const badField = save.error instanceof ApiError ? save.error.field : null
  const fieldError = (key: keyof NginxSettings) =>
    badField === key && save.error instanceof ApiError ? (
      <p id={`${id}-${key}-error`} role="alert" className="text-destructive text-xs">
        {save.error.detail.replace(`${key}: `, "")}
      </p>
    ) : null

  return (
    <Card>
      <CardHeader>
        <CardTitle>Common settings</CardTitle>
      </CardHeader>
      <CardContent>
        <form
          className="flex flex-col gap-4"
          noValidate
          onSubmit={(e) => {
            e.preventDefault()
            save.mutate(draft, { onSuccess: () => setSaved(true) })
          }}
        >
          <div className="grid gap-4 sm:grid-cols-2">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor={`${id}-workers`}>Worker processes</Label>
              <Input
                id={`${id}-workers`}
                value={draft.worker_processes}
                onChange={(e) => set("worker_processes", e.target.value.trim())}
                aria-invalid={badField === "worker_processes"}
                aria-describedby={`${id}-workers-hint`}
              />
              <p id={`${id}-workers-hint`} className="text-muted-foreground text-xs">
                "auto" uses one per CPU core, or give a number.
              </p>
              {fieldError("worker_processes")}
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor={`${id}-body`}>Largest upload</Label>
              <Input
                id={`${id}-body`}
                value={draft.client_max_body_size}
                onChange={(e) => set("client_max_body_size", e.target.value.trim())}
                aria-invalid={badField === "client_max_body_size"}
                aria-describedby={`${id}-body-hint`}
              />
              <p id={`${id}-body-hint`} className="text-muted-foreground text-xs">
                A number with k, m or g, for example 100m. 0 removes the limit.
              </p>
              {fieldError("client_max_body_size")}
            </div>
          </div>

          <fieldset className="flex flex-col gap-3">
            <legend className="mb-3 text-sm font-medium">Timeouts, in seconds</legend>
            <div className="grid gap-4 sm:grid-cols-2">
              {timeouts.map(({ key, label, hint }) => (
                <div key={key} className="flex flex-col gap-1.5">
                  <Label htmlFor={`${id}-${key}`}>{label}</Label>
                  <Input
                    id={`${id}-${key}`}
                    type="number"
                    min={1}
                    max={3600}
                    value={String(draft[key])}
                    onChange={(e) => set(key, Number.parseInt(e.target.value, 10) || 0)}
                    aria-invalid={badField === key}
                    aria-describedby={`${id}-${key}-hint`}
                  />
                  <p id={`${id}-${key}-hint`} className="text-muted-foreground text-xs">
                    {hint}
                  </p>
                  {fieldError(key)}
                </div>
              ))}
            </div>
          </fieldset>

          <fieldset className="flex flex-col gap-3">
            <legend className="mb-3 text-sm font-medium">TLS ciphers</legend>
            <p className="text-muted-foreground text-xs">
              The ciphers HTTPS sites offer, for TLS 1.2 and 1.3. Turn one off and clients that only
              support it can no longer connect. XChaCha20-Poly1305 is not offered: TLS defines no suite
              for it, so no browser or nginx build can negotiate it.
            </p>
            {tlsCiphers.map(({ id: cipher, label, hint }) => {
              const enabled = cipherList(draft.tls_ciphers)
              const on = enabled.includes(cipher)
              return (
                <label key={cipher} className="flex items-start gap-2 text-sm">
                  <input
                    type="checkbox"
                    className="mt-1"
                    checked={on}
                    // The last cipher cannot be turned off: a server with none serves no HTTPS.
                    disabled={on && enabled.length === 1}
                    onChange={(e) => {
                      const next = e.target.checked ? [...enabled, cipher] : enabled.filter((c) => c !== cipher)
                      set("tls_ciphers", cipherValue(next, enabled[0] ?? cipher))
                    }}
                  />
                  <span className="flex flex-col">
                    {label}
                    <span className="text-muted-foreground text-xs">{hint}</span>
                  </span>
                </label>
              )
            })}
            <div className="flex max-w-xs flex-col gap-1.5">
              <Label htmlFor={`${id}-cipher-first`}>Preferred first</Label>
              <Select
                id={`${id}-cipher-first`}
                value={cipherList(draft.tls_ciphers)[0]}
                onChange={(e) =>
                  set("tls_ciphers", cipherValue(cipherList(draft.tls_ciphers), e.target.value))
                }
                aria-invalid={badField === "tls_ciphers"}
              >
                {tlsCiphers
                  .filter((c) => cipherList(draft.tls_ciphers).includes(c.id))
                  .map((c) => (
                    <option key={c.id} value={c.id}>
                      {c.label}
                    </option>
                  ))}
              </Select>
              {fieldError("tls_ciphers")}
            </div>
          </fieldset>

          <div className="flex flex-col gap-2">
            <label className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                checked={draft.gzip}
                onChange={(e) => set("gzip", e.target.checked)}
              />
              Compress text responses (gzip)
            </label>
            <label className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                checked={draft.server_tokens}
                onChange={(e) => set("server_tokens", e.target.checked)}
              />
              Show the nginx version in responses and error pages
            </label>
          </div>

          <fieldset className="flex flex-col gap-3">
            <legend className="mb-3 text-sm font-medium">Compression</legend>
            <p className="text-muted-foreground text-xs">
              Brotli and zstd are used by clients that accept them, gzip by the rest. A higher level
              makes a smaller response and costs much more CPU on responses built per request.
            </p>
            <label className="flex items-center gap-2 text-sm">
              <input type="checkbox" checked={draft.compression.brotli} onChange={(e) => setComp({ brotli: e.target.checked })} />
              Brotli
            </label>
            <div className="grid gap-4 sm:grid-cols-3">
              <div className="flex flex-col gap-1.5">
                <Label htmlFor={`${id}-brotli-level`}>Brotli level</Label>
                <Input
                  id={`${id}-brotli-level`}
                  type="number"
                  min={1}
                  max={11}
                  value={String(draft.compression.brotli_level)}
                  onChange={(e) => setComp({ brotli_level: Number.parseInt(e.target.value, 10) || 0 })}
                  aria-invalid={compressionError !== null}
                />
              </div>
              <div className="flex flex-col gap-1.5">
                <Label htmlFor={`${id}-gzip-level`}>gzip level</Label>
                <Input
                  id={`${id}-gzip-level`}
                  type="number"
                  min={1}
                  max={9}
                  value={String(draft.compression.gzip_level)}
                  onChange={(e) => setComp({ gzip_level: Number.parseInt(e.target.value, 10) || 0 })}
                  aria-invalid={compressionError !== null}
                />
              </div>
            </div>
            <label className="flex items-center gap-2 text-sm">
              <input type="checkbox" checked={draft.compression.zstd} onChange={(e) => setComp({ zstd: e.target.checked })} />
              zstd (off until a build has run it in production)
            </label>
            <div className="grid gap-4 sm:grid-cols-3">
              <div className="flex flex-col gap-1.5">
                <Label htmlFor={`${id}-zstd-level`}>zstd level</Label>
                <Input
                  id={`${id}-zstd-level`}
                  type="number"
                  min={1}
                  max={19}
                  value={String(draft.compression.zstd_level)}
                  onChange={(e) => setComp({ zstd_level: Number.parseInt(e.target.value, 10) || 0 })}
                  aria-invalid={compressionError !== null}
                />
              </div>
            </div>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor={`${id}-types`}>Types to compress</Label>
              <TypesField
                id={`${id}-types`}
                types={draft.compression.types}
                invalid={compressionError !== null}
                onCommit={(types) => setComp({ types })}
              />
              <p id={`${id}-types-hint`} className="text-muted-foreground text-xs">
                MIME types, separated by commas. Images, video and archives are already compressed and are not listed.
              </p>
            </div>
            <label className="flex items-center gap-2 text-sm">
              <input type="checkbox" checked={draft.compression.static} onChange={(e) => setComp({ static: e.target.checked })} />
              Serve precompressed files (.br, .zst, .gz) when they exist beside an asset
            </label>
            {compressionError && (
              <p role="alert" className="text-destructive text-xs">
                {compressionError}
              </p>
            )}
          </fieldset>

          <fieldset className="flex flex-col gap-3">
            <legend className="mb-3 text-sm font-medium">HTTP/3</legend>
            <label className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                checked={draft.http3.enabled}
                onChange={(e) => set("http3", { ...draft.http3, enabled: e.target.checked })}
              />
              Serve HTTP/3 (QUIC) on HTTPS sites
            </label>
            <p className="text-muted-foreground text-xs">
              Turning this off removes the QUIC listener and the Alt-Svc header from every HTTPS site at once.
            </p>
            <label className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                checked={draft.http3.retry}
                onChange={(e) => set("http3", { ...draft.http3, retry: e.target.checked })}
              />
              Address check before each new QUIC connection
            </label>
            <p className="text-muted-foreground text-xs">
              Stops spoofed sources from being used to send large replies. Costs one extra round trip per new connection.
            </p>
            <label className="flex items-center gap-2 text-sm">
              <input
                type="checkbox"
                checked={draft.http3.gso}
                onChange={(e) => set("http3", { ...draft.http3, gso: e.target.checked })}
              />
              Batch UDP sends in the kernel (needs kernel support)
            </label>
          </fieldset>

          {badField === null && compressionError === null && (
            <ApplyError error={save.error} fallback="The settings could not be saved." />
          )}

          <div className="flex items-center gap-3">
            <Button type="submit" disabled={!dirty || save.isPending}>
              {save.isPending ? "Checking with nginx…" : "Save and reload"}
            </Button>
            <Button
              type="button"
              variant="outline"
              disabled={!dirty}
              onClick={() => {
                setDraft(data)
                save.reset()
              }}
            >
              Discard
            </Button>
            <span className="text-muted-foreground text-xs" aria-live="polite">
              {saved && !dirty ? "Saved. nginx reloaded." : ""}
            </span>
          </div>
        </form>
      </CardContent>
    </Card>
  )
}
