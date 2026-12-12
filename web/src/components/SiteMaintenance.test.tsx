import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { render, screen, waitFor } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { beforeEach, describe, expect, it, vi } from "vitest"

import { SiteMaintenance } from "@/components/SiteMaintenance"
import { api, type MaintState } from "@/lib/api"

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>()
  return {
    ...actual,
    api: {
      siteMaint: vi.fn(),
      setSiteMaint: vi.fn(),
    },
  }
})

const state = (over: Partial<MaintState> = {}): MaintState => ({
  domain: "a.test",
  active: false,
  starts_at: "",
  ends_at: "",
  page: "",
  allow: [],
  open_paths: [],
  token: "",
  updated_at: "2026-11-17T12:00:00Z",
  attached: true,
  disabled: false,
  effective: "off",
  bypass_query: "",
  ...over,
})

function setup() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <SiteMaintenance domain="a.test" />
    </QueryClientProvider>,
  )
}

describe("SiteMaintenance", () => {
  beforeEach(() => {
    vi.resetAllMocks()
  })

  it("puts an off site in maintenance now", async () => {
    vi.mocked(api.siteMaint).mockResolvedValue(state())
    vi.mocked(api.setSiteMaint).mockResolvedValue(state({ active: true, effective: "on" }))
    setup()

    await userEvent.click(await screen.findByRole("button", { name: "Put in maintenance now" }))

    await waitFor(() =>
      expect(api.setSiteMaint).toHaveBeenCalledWith(
        "a.test",
        expect.objectContaining({ active: true, starts_at: "" }),
      ),
    )
  })

  it("shows the bypass link while the window is on", async () => {
    const token = "a".repeat(32)
    vi.mocked(api.siteMaint).mockResolvedValue(
      state({ active: true, effective: "on", token, bypass_query: `?pb_bypass=${token}` }),
    )
    setup()

    expect(await screen.findByRole("textbox", { name: "Bypass link" })).toHaveValue(
      `https://a.test/?pb_bypass=${token}`,
    )
  })

  it("keeps the bypass link out of an off site", async () => {
    vi.mocked(api.siteMaint).mockResolvedValue(state())
    setup()

    await screen.findByRole("button", { name: "Put in maintenance now" })
    expect(screen.queryByRole("textbox", { name: "Bypass link" })).toBeNull()
  })
})
