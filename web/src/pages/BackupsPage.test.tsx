import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { render, screen, within } from "@testing-library/react"
import userEvent from "@testing-library/user-event"
import { beforeEach, describe, expect, it, vi } from "vitest"

import { api } from "@/lib/api"
import type { BackupArchive } from "@/lib/backup"
import { BackupsPage } from "@/pages/BackupsPage"

vi.mock("@/lib/api", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/api")>()
  return { ...actual, api: { request: vi.fn() } }
})

const archive: BackupArchive = {
  id: 7,
  name: "panel-20270101T024000Z-0a1b2c3d-beef.pbk",
  key_id: "0a1b2c3d",
  size: 2048,
  entries: 12,
  status: "ok",
  error: "",
  verified_at: null,
  verify_result: "",
  verify_error: "",
  created_at: "2027-01-01T02:40:00Z",
}

function serve(keySet: boolean) {
  vi.mocked(api.request).mockImplementation(async (path: string) => {
    if (path === "/api/backups/key") return { set: keySet } as never
    if (path === "/api/backups/plan") {
      return {
        directory: "/www/panel/data/backups",
        plan: {
          schedule: "40 2 * * *",
          keep_daily: 7,
          keep_weekly: 4,
          keep_monthly: 6,
          enabled: true,
          last_run_at: null,
          next_run_at: null,
        },
      } as never
    }
    if (path === "/api/backups/archives") return { archives: [archive] } as never
    return { ok: true } as never
  })
}

function renderPage() {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={client}>
      <BackupsPage />
    </QueryClientProvider>,
  )
}

describe("BackupsPage", () => {
  beforeEach(() => vi.mocked(api.request).mockReset())

  it("needs a passphrase before a backup can be taken", async () => {
    serve(false)
    renderPage()
    expect(await screen.findByRole("button", { name: /back up now/i })).toBeDisabled()
    const set = screen.getByRole("button", { name: /set passphrase/i })
    await userEvent.type(screen.getByLabelText("Passphrase", { selector: "input" }), "correct horse battery")
    expect(set).toBeDisabled()
    await userEvent.type(screen.getByLabelText("Repeat the passphrase"), "correct horse battery")
    await userEvent.click(set)
    expect(api.request).toHaveBeenCalledWith("/api/backups/key", expect.objectContaining({ method: "PUT" }))
  })

  it("names the file before deleting it", async () => {
    serve(true)
    renderPage()
    await userEvent.click(await screen.findByRole("button", { name: `Delete ${archive.name}` }))
    const dialog = screen.getByRole("dialog")
    expect(within(dialog).getByText(archive.name)).toBeInTheDocument()
    expect(api.request).not.toHaveBeenCalledWith("/api/backups/archives/7", expect.anything())
    await userEvent.click(within(dialog).getByRole("button", { name: "Delete backup" }))
    expect(api.request).toHaveBeenCalledWith("/api/backups/archives/7", { method: "DELETE" })
  })

  it("offers the download of a good archive", async () => {
    serve(true)
    renderPage()
    expect(await screen.findByRole("link", { name: `Download ${archive.name}` })).toHaveAttribute(
      "href",
      "/api/backups/archives/7/download",
    )
  })
})
