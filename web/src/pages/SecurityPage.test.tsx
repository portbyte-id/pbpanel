import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { beforeEach, describe, expect, it, vi } from "vitest"

import { api, ApiError } from "@/lib/api"
import type { Finding, SecurityOverview } from "@/lib/security"
import { SecurityPage } from "@/pages/SecurityPage"

vi.mock("@tanstack/react-router", () => ({
  Link: ({ children, to }: { children: React.ReactNode; to: string }) => <a href={String(to)}>{children}</a>,
}))

// The drawer streams a job; here it only has to show which job it follows.
vi.mock("@/components/JobsDrawer", () => ({
  JobsDrawer: ({ jobId }: { jobId: string | null }) => (jobId ? <p>following {jobId}</p> : null),
}))

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>()
  return { ...actual, api: { request: vi.fn() } }
})

const sshFinding: Finding = {
  id: 3,
  check: "ssh.password_auth",
  target: "sshd",
  family: "ssh",
  severity: "high",
  status: "open",
  title: "SSH accepts passwords",
  evidence: ["passwordauthentication yes"],
  first_seen: "2026-12-22T10:00:00Z",
  last_seen: "2026-12-22T10:00:00Z",
  fix: "ssh",
}

const overview = (over: Partial<SecurityOverview> = {}): SecurityOverview => ({
  score: 90,
  families: [{ family: "ssh", counts: { high: 1 }, scanned_at: "2026-12-22T10:00:00Z" }],
  findings: [sshFinding],
  scanning: false,
  ssh_pending: null,
  ...over,
})

/** Answers each request by "METHOD path"; an Error is thrown. */
function serve(routes: Record<string, unknown>) {
  vi.mocked(api.request).mockImplementation(async (path: string, init?: RequestInit) => {
    const answer = routes[`${init?.method ?? "GET"} ${path}`]
    if (answer === undefined) throw new Error(`no answer for ${path}`)
    if (answer instanceof Error) throw answer
    return answer as never
  })
}

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={client}>
      <SecurityPage />
    </QueryClientProvider>,
  )
}

beforeEach(() => {
  // The switch in the accept dialog measures itself; jsdom cannot.
  vi.stubGlobal(
    "ResizeObserver",
    class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  )
  vi.mocked(api.request).mockReset()
})

describe("SecurityPage", () => {
  it("says when nothing has been scanned and follows the scan it starts", async () => {
    serve({
      "GET /api/security": overview({ score: null, families: [{ family: "ssh", counts: {} }], findings: [] }),
      "POST /api/security/scan": { job: { id: "job-1" } },
    })
    renderPage()

    expect(await screen.findByText(/has not been scanned/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole("button", { name: "Scan now" }))

    expect(await screen.findByText("following job-1")).toBeInTheDocument()
    expect(api.request).toHaveBeenCalledWith("/api/security/scan", {
      method: "POST",
      body: JSON.stringify({ families: [] }),
    })
  })

  it("shows why a family could not be checked", async () => {
    serve({
      "GET /api/security": overview({
        families: [{ family: "ssh", counts: {}, error: "sshd -T: exit status 255" }],
      }),
    })
    renderPage()

    expect(await screen.findByText(/sshd -T: exit status 255/)).toBeInTheDocument()
  })

  it("shows an accepted risk with its reason and no fix button", async () => {
    serve({
      "GET /api/security": overview({
        findings: [
          {
            ...sshFinding,
            accepted: { reason: "bastion only", accepted_at: "2026-12-22T10:00:00Z", whole: false },
          },
        ],
      }),
    })
    renderPage()

    expect(await screen.findByText(/bastion only/)).toBeInTheDocument()
    expect(screen.getByRole("button", { name: "Stop accepting" })).toBeInTheDocument()
    expect(screen.queryByRole("button", { name: "Fix SSH setting" })).not.toBeInTheDocument()
  })

  it("shows the guard's refusal where the fix was pressed", async () => {
    serve({
      "GET /api/security": overview(),
      "POST /api/security/findings/3/fix": new ApiError(422, "invalid_rule", "no key is authorized for root"),
    })
    renderPage()
    const user = userEvent.setup()

    await user.click(await screen.findByRole("button", { name: "Fix SSH setting" }))
    const dialog = screen.getByRole("dialog")
    await user.click(within(dialog).getByRole("button", { name: "Fix SSH setting" }))

    expect(await within(dialog).findByText("no key is authorized for root")).toBeInTheDocument()
  })

  it("requires a reason to accept a risk", async () => {
    serve({
      "GET /api/security": overview(),
      "POST /api/security/findings/3/accept": sshFinding,
    })
    renderPage()
    const user = userEvent.setup()

    await user.click(await screen.findByRole("button", { name: "Accept risk" }))
    const dialog = screen.getByRole("dialog")
    const submit = within(dialog).getByRole("button", { name: "Accept risk" })
    expect(submit).toBeDisabled()

    await user.type(within(dialog).getByLabelText("Why this is acceptable"), "bastion only")
    await user.click(submit)

    expect(api.request).toHaveBeenCalledWith("/api/security/findings/3/accept", {
      method: "POST",
      body: JSON.stringify({ reason: "bastion only", whole: false }),
    })
  })

  it("counts down an SSH change and confirms it", async () => {
    const deadline = new Date(Date.now() + 90_000).toISOString()
    serve({
      "GET /api/security": overview({ ssh_pending: { token: "t1", started_at: "", deadline } }),
      "POST /api/security/ssh/confirm": {},
    })
    renderPage()

    expect(await screen.findByText(/Open a new SSH session first/)).toHaveTextContent(/return in (90|89)s/)
    await userEvent.click(screen.getByRole("button", { name: "Keep changes" }))

    expect(api.request).toHaveBeenCalledWith("/api/security/ssh/confirm", {
      method: "POST",
      body: JSON.stringify({ token: "t1" }),
    })
  })

  it("offers no confirm once the SSH deadline has passed", async () => {
    serve({
      "GET /api/security": overview({
        ssh_pending: { token: "t1", started_at: "", deadline: "2000-01-01T00:00:00Z" },
      }),
    })
    renderPage()

    expect(await screen.findByText(/Time ran out/)).toBeInTheDocument()
    expect(screen.queryByRole("button", { name: "Keep changes" })).not.toBeInTheDocument()
  })

  it("follows the job an update starts", async () => {
    serve({
      "GET /api/security": overview(),
      "GET /api/security/updates": {
        scanned_at: "2026-12-22T10:00:00Z",
        packages: [{ name: "openssl", from: "3.0.1", to: "3.0.2", security: true }],
        phased: 0,
        auto: { installed: true, enabled: true },
        reboot_required: false,
      },
      "POST /api/security/updates/apply": { job: { id: "job-2" } },
    })
    renderPage()
    const user = userEvent.setup()

    await user.click(await screen.findByRole("tab", { name: "Updates" }))
    await user.click(await screen.findByRole("button", { name: "Apply all" }))
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Install" }))

    expect(await screen.findByText("following job-2")).toBeInTheDocument()
  })
})
