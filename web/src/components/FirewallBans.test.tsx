import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { beforeEach, describe, expect, it, vi } from "vitest"

import { BanAction } from "@/components/BanAction"
import { FirewallBans } from "@/components/FirewallBans"
import { api, ApiError, type Ban, type BanSummary, type Jail } from "@/lib/api"

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>()
  return {
    ...actual,
    api: {
      bans: vi.fn(),
      banSummary: vi.fn(),
      jails: vi.fn(),
      addBan: vi.fn(),
      unban: vi.fn(),
      extendBan: vi.fn(),
      makeBanPermanent: vi.fn(),
      reportBan: vi.fn(),
      saveJail: vi.fn(),
      setAutoBan: vi.fn(),
    },
  }
})

const summary = (over: Partial<BanSummary> = {}): BanSummary => ({
  enabled: true,
  enforced: true,
  reason: "",
  active: { sshd: 1 },
  total: 1,
  last24h: 1,
  capHit: false,
  dropped: 0,
  ...over,
})

const ban: Ban = {
  id: 7,
  addr: "203.0.113.5/32",
  family: 4,
  jail: "sshd",
  reason: "5 failed SSH logins in 10m",
  evidence: [{ at: "2026-12-22T10:00:00Z", addr: "203.0.113.5", detail: "root" }],
  events: 5,
  offense: 1,
  createdAt: "2026-12-22T10:00:00Z",
  expiresAt: "2026-12-22T11:00:00Z",
  liftedAt: null,
  liftedBy: "",
  reportedAt: null,
  abuseScore: null,
  hits: 12,
}

const jail: Jail = {
  name: "sshd",
  enabled: true,
  threshold: 5,
  windowSeconds: 600,
  banSeconds: 3600,
  factor: 4,
  maxBanSeconds: 604800,
  permanentAfter: 0,
}

function renderWith(node: React.ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(<QueryClientProvider client={client}>{node}</QueryClientProvider>)
}

beforeEach(() => {
  for (const fn of Object.values(api)) (fn as ReturnType<typeof vi.fn>).mockReset()
  vi.mocked(api.banSummary).mockResolvedValue(summary())
  vi.mocked(api.bans).mockResolvedValue([ban])
  vi.mocked(api.jails).mockResolvedValue([jail])
})

describe("FirewallBans", () => {
  it("lists a ban and lifts it after asking", async () => {
    vi.mocked(api.unban).mockResolvedValue(undefined)
    renderWith(<FirewallBans />)
    const user = userEvent.setup()

    await user.click(await screen.findByRole("button", { name: "Unban 203.0.113.5" }))
    await user.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Unban" }))

    expect(api.unban).toHaveBeenCalledWith(7)
  })

  it("says why bans are not enforced and offers to install ipset", async () => {
    vi.mocked(api.banSummary).mockResolvedValue(
      summary({ enforced: false, reason: "ipset_missing" }),
    )
    vi.mocked(api.setAutoBan).mockResolvedValue({ enabled: true, job: { id: "j1" } })
    renderWith(<FirewallBans />)

    await userEvent.setup().click(await screen.findByRole("button", { name: "Install ipset" }))

    expect(api.setAutoBan).toHaveBeenCalledWith(true)
    expect(await screen.findByText(/Installing ipset/)).toBeInTheDocument()
  })

  it("shows the server's refusal when an address may not be banned", async () => {
    vi.mocked(api.addBan).mockRejectedValue(
      new ApiError(422, "invalid_rule", "that is this server's own address"),
    )
    renderWith(<FirewallBans />)
    const user = userEvent.setup()

    await user.click(await screen.findByRole("button", { name: "Ban an address" }))
    await user.type(screen.getByLabelText("Address or CIDR"), "192.0.2.1")
    await user.click(screen.getByRole("button", { name: "Ban address" }))

    expect(await screen.findByRole("alert")).toHaveTextContent("this server's own address")
    expect(api.addBan).toHaveBeenCalledWith({ addr: "192.0.2.1", durationSeconds: 86400 })
  })

  it("saves a jail's times as seconds", async () => {
    vi.mocked(api.saveJail).mockResolvedValue(jail)
    renderWith(<FirewallBans />)
    const user = userEvent.setup()

    const card = await screen.findByRole("group", { name: "SSH logins jail" })
    const banFor = within(card).getByLabelText("Ban for")
    await user.clear(banFor)
    await user.type(banFor, "2h")
    await user.click(within(card).getByRole("button", { name: "Save SSH logins jail" }))

    expect(api.saveJail).toHaveBeenCalledWith({ ...jail, banSeconds: 7200 })
  })
})

describe("BanAction", () => {
  it("marks a banned address and offers to ban another", async () => {
    renderWith(
      <>
        <BanAction ip="203.0.113.5" />
        <BanAction ip="203.0.113.6" />
      </>,
    )

    expect(await screen.findByText("Banned")).toBeInTheDocument()
    expect(screen.getByRole("button", { name: "Ban 203.0.113.6" })).toBeInTheDocument()
  })
})
